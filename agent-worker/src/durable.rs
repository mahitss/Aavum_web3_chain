use rusqlite::{params, Connection};
use std::sync::Mutex;

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SavedVoucher {
    pub tab_id: String,
    pub cumulative: u64,
    pub nonce: u64,
    pub valid_before: u64,
    pub signature: String,
    pub agent: String,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SavedReplay {
    pub payer: String,
    pub key: String,
    pub task_id: String,
    pub body: Vec<u8>,
    pub result: String,
    pub result_hash: String,
    pub payment_response: String,
    pub claim_tx: String,
    pub stored_unix: u64,
}

pub struct Durable {
    conn: Mutex<Connection>,
}

impl Durable {
    pub fn open(path: &str) -> Result<Self, String> {
        if let Some(parent) = std::path::Path::new(path).parent() {
            if !parent.as_os_str().is_empty() {
                std::fs::create_dir_all(parent).map_err(|err| err.to_string())?;
            }
        }
        let conn = Connection::open(path).map_err(|err| err.to_string())?;
        conn.execute_batch(
            "PRAGMA journal_mode=WAL;
             CREATE TABLE IF NOT EXISTS vouchers (
               tab_id TEXT PRIMARY KEY,
               cumulative INTEGER NOT NULL,
               nonce INTEGER NOT NULL,
               valid_before INTEGER NOT NULL,
               signature TEXT NOT NULL,
               agent TEXT NOT NULL
             );
             CREATE TABLE IF NOT EXISTS replays (
               cache_key TEXT PRIMARY KEY,
               payer TEXT NOT NULL,
               idempotency_key TEXT NOT NULL,
               task_id TEXT NOT NULL,
               body BLOB NOT NULL,
               result TEXT NOT NULL,
               result_hash TEXT NOT NULL,
               payment_response TEXT NOT NULL,
               claim_tx TEXT NOT NULL,
               stored_unix INTEGER NOT NULL
             );",
        )
        .map_err(|err| err.to_string())?;
        Ok(Self { conn: Mutex::new(conn) })
    }

    pub fn save_voucher(&self, voucher: &SavedVoucher) -> Result<(), String> {
        let conn = self.conn.lock().unwrap_or_else(|err| err.into_inner());
        conn.execute(
            "INSERT INTO vouchers(tab_id, cumulative, nonce, valid_before, signature, agent)
             VALUES(?1, ?2, ?3, ?4, ?5, ?6)
             ON CONFLICT(tab_id) DO UPDATE SET
               cumulative=excluded.cumulative, nonce=excluded.nonce,
               valid_before=excluded.valid_before, signature=excluded.signature, agent=excluded.agent",
            params![voucher.tab_id, voucher.cumulative, voucher.nonce, voucher.valid_before, voucher.signature, voucher.agent],
        )
        .map(|count| {
            let _ = count;
        })
        .map_err(|err| err.to_string())
    }

    pub fn remove_voucher(&self, tab_id: &str) -> Result<(), String> {
        let conn = self.conn.lock().unwrap_or_else(|err| err.into_inner());
        conn.execute("DELETE FROM vouchers WHERE tab_id=?1", params![tab_id])
            .map(|_| ())
            .map_err(|err| err.to_string())
    }

    pub fn vouchers(&self) -> Result<Vec<SavedVoucher>, String> {
        let conn = self.conn.lock().unwrap_or_else(|err| err.into_inner());
        let mut stmt = conn
            .prepare("SELECT tab_id, cumulative, nonce, valid_before, signature, agent FROM vouchers")
            .map_err(|err| err.to_string())?;
        let rows = stmt
            .query_map([], |row| {
                Ok(SavedVoucher {
                    tab_id: row.get(0)?,
                    cumulative: row.get(1)?,
                    nonce: row.get(2)?,
                    valid_before: row.get(3)?,
                    signature: row.get(4)?,
                    agent: row.get(5)?,
                })
            })
            .map_err(|err| err.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|err| err.to_string())
    }

    pub fn save_replay(&self, replay: &SavedReplay) -> Result<(), String> {
        let conn = self.conn.lock().unwrap_or_else(|err| err.into_inner());
        let cache_key = format!("{}\n{}", replay.payer, replay.key);
        conn.execute(
            "INSERT OR IGNORE INTO replays(cache_key, payer, idempotency_key, task_id, body, result, result_hash, payment_response, claim_tx, stored_unix)
             VALUES(?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)",
            params![cache_key, replay.payer, replay.key, replay.task_id, replay.body, replay.result, replay.result_hash, replay.payment_response, replay.claim_tx, replay.stored_unix],
        )
        .map(|_| ())
        .map_err(|err| err.to_string())
    }

    pub fn replays(&self) -> Result<Vec<SavedReplay>, String> {
        let conn = self.conn.lock().unwrap_or_else(|err| err.into_inner());
        let mut stmt = conn
            .prepare("SELECT payer, idempotency_key, task_id, body, result, result_hash, payment_response, claim_tx, stored_unix FROM replays")
            .map_err(|err| err.to_string())?;
        let rows = stmt
            .query_map([], |row| {
                Ok(SavedReplay {
                    payer: row.get(0)?,
                    key: row.get(1)?,
                    task_id: row.get(2)?,
                    body: row.get(3)?,
                    result: row.get(4)?,
                    result_hash: row.get(5)?,
                    payment_response: row.get(6)?,
                    claim_tx: row.get(7)?,
                    stored_unix: row.get(8)?,
                })
            })
            .map_err(|err| err.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|err| err.to_string())
    }
}

/// A voucher is due when it expires within the next 50 blocks and is still in the future.
pub fn voucher_due(valid_before: u64, head: u64) -> bool {
    valid_before > head && valid_before.saturating_sub(head) <= 50
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn restart_keeps_the_highest_voucher_and_idempotency_key() {
        let path = std::env::temp_dir().join(format!("nexus-worker-{}.db", std::process::id()));
        let _ = std::fs::remove_file(&path);
        let db = Durable::open(path.to_str().unwrap()).unwrap();
        db.save_voucher(&SavedVoucher {
            tab_id: "0x11".into(),
            cumulative: 10,
            nonce: 1,
            valid_before: 100,
            signature: "0xabc".into(),
            agent: "0x2222222222222222222222222222222222222222".into(),
        })
        .unwrap();
        db.save_voucher(&SavedVoucher {
            tab_id: "0x11".into(),
            cumulative: 20,
            nonce: 2,
            valid_before: 120,
            signature: "0xdef".into(),
            agent: "0x2222222222222222222222222222222222222222".into(),
        })
        .unwrap();
        db.save_replay(&SavedReplay {
            payer: "0xabc".to_string(),
            key: "idem-1".to_string(),
            task_id: "0xtask".to_string(),
            body: b"{}".to_vec(),
            result: "ok".to_string(),
            result_hash: "0x1".to_string(),
            payment_response: String::new(),
            claim_tx: String::new(),
            stored_unix: 1,
        })
        .unwrap();
        drop(db);
        let reopened = Durable::open(path.to_str().unwrap()).unwrap();
        let vouchers = reopened.vouchers().unwrap();
        assert_eq!(vouchers.len(), 1);
        assert_eq!(vouchers[0].nonce, 2);
        assert_eq!(vouchers[0].cumulative, 20);
        let replays = reopened.replays().unwrap();
        assert_eq!(replays.len(), 1);
        assert_eq!(replays[0].key, "idem-1");
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn only_vouchers_inside_fifty_blocks_are_due() {
        assert!(!voucher_due(100, 100));
        assert!(voucher_due(140, 100));
        assert!(!voucher_due(151, 100));
        assert!(!voucher_due(90, 100));
    }
}
