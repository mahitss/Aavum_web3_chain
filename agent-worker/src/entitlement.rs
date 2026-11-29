use std::time::{SystemTime, UNIX_EPOCH};

use alloy::primitives::Address;
use alloy::signers::Signature;
use axum::extract::{Path, State};
use axum::http::{HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::Json;
use base64::Engine;
use serde::Deserialize;
use serde_json::json;

use crate::blockchain::BlockchainClient;
use crate::protocol::entitlement_message;
use crate::AppState;
use std::sync::Arc;

#[derive(Deserialize)]
struct AuthProof {
    wallet: String,
    timestamp: u64,
    signature: String,
}

pub async fn handler(
    State(state): State<Arc<AppState>>,
    Path(task_id): Path<String>,
    headers: HeaderMap,
) -> Response {
    let now = SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_secs()).unwrap_or(0);
    let proof = match decode_auth(headers.get("x-nexus402-auth").and_then(|value| value.to_str().ok())) {
        Ok(proof) => proof,
        Err(err) => return (StatusCode::UNAUTHORIZED, Json(json!({ "error": err }))).into_response(),
    };
    if now.abs_diff(proof.timestamp) > 60 {
        return (StatusCode::UNAUTHORIZED, Json(json!({ "error": "entitlement proof is outside the 60 second window" }))).into_response();
    }
    let task_bytes = match BlockchainClient::parse_task_id(task_id.trim().trim_start_matches("0x")) {
        Ok(bytes) => bytes,
        Err(err) => return (StatusCode::BAD_REQUEST, Json(json!({ "error": err.to_string() }))).into_response(),
    };
    let (principal, agent) = match state.blockchain.task_access(task_bytes).await {
        Ok(parties) => parties,
        Err(err) => return (StatusCode::BAD_GATEWAY, Json(json!({ "error": err.to_string() }))).into_response(),
    };
    if let Err(err) = recover_payer(&proof, &task_id, principal, agent) {
        return (StatusCode::UNAUTHORIZED, Json(json!({ "error": err }))).into_response();
    }
    match state.replays.output(&task_id) {
        Some(body) => (StatusCode::OK, Json(body)).into_response(),
        None => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "purchased output is not cached in this process" })),
        )
            .into_response(),
    }
}

fn decode_auth(header: Option<&str>) -> Result<AuthProof, String> {
    let encoded = header.ok_or("X-Nexus402-Auth is required")?;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(encoded.trim())
        .map_err(|_| "X-Nexus402-Auth is not base64".to_string())?;
    serde_json::from_slice(&bytes).map_err(|_| "X-Nexus402-Auth is not a proof".to_string())
}

fn recover_payer(proof: &AuthProof, task_id: &str, principal: Address, agent: Address) -> Result<Address, String> {
    let signature = proof
        .signature
        .trim()
        .parse::<Signature>()
        .map_err(|_| "signature is not 65 bytes".to_string())?;
    let recovered = signature
        .recover_address_from_msg(entitlement_message(task_id, proof.timestamp))
        .map_err(|_| "signature did not recover".to_string())?;
    let wallet: Address = proof.wallet.trim().parse().map_err(|_| "wallet is not an address".to_string())?;
    if recovered != wallet {
        return Err("signature does not match wallet".to_string());
    }
    if recovered != principal && recovered != agent {
        return Err("wallet is not the task principal or agent key".to_string());
    }
    Ok(recovered)
}

#[cfg(test)]
mod tests {
    use super::*;
    use alloy::signers::local::PrivateKeySigner;
    use alloy::signers::Signer;

    #[tokio::test]
    async fn signature_recovers_the_agent_key() {
        let signer = PrivateKeySigner::random();
        let task_id = format!("0x{}", "ab".repeat(32));
        let timestamp = 1_700_000_000u64;
        let signature = signer
            .sign_message(entitlement_message(&task_id, timestamp).as_bytes())
            .await
            .unwrap();
        let proof = AuthProof {
            wallet: signer.address().to_string(),
            timestamp,
            signature: format!("0x{}", hex::encode(signature.as_bytes())),
        };
        let other = PrivateKeySigner::random().address();
        assert!(recover_payer(&proof, &task_id, other, signer.address()).is_ok());
        assert!(recover_payer(&proof, &task_id, other, other).is_err());
    }
}
