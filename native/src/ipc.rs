use std::io::{self, BufWriter, Write};
use std::sync::{Arc, Mutex};

use serde::{Deserialize, Serialize};
use serde_json::Value;

#[derive(Debug, Deserialize)]
pub struct RpcRequest {
    pub id: u64,
    pub method: String,
    #[serde(default)]
    pub params: Value,
}

#[derive(Debug, Serialize)]
struct RpcResponse<'a> {
    #[serde(rename = "type")]
    kind: &'static str,
    id: u64,
    ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    result: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<&'a str>,
    #[serde(skip_serializing_if = "is_zero")]
    binary_len: usize,
}

#[derive(Debug, Serialize)]
struct RpcEvent<'a> {
    #[serde(rename = "type")]
    kind: &'static str,
    event: &'a str,
    #[serde(skip_serializing_if = "Option::is_none")]
    reason: Option<&'a str>,
    #[serde(skip_serializing_if = "Option::is_none")]
    dx: Option<i32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    dy: Option<i32>,
}

fn is_zero(v: &usize) -> bool {
    *v == 0
}

#[derive(Clone)]
pub struct IpcWriter {
    out: Arc<Mutex<BufWriter<io::Stdout>>>,
}

impl IpcWriter {
    pub fn new() -> Self {
        Self {
            out: Arc::new(Mutex::new(BufWriter::with_capacity(256 * 1024, io::stdout()))),
        }
    }

    pub fn send_ok(&self, id: u64, result: Value) {
        self.send_ok_binary(id, result, &[]);
    }

    pub fn send_ok_binary(&self, id: u64, result: Value, binary: &[u8]) {
        let resp = RpcResponse {
            kind: "response",
            id,
            ok: true,
            result: Some(result),
            error: None,
            binary_len: binary.len(),
        };
        if let Ok(mut guard) = self.out.lock() {
            let _ = serde_json::to_writer(&mut *guard, &resp);
            let _ = guard.write_all(b"\n");
            if !binary.is_empty() {
                let _ = guard.write_all(binary);
            }
            let _ = guard.flush();
        }
    }

    pub fn send_err(&self, id: u64, msg: &str) {
        let resp = RpcResponse {
            kind: "response",
            id,
            ok: false,
            result: None,
            error: Some(msg),
            binary_len: 0,
        };
        if let Ok(mut guard) = self.out.lock() {
            let _ = serde_json::to_writer(&mut *guard, &resp);
            let _ = guard.write_all(b"\n");
            let _ = guard.flush();
        }
    }

    pub fn emit_abort(&self, reason: &str) {
        let ev = RpcEvent {
            kind: "event",
            event: "abort",
            reason: Some(reason),
            dx: None,
            dy: None,
        };
        self.write_event(&ev);
    }

    pub fn emit_user_mouse_move(&self, dx: i32, dy: i32) {
        let ev = RpcEvent {
            kind: "event",
            event: "user_mouse_move",
            reason: None,
            dx: Some(dx),
            dy: Some(dy),
        };
        self.write_event(&ev);
    }

    pub fn emit_overlay_stop_clicked(&self) {
        let ev = RpcEvent {
            kind: "event",
            event: "overlay_stop_clicked",
            reason: Some("overlay_stop_button"),
            dx: None,
            dy: None,
        };
        self.write_event(&ev);
    }

    pub fn emit_overlay_resume_clicked(&self) {
        let ev = RpcEvent {
            kind: "event",
            event: "overlay_resume_clicked",
            reason: Some("overlay_resume_button"),
            dx: None,
            dy: None,
        };
        self.write_event(&ev);
    }

    fn write_event(&self, ev: &RpcEvent<'_>) {
        if let Ok(mut guard) = self.out.lock() {
            let _ = serde_json::to_writer(&mut *guard, ev);
            let _ = guard.write_all(b"\n");
            let _ = guard.flush();
        }
    }
}
