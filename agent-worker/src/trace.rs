use axum::http::{HeaderName, HeaderValue};
use axum::response::Response;
use serde::Serialize;
use std::time::Instant;

#[derive(Serialize)]
struct WireSpan {
    name: String,
    #[serde(rename = "startOffsetUs")]
    start_offset_us: u64,
    #[serde(rename = "durationUs")]
    duration_us: u64,
    status: String,
}

pub struct Recorder {
    origin: Instant,
    spans: Vec<WireSpan>,
}

impl Recorder {
    pub fn new() -> Self {
        Self {
            origin: Instant::now(),
            spans: Vec::new(),
        }
    }

    pub fn record(&mut self, name: &str, started: Instant, status: &str) {
        let start_offset_us = u64::try_from(started.saturating_duration_since(self.origin).as_micros()).unwrap_or(u64::MAX);
        let duration_us = u64::try_from(started.elapsed().as_micros()).unwrap_or(u64::MAX);
        self.spans.push(WireSpan {
            name: name.to_string(),
            start_offset_us,
            duration_us,
            status: status.to_string(),
        });
    }
}

pub fn apply(response: &mut Response, recorder: &Recorder) {
    let encoded = serde_json::to_string(&recorder.spans).unwrap_or_else(|_| "[]".to_string());
    if encoded == "[]" {
        return;
    }
    if let Ok(value) = HeaderValue::from_str(&encoded) {
        response.headers_mut().insert(HeaderName::from_static("x-nexus402-trace-spans"), value);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    #[test]
    fn header_records_microseconds() {
        let mut recorder = Recorder::new();
        let started = recorder.origin;
        std::thread::sleep(Duration::from_millis(1));
        recorder.record("compute_execution", started, "ok");
        let encoded = serde_json::to_string(&recorder.spans).unwrap();
        assert!(encoded.contains("compute_execution"));
        assert!(encoded.contains("startOffsetUs"));
        assert!(recorder.spans[0].duration_us >= 1000);
    }
}
