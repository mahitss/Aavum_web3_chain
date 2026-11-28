use std::future::Future;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, AtomicU8, Ordering};
use std::sync::Arc;
use std::task::{Context, Poll};
use std::time::Duration;

use alloy::rpc::json_rpc::{RequestPacket, ResponsePacket};
use alloy::transports::{TransportError, TransportErrorKind};
use tower::Service;
use tracing::warn;
use reqwest::Url;

#[derive(Clone)]
pub struct FailoverTransport {
    client: reqwest::Client,
    primary: Url,
    fallback: Option<Url>,
    state: Arc<FailoverState>,
    timeout: Duration,
}

struct FailoverState {
    misses: AtomicU8,
    switched: AtomicBool,
}

impl FailoverTransport {
    pub fn new(primary: Url, fallback: Option<Url>, timeout: Duration) -> Self {
        Self {
            client: reqwest::Client::builder().build().unwrap_or_else(|_| reqwest::Client::new()),
            primary,
            fallback,
            state: Arc::new(FailoverState { misses: AtomicU8::new(0), switched: AtomicBool::new(false) }),
            timeout,
        }
    }

    async fn round_trip(&self, req: RequestPacket) -> Result<ResponsePacket, TransportError> {
        let target = if self.state.switched.load(Ordering::Relaxed) {
            self.fallback.as_ref().unwrap_or(&self.primary).clone()
        } else {
            self.primary.clone()
        };
        match self.post(&target, &req).await {
            Ok(body) => {
                if !self.state.switched.load(Ordering::Relaxed) {
                    self.state.misses.store(0, Ordering::Relaxed);
                }
                Ok(body)
            }
            Err(SendError::Timeout(error)) => {
                let misses = self.state.misses.fetch_add(1, Ordering::Relaxed) + 1;
                let already = self.state.switched.load(Ordering::Relaxed);
                if !already && misses >= 2 {
                    if let Some(fallback) = &self.fallback {
                        self.state.switched.store(true, Ordering::Relaxed);
                        warn!(
                            event = "rpc_failover",
                            from = %self.primary,
                            to = %fallback,
                            "primary RPC timed out twice; using the fallback"
                        );
                        return self.post(fallback, &req).await.map_err(SendError::into_transport);
                    }
                }
                Err(TransportErrorKind::custom(error))
            }
            Err(other) => Err(other.into_transport()),
        }
    }

    async fn post(&self, url: &Url, req: &RequestPacket) -> Result<ResponsePacket, SendError> {
        let response = self
            .client
            .post(url.clone())
            .timeout(self.timeout)
            .json(req)
            .send()
            .await
            .map_err(|error| {
                if error.is_timeout() {
                    SendError::Timeout(error)
                } else {
                    SendError::Transport(TransportErrorKind::custom(error))
                }
            })?;
        let status = response.status();
        let bytes = response.bytes().await.map_err(|error| SendError::Transport(TransportErrorKind::custom(error)))?;
        if status != reqwest::StatusCode::OK {
            return Err(SendError::Transport(TransportErrorKind::http_error(
                status.as_u16(),
                String::from_utf8_lossy(&bytes).into_owned(),
            )));
        }
        serde_json::from_slice(&bytes).map_err(|error| {
            SendError::Transport(TransportError::deser_err(error, String::from_utf8_lossy(&bytes)))
        })
    }
}

enum SendError {
    Timeout(reqwest::Error),
    Transport(TransportError),
}

impl SendError {
    fn into_transport(self) -> TransportError {
        match self {
            Self::Timeout(error) => TransportErrorKind::custom(error),
            Self::Transport(error) => error,
        }
    }
}

impl Service<RequestPacket> for FailoverTransport {
    type Response = ResponsePacket;
    type Error = TransportError;
    type Future = Pin<Box<dyn Future<Output = Result<ResponsePacket, TransportError>> + Send>>;

    fn poll_ready(&mut self, _cx: &mut Context<'_>) -> Poll<Result<(), Self::Error>> {
        Poll::Ready(Ok(()))
    }

    fn call(&mut self, req: RequestPacket) -> Self::Future {
        let transport = self.clone();
        Box::pin(async move { transport.round_trip(req).await })
    }
}
