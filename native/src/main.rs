mod ipc;
mod platform;

use std::io::{self, BufRead};

use serde_json::{json, Value};

use crate::ipc::{IpcWriter, RpcRequest};
use crate::platform::{create_platform, OverlayState};

fn main() {
    let writer = IpcWriter::new();
    let mut plat = create_platform();

    let stdin = io::stdin();
    for line in stdin.lock().lines() {
        let Ok(line) = line else { break };
        if line.trim().is_empty() {
            continue;
        }
        let req: RpcRequest = match serde_json::from_str(&line) {
            Ok(r) => r,
            Err(e) => {
                eprintln!("[agy-cu-native] invalid request json: {e}");
                continue;
            }
        };

        handle_request(req, plat.as_mut(), &writer);
    }

    let _ = plat.stop_capture();
}

fn handle_request(req: RpcRequest, plat: &mut dyn platform::Platform, writer: &IpcWriter) {
    let id = req.id;
    let params = req.params;

    match req.method.as_str() {
        "ping" => {
            writer.send_ok(id, serde_json::to_value(plat.info()).unwrap_or(json!({})));
        }
        "list_monitors" => match plat.list_monitors() {
            Ok(monitors) => writer.send_ok(id, json!({ "monitors": monitors })),
            Err(e) => writer.send_err(id, &e),
        },
        "list_windows" => match plat.list_windows() {
            Ok(windows) => writer.send_ok(id, json!({ "windows": windows })),
            Err(e) => writer.send_err(id, &e),
        },
        "get_focused_window" => match plat.get_focused_window() {
            Ok(window) => writer.send_ok(id, json!({ "window": window })),
            Err(e) => writer.send_err(id, &e),
        },
        "start_capture" => {
            let monitor_id = str_field(&params, "monitor_id");
            let restore_token = str_field(&params, "restore_token");
            match plat.start_capture(&monitor_id, &restore_token, writer.clone()) {
                Ok(info) => writer.send_ok(id, serde_json::to_value(info).unwrap_or(json!({}))),
                Err(e) => writer.send_err(id, &e),
            }
        }
        "stop_capture" => match plat.stop_capture() {
            Ok(()) => writer.send_ok(id, json!({})),
            Err(e) => writer.send_err(id, &e),
        },
        "capture_frame" => match plat.capture_frame() {
            Ok((meta, bytes)) => {
                writer.send_ok_binary(id, serde_json::to_value(meta).unwrap_or(json!({})), &bytes);
            }
            Err(e) => writer.send_err(id, &e),
        },
        "inject_mouse_move" => {
            let x = params.get("x").and_then(Value::as_i64).unwrap_or(0) as i32;
            let y = params.get("y").and_then(Value::as_i64).unwrap_or(0) as i32;
            let sx = params.get("stream_x").and_then(Value::as_f64).unwrap_or(x as f64);
            let sy = params.get("stream_y").and_then(Value::as_f64).unwrap_or(y as f64);
            send_unit(id, plat.inject_mouse_move(x, y, sx, sy), writer);
        }
        "inject_mouse_button" => {
            let button = str_field(&params, "button");
            let pressed = params.get("pressed").and_then(Value::as_bool).unwrap_or(false);
            send_unit(id, plat.inject_mouse_button(&button, pressed), writer);
        }
        "inject_mouse_scroll" => {
            let dx = params.get("dx").and_then(Value::as_f64).unwrap_or(0.0);
            let dy = params.get("dy").and_then(Value::as_f64).unwrap_or(0.0);
            send_unit(id, plat.inject_mouse_scroll(dx, dy), writer);
        }
        "inject_key" => {
            let key = str_field(&params, "key");
            let pressed = params.get("pressed").and_then(Value::as_bool).unwrap_or(false);
            send_unit(id, plat.inject_key(&key, pressed), writer);
        }
        "inject_text" => {
            let text = str_field(&params, "text");
            send_unit(id, plat.inject_text(&text), writer);
        }
        "focus_window" => {
            let win_id = str_field(&params, "id");
            send_unit(id, plat.focus_window(&win_id), writer);
        }
        "overlay_update" => match serde_json::from_value::<OverlayState>(params) {
            Ok(state) => send_unit(id, plat.update_overlay(state, writer.clone()), writer),
            Err(e) => writer.send_err(id, &format!("invalid overlay_update params: {e}")),
        },
        other => writer.send_err(id, &format!("unknown method: {other}")),
    }
}

fn send_unit(id: u64, res: Result<(), String>, writer: &IpcWriter) {
    match res {
        Ok(()) => writer.send_ok(id, json!({})),
        Err(e) => writer.send_err(id, &e),
    }
}

fn str_field(v: &Value, key: &str) -> String {
    v.get(key).and_then(Value::as_str).unwrap_or("").to_string()
}
