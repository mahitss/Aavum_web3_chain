use std::collections::{HashMap, VecDeque};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime};

use axum::http::{HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};
use serde_json::{json, Value};

use crate::protocol::{decode_header, PaymentSignature, PAYMENT_RESPONSE, PAYMENT_SIGNATURE};

const TTL: Duration = Duration::from_secs(24 * 60 * 60);
const CAP: usize = 1_000;

#[derive(Clone)]
struct Record {
    task_id: String,
    body: Vec<u8>,
    result: String,
    result_hash: String,
    payment_response: String,
    claim_tx: String,
    payer: String,
    stored: SystemTime,
}

pub struct SettledRecord<'a> {
    pub headers: &'a HeaderMap,
    pub task_id: &'a str,
    pub result: &'a str,
    pub result_hash: &'a str,
    pub body: &'a [u8],
    pub payment_response: &'a str,
    pub claim_tx: &'a str,
}

pub struct Store {
    inner: Mutex<Inner>,
    durable: Option<Arc<crate::durable::Durable>>,
}

struct Inner {
    order: VecDeque<String>,
    by_key: HashMap<String, Record>,
    by_task: HashMap<String, String>,
}

impl Store {
    pub fn new() -> Self {
        Self {
            inner: Mutex::new(Inner {
                order: VecDeque::new(),
                by_key: HashMap::new(),
                by_task: HashMap::new(),
            }),
            durable: None,
        }
    }

    pub fn with_db(db: Arc<crate::durable::Durable>) -> Self {
        let mut store = Self::new();
        if let Ok(saved) = db.replays() {
            let mut guard = store.inner.lock().unwrap_or_else(|err| err.into_inner());
            for replay in saved {
                let map_key = cache_key(&replay.payer, &replay.key);
                let record = Record {
                    task_id: normalize_task(&replay.task_id),
                    body: replay.body,
                    result: replay.result,
                    result_hash: replay.result_hash,
                    payment_response: replay.payment_response,
                    claim_tx: replay.claim_tx,
                    payer: replay.payer,
                    stored: SystemTime::UNIX_EPOCH + Duration::from_secs(replay.stored_unix),
                };
                guard.by_task.insert(record.task_id.clone(), map_key.clone());
                guard.by_key.insert(map_key.clone(), record);
                guard.order.push_back(map_key);
            }
        }
        store.durable = Some(db);
        store
    }

    pub fn replay(&self, headers: &HeaderMap) -> Option<Response> {
        let (payer, key) = payer_and_key(headers)?;
        let mut guard = self.inner.lock().unwrap_or_else(|err| err.into_inner());
        expire(&mut guard, SystemTime::now());
        let record = guard.by_key.get(&cache_key(&payer, &key))?.clone();
        Some(replay_response(&record))
    }

    pub fn remember(&self, settled: SettledRecord<'_>) {
        let Some((payer, key)) = payer_and_key(settled.headers) else {
            return;
        };
        let mut guard = self.inner.lock().unwrap_or_else(|err| err.into_inner());
        let map_key = cache_key(&payer, &key);
        if guard.by_key.contains_key(&map_key) {
            return;
        }
        expire(&mut guard, SystemTime::now());
        let stored_unix = SystemTime::now()
            .duration_since(SystemTime::UNIX_EPOCH)
            .map(|value| value.as_secs())
            .unwrap_or(0);
        let record = Record {
            task_id: normalize_task(settled.task_id),
            body: settled.body.to_vec(),
            result: settled.result.to_string(),
            result_hash: settled.result_hash.to_string(),
            payment_response: settled.payment_response.to_string(),
            claim_tx: settled.claim_tx.to_string(),
            payer: payer.clone(),
            stored: SystemTime::now(),
        };
        let replay = crate::durable::SavedReplay {
            payer,
            key,
            task_id: record.task_id.clone(),
            body: record.body.clone(),
            result: record.result.clone(),
            result_hash: record.result_hash.clone(),
            payment_response: record.payment_response.clone(),
            claim_tx: record.claim_tx.clone(),
            stored_unix,
        };
        guard.by_task.insert(record.task_id.clone(), map_key.clone());
        guard.by_key.insert(map_key.clone(), record);
        guard.order.push_back(map_key);
        while guard.order.len() > CAP {
            if let Some(old) = guard.order.pop_front() {
                if let Some(removed) = guard.by_key.remove(&old) {
                    guard.by_task.remove(&removed.task_id);
                }
            }
        }
        drop(guard);
        if let Some(db) = &self.durable {
            let _ = db.save_replay(&replay);
        }
    }

    pub fn output(&self, task_id: &str) -> Option<Value> {
        let mut guard = self.inner.lock().unwrap_or_else(|err| err.into_inner());
        expire(&mut guard, SystemTime::now());
        let key = guard.by_task.get(&normalize_task(task_id))?.clone();
        let record = guard.by_key.get(&key)?.clone();
        Some(json!({
            "taskId": record.task_id,
            "result": record.result,
            "resultHash": record.result_hash,
            "payer": record.payer,
            "receipt": receipt_document(&record),
            "cost": "0",
        }))
    }
}

fn replay_response(record: &Record) -> Response {
    let mut response = (StatusCode::OK, record.body.clone()).into_response();
    if let Ok(value) = record.payment_response.parse() {
        response.headers_mut().insert(PAYMENT_RESPONSE.clone(), value);
    }
    if let Ok(value) = "true".parse() {
        response.headers_mut().insert("x-nexus402-idempotent-replay", value);
    }
    response
        .headers_mut()
        .insert("content-type", "application/json".parse().unwrap());
    response
}

fn receipt_document(record: &Record) -> Value {
    json!({
        "claimTxHash": record.claim_tx,
        "result": record.result,
        "resultHash": record.result_hash,
        "taskId": record.task_id,
    })
}

fn payer_and_key(headers: &HeaderMap) -> Option<(String, String)> {
    let key = headers.get("idempotency-key")?.to_str().ok()?.trim().to_string();
    if key.is_empty() {
        return None;
    }
    let signed = headers
        .get(PAYMENT_SIGNATURE.clone())
        .and_then(|value| value.to_str().ok())
        .and_then(|value| decode_header::<PaymentSignature>(value).ok())?;
    let payer = if !signed.principal.trim().is_empty() {
        signed.principal.trim().to_string()
    } else {
        signed.agent_key.trim().to_string()
    };
    if payer.is_empty() {
        return None;
    }
    Some((payer.to_lowercase(), key))
}

fn cache_key(payer: &str, key: &str) -> String {
    format!("{payer}\n{key}")
}

fn normalize_task(task_id: &str) -> String {
    let trimmed = task_id.trim().trim_start_matches("0x").to_lowercase();
    format!("0x{trimmed}")
}

fn expire(inner: &mut Inner, now: SystemTime) {
    while let Some(key) = inner.order.front().cloned() {
        let stale = inner
            .by_key
            .get(&key)
            .and_then(|record| now.duration_since(record.stored).ok())
            .is_some_and(|age| age > TTL);
        if !stale {
            break;
        }
        inner.order.pop_front();
        if let Some(removed) = inner.by_key.remove(&key) {
            inner.by_task.remove(&removed.task_id);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::protocol::encode_header;
    use axum::http::HeaderValue;

    fn headers(payer: &str, key: &str) -> HeaderMap {
        let mut headers = HeaderMap::new();
        headers.insert("idempotency-key", HeaderValue::from_str(key).unwrap());
        let signature = PaymentSignature {
            principal: payer.to_string(),
            ..PaymentSignature::default()
        };
        headers.insert(
            PAYMENT_SIGNATURE.clone(),
            encode_header(&signature).parse().unwrap(),
        );
        headers
    }

    #[test]
    fn second_key_replays_without_a_new_body() {
        let store = Store::new();
        let first = headers("0xAbC", "11111111-1111-4111-8111-111111111111");
        assert!(store.replay(&first).is_none());
        store.remember(SettledRecord {
            headers: &first,
            task_id: "0xabc",
            result: "done",
            result_hash: "0xhash",
            body: br#"{"result":"done"}"#,
            payment_response: "cGF5bWVudA==",
            claim_tx: "0xclaim",
        });
        let response = store.replay(&first).expect("replay");
        assert_eq!(response.status(), StatusCode::OK);
        assert_eq!(
            response.headers().get("x-nexus402-idempotent-replay").unwrap(),
            "true"
        );
        assert!(response.headers().get(PAYMENT_RESPONSE.clone()).is_some());
        let again = headers("0xabc", "11111111-1111-4111-8111-111111111111");
        assert!(store.replay(&again).is_some());
        let other = headers("0xdef", "11111111-1111-4111-8111-111111111111");
        assert!(store.replay(&other).is_none());
    }

    #[test]
    fn cap_drops_the_oldest_entry() {
        let store = Store::new();
        for index in 0..(CAP + 1) {
            let mut headers = headers("0xabc", &format!("key-{index}"));
            headers.insert("x-request", HeaderValue::from_static("1"));
            store.remember(SettledRecord {
                headers: &headers,
                task_id: &format!("0x{index:064x}"),
                result: "r",
                result_hash: "h",
                body: b"{}",
                payment_response: "",
                claim_tx: "",
            });
        }
        let first = headers("0xabc", "key-0");
        assert!(store.replay(&first).is_none());
        let last = headers("0xabc", &format!("key-{CAP}"));
        assert!(store.replay(&last).is_some());
    }
}
