use axum::http::{HeaderMap, HeaderValue};

pub const QUEUE_DEPTH: &str = "x-nexus402-queue-depth";
pub const CAPACITY_PCT: &str = "x-nexus402-capacity-pct";

pub fn max_jobs() -> u64 {
    std::env::var("MAX_CONCURRENT_JOBS")
        .ok()
        .and_then(|value| value.parse::<u64>().ok())
        .filter(|value| *value > 0)
        .unwrap_or(32)
}

pub fn percent(active: u64, max: u64) -> u64 {
    if max == 0 {
        return 100;
    }
    (active.saturating_mul(100) / max).min(100)
}

pub fn saturated(active: u64, max: u64) -> bool {
    max > 0 && active >= max
}

pub fn stamp(headers: &mut HeaderMap, active: u64, max: u64) {
    if let Ok(depth) = HeaderValue::from_str(&active.to_string()) {
        headers.insert(QUEUE_DEPTH, depth);
    }
    if let Ok(pct) = HeaderValue::from_str(&percent(active, max).to_string()) {
        headers.insert(CAPACITY_PCT, pct);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use axum::http::{Request, StatusCode};
    use axum::middleware::{self, Next};
    use axum::response::IntoResponse;
    use axum::routing::post;
    use axum::Router;
    use tower::ServiceExt;

    #[test]
    fn capacity_math_matches_the_limit() {
        assert_eq!(percent(0, 32), 0);
        assert_eq!(percent(16, 32), 50);
        assert_eq!(percent(40, 32), 100);
        assert!(!saturated(31, 32));
        assert!(saturated(32, 32));
    }

    #[tokio::test]
    async fn unpaid_probe_returns_503_at_capacity() {
        let active = 32_u64;
        let app = Router::new()
            .route(
                "/api/v1/compute",
                post(|| async { StatusCode::PAYMENT_REQUIRED }),
            )
            .layer(middleware::from_fn(move |request: Request<Body>, next: Next| {
                let active = active;
                async move {
                    if saturated(active, 32) && !request.headers().contains_key("payment-signature") {
                        let mut response = (StatusCode::SERVICE_UNAVAILABLE, "busy").into_response();
                        response.headers_mut().insert("retry-after", HeaderValue::from_static("2"));
                        stamp(response.headers_mut(), active, 32);
                        return response;
                    }
                    let mut response = next.run(request).await;
                    stamp(response.headers_mut(), active, 32);
                    response
                }
            }));
        let response = app
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/api/v1/compute")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(response.status(), StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(response.headers().get(QUEUE_DEPTH).unwrap(), "32");
        assert_eq!(response.headers().get(CAPACITY_PCT).unwrap(), "100");
        assert_eq!(response.headers().get("retry-after").unwrap(), "2");
    }
}
