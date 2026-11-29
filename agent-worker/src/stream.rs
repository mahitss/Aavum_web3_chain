use std::convert::Infallible;
use std::time::Duration;

use axum::http::{HeaderMap, StatusCode};
use axum::response::sse::{Event, Sse};
use axum::response::{IntoResponse, Response};
use axum::Json;
use serde_json::json;
use tokio::sync::mpsc;
use tokio_stream::wrappers::ReceiverStream;
use tokio_stream::StreamExt;
use tracing::{error, info};

use crate::blockchain::BlockchainClient;
use crate::compute;
use crate::facilitator;
use crate::protocol::{
    calculate_task_hash, decode_header, encode_header, finalize_extensions, format_tusd8, hash_bytes,
    meter_usage, resolve_service, scale_upto, server_extensions, token_count, ComputeRequest,
    PaymentRequired, PaymentRequiredError, PaymentResponseHeader, PaymentSignature, X402Required,
    DEFAULT_TUSD8_ADDRESS, EXPLORER_TX_PREFIX, PAYMENT_REQUIRED, PAYMENT_SIGNATURE, PROTOCOL_VERSION,
    TASK_TIMEOUT_BLOCKS, X_ESCROW_TASK_ID, X_ESCROW_TASK_ID_LEGACY, X_PAYMENT_AMOUNT,
    X_PAYMENT_PROTOCOL, X_PAYMENT_RECEIVER, X_PAYMENT_TOKEN, X_TASK_HASH, X_TASK_TIMEOUT_BLOCKS,
};
use crate::{AppState, FlightGuard};
use std::sync::atomic::Ordering;
use std::sync::Arc;

pub fn text_chunks(text: &str) -> Vec<String> {
    if text.is_empty() {
        return vec![String::new()];
    }
    let mut out = Vec::new();
    let mut current = String::new();
    for word in text.split_inclusive(' ') {
        if current.chars().count() + word.chars().count() > 24 && !current.is_empty() {
            out.push(std::mem::take(&mut current));
        }
        current.push_str(word);
    }
    if !current.is_empty() {
        out.push(current);
    }
    out
}

pub fn unpaid_upto_response(pay_to: &str, task_hash_hex: &str) -> Response {
    let ceiling = scale_upto();
    let error_body = PaymentRequiredError {
        error: "Payment Required".to_string(),
        message: "Streamed synthesis requires an upto tUSD8 escrow lock on Aevum Testnet".to_string(),
        required_amount: ceiling,
        token: DEFAULT_TUSD8_ADDRESS.to_string(),
        task_hash: task_hash_hex.to_string(),
    };
    let mut response = (StatusCode::PAYMENT_REQUIRED, Json(error_body)).into_response();
    let headers = response.headers_mut();
    let challenge = X402Required {
        x402_version: 2,
        accepts: vec![PaymentRequired {
            scheme: "upto".to_string(),
            network: "eip155:44005".to_string(),
            asset: DEFAULT_TUSD8_ADDRESS.to_string(),
            amount: ceiling.to_string(),
            pay_to: pay_to.to_string(),
            task_hash: task_hash_hex.to_string(),
            timeout_blocks: TASK_TIMEOUT_BLOCKS,
        }],
        extensions: server_extensions(),
    };
    insert_header(headers, &PAYMENT_REQUIRED, &encode_header(&challenge));
    insert_header(headers, &X_PAYMENT_PROTOCOL, PROTOCOL_VERSION);
    insert_header(headers, &X_PAYMENT_TOKEN, DEFAULT_TUSD8_ADDRESS);
    insert_header(headers, &X_PAYMENT_AMOUNT, &ceiling.to_string());
    insert_header(headers, &X_PAYMENT_RECEIVER, pay_to);
    insert_header(headers, &X_TASK_HASH, task_hash_hex);
    insert_header(headers, &X_TASK_TIMEOUT_BLOCKS, &TASK_TIMEOUT_BLOCKS.to_string());
    response
}

pub async fn handler(
    axum::extract::State(state): axum::extract::State<Arc<AppState>>,
    headers: HeaderMap,
    Json(payload): Json<ComputeRequest>,
) -> Response {
    if let Some(replay) = state.replays.replay(&headers) {
        return replay;
    }
    let service = match resolve_service(&payload) {
        Ok(service) => service,
        Err(err) => {
            return (StatusCode::BAD_REQUEST, Json(json!({ "error": err }))).into_response();
        }
    };
    if service != "ai_synthesis" {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "streamed paywall is only available for ai_synthesis" })),
        )
            .into_response();
    }
    let signed = headers
        .get(PAYMENT_SIGNATURE.clone())
        .and_then(|value| value.to_str().ok())
        .and_then(|value| decode_header::<PaymentSignature>(value).ok());
    let task_hash = calculate_task_hash(&payload);
    let task_hash_hex = format!("0x{}", hex::encode(task_hash));
    let escrow_task_id = signed
        .as_ref()
        .map(|payment| payment.task_id.clone())
        .or_else(|| {
            headers
                .get(X_ESCROW_TASK_ID.clone())
                .or_else(|| headers.get(X_ESCROW_TASK_ID_LEGACY.clone()))
                .and_then(|value| value.to_str().ok())
                .map(str::to_string)
        })
        .map(|value| value.trim().trim_start_matches("0x").to_string())
        .filter(|value| !value.is_empty());
    let Some(task_id_hex) = escrow_task_id else {
        return unpaid_upto_response(&state.blockchain.worker_address().to_string(), &task_hash_hex);
    };
    let scheme = if payload.scheme.trim().is_empty() {
        signed.as_ref().map(|payment| payment.scheme.as_str()).unwrap_or("")
    } else {
        payload.scheme.as_str()
    };
    if scheme != "upto" {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "streamed paywall requires scheme upto" })),
        )
            .into_response();
    }
    let task_id_bytes = match BlockchainClient::parse_task_id(&task_id_hex) {
        Ok(bytes) => bytes,
        Err(err) => {
            return (StatusCode::BAD_REQUEST, Json(json!({ "error": err.to_string() }))).into_response();
        }
    };
    {
        let mut inflight = state.inflight.write().unwrap_or_else(|err| err.into_inner());
        if !inflight.insert(task_id_bytes) {
            return (
                StatusCode::CONFLICT,
                Json(json!({ "error": "task claim already in flight" })),
            )
                .into_response();
        }
    }
    let _flight = FlightGuard {
        state: state.clone(),
        id: task_id_bytes,
    };
    let ceiling = scale_upto();
    let facilitator_url = std::env::var("FACILITATOR_URL")
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty());
    let traceparent = headers
        .get("traceparent")
        .and_then(|value| value.to_str().ok())
        .map(str::to_string);
    let verification = if let Some(url) = facilitator_url.as_deref() {
        facilitator::verify_with_facilitator(
            url,
            &task_id_hex,
            &task_hash_hex,
            ceiling,
            &state.blockchain.worker_address().to_string(),
            traceparent.as_deref(),
        )
        .await
    } else {
        state.blockchain.verify_escrow(task_id_bytes, task_hash, ceiling).await
    };
    if let Err(err) = verification {
        return (
            StatusCode::PAYMENT_REQUIRED,
            Json(json!({ "error": "Escrow verification failed", "details": err.to_string() })),
        )
            .into_response();
    }
    let output = match compute::execute_service(&payload, &state.blockchain).await {
        Ok((output, _)) => output,
        Err(err) => {
            state.counters.failed.fetch_add(1, Ordering::Relaxed);
            return (
                StatusCode::BAD_GATEWAY,
                Json(json!({ "error": "compute service failed before the stream", "details": err })),
            )
                .into_response();
        }
    };
    let locked = match state.blockchain.escrow_amount(task_id_bytes).await {
        Ok(amount) => amount,
        Err(err) => {
            state.counters.failed.fetch_add(1, Ordering::Relaxed);
            return (StatusCode::BAD_GATEWAY, Json(json!({ "error": err.to_string() }))).into_response();
        }
    };
    let (tx, rx) = mpsc::channel(16);
    let state_for_task = state.clone();
    let replay_headers = headers.clone();
    tokio::spawn(async move {
        stream_and_settle(StreamSettle {
            state: state_for_task,
            events: tx,
            task_id_bytes,
            output,
            locked,
            facilitator_url,
            headers: replay_headers,
            _flight,
        })
        .await;
    });
    Sse::new(ReceiverStream::new(rx).map(Ok::<Event, Infallible>)).into_response()
}

struct StreamSettle {
    state: Arc<AppState>,
    events: mpsc::Sender<Event>,
    task_id_bytes: [u8; 32],
    output: String,
    locked: u64,
    facilitator_url: Option<String>,
    headers: HeaderMap,
    _flight: FlightGuard,
}

async fn stream_and_settle(job: StreamSettle) {
    let StreamSettle {
        state,
        events: tx,
        task_id_bytes,
        output,
        locked,
        facilitator_url,
        headers,
        _flight,
    } = job;
    let mut sent = String::new();
    for chunk in text_chunks(&output) {
        sent.push_str(&chunk);
        let units = meter_usage(&sent).min(locked.max(1));
        let frame = json!({
            "chunk": chunk,
            "tokensSoFar": token_count(&sent),
            "accruedTusd8": format_tusd8(units),
        });
        let event = Event::default().event("token").data(frame.to_string());
        if tx.send(event).await.is_err() {
            break;
        }
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
    let result_hash = hash_bytes(output.as_bytes());
    let actual = meter_usage(&output).clamp(1, locked.max(1));
    let refund = locked.saturating_sub(actual);
    let claim = if let Some(url) = facilitator_url.as_deref() {
        facilitator::settle_with_facilitator(
            &state.blockchain,
            url,
            task_id_bytes,
            result_hash,
            Some(actual),
            headers.get("traceparent").and_then(|value| value.to_str().ok()),
        )
        .await
    } else {
        state.blockchain.claim_metered(task_id_bytes, actual, result_hash).await
    };
    match claim {
        Ok(tx_hash) => {
            state.counters.settled.fetch_add(1, Ordering::Relaxed);
            state.counters.volume_units.fetch_add(actual, Ordering::Relaxed);
            let result_hash_hex = format!("0x{}", hex::encode(result_hash));
            let client_extensions = headers
                .get(PAYMENT_SIGNATURE.clone())
                .and_then(|value| value.to_str().ok())
                .and_then(|value| decode_header::<PaymentSignature>(value).ok())
                .map(|payment| payment.extensions)
                .unwrap_or_default();
            let settled = PaymentResponseHeader {
                x402_version: 2,
                status: "settled".to_string(),
                claim_tx_hash: tx_hash.clone(),
                result_hash: result_hash_hex.clone(),
                explorer_url: explorer_for(&tx_hash),
                actual_amount: Some(actual.to_string()),
                refunded_change: Some(refund.to_string()),
                success: true,
                transaction: tx_hash.clone(),
                network: "eip155:44005".to_string(),
                amount: actual.to_string(),
                extensions: finalize_extensions(&client_extensions),
            };
            let payment_header = encode_header(&settled);
            let body = json!({
                "status": "COMPLETED",
                "result": output.clone(),
                "result_hash": result_hash_hex.clone(),
                "claim_tx_hash": tx_hash.clone(),
                "actualAmount": actual.to_string(),
                "refundedChange": refund.to_string(),
            });
            let bytes = serde_json::to_vec(&body).unwrap_or_default();
            let task_label = format!("0x{}", hex::encode(task_id_bytes));
            state.replays.remember(crate::idempotency::SettledRecord {
                headers: &headers,
                task_id: &task_label,
                result: &output,
                result_hash: &result_hash_hex,
                body: &bytes,
                payment_response: &payment_header,
                claim_tx: &tx_hash,
            });
            let explorer = explorer_for(&tx_hash);
            let mut body = json!({
                "actualAmount": actual.to_string(),
                "refundedChange": refund.to_string(),
                "claimTxHash": tx_hash,
            });
            if !explorer.is_empty() {
                body["explorerUrl"] = json!(explorer);
            }
            let event = Event::default().event("settled").data(body.to_string());
            let _ = tx.send(event).await;
            info!("stream settled {actual} units, refund {refund}");
        }
        Err(err) => {
            state.counters.failed.fetch_add(1, Ordering::Relaxed);
            error!("streamed completeTaskMetered failed: {err}");
            let event = Event::default().event("error").data(json!({ "error": err.to_string() }).to_string());
            let _ = tx.send(event).await;
        }
    }
}

fn explorer_for(tx_hash: &str) -> String {
    let body = tx_hash.trim().trim_start_matches("0x");
    if tx_hash.starts_with("0x") && body.len() == 64 && body.chars().all(|char| char.is_ascii_hexdigit()) {
        format!("{EXPLORER_TX_PREFIX}{tx_hash}")
    } else {
        String::new()
    }
}

fn insert_header(headers: &mut HeaderMap, name: &axum::http::HeaderName, value: &str) {
    if let Ok(parsed) = value.parse() {
        headers.insert(name.clone(), parsed);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::to_bytes;
    use base64::Engine;

    #[test]
    fn chunks_cover_the_full_output() {
        let text = "alpha beta gamma delta epsilon";
        let chunks = text_chunks(text);
        assert!(chunks.len() > 1);
        assert_eq!(chunks.concat(), text);
    }

    #[tokio::test]
    async fn unpaid_stream_advertises_half_tusd8_upto() {
        let response = unpaid_upto_response("0x1111111111111111111111111111111111111111", "0xabc");
        assert_eq!(response.status(), StatusCode::PAYMENT_REQUIRED);
        let header = response.headers().get(PAYMENT_SIGNATURE.clone());
        assert!(header.is_none());
        let encoded = response.headers().get(PAYMENT_REQUIRED.clone()).expect("challenge");
        let bytes = base64::engine::general_purpose::STANDARD
            .decode(encoded.to_str().unwrap())
            .unwrap();
        let wire: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(wire["accepts"][0]["scheme"], "upto");
        assert_eq!(wire["accepts"][0]["network"], "eip155:44005");
        assert_eq!(wire["accepts"][0]["asset"], DEFAULT_TUSD8_ADDRESS);
        assert_eq!(wire["accepts"][0]["amount"], scale_upto().to_string());
        assert_eq!(scale_upto(), 500_000);
        let body = to_bytes(response.into_body(), 4096).await.unwrap();
        assert!(String::from_utf8_lossy(&body).contains("Payment Required"));
    }
}
