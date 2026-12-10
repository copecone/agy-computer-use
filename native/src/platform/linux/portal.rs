// xdg-desktop-portal RemoteDesktop + ScreenCast + GlobalShortcuts over zbus.

use std::collections::HashMap;
use std::os::fd::{AsRawFd, OwnedFd};
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::Duration;

use tokio::task::JoinHandle;
use zbus::zvariant::{ObjectPath, OwnedObjectPath, OwnedValue, Structure, Value};

use crate::ipc::IpcWriter;

const PORTAL_DEST: &str = "org.freedesktop.portal.Desktop";
const PORTAL_PATH: &str = "/org/freedesktop/portal/desktop";
const RD_IFACE: &str = "org.freedesktop.portal.RemoteDesktop";
const SC_IFACE: &str = "org.freedesktop.portal.ScreenCast";
const GS_IFACE: &str = "org.freedesktop.portal.GlobalShortcuts";
const REQ_IFACE: &str = "org.freedesktop.portal.Request";
const SESSION_IFACE: &str = "org.freedesktop.portal.Session";

static TOKEN_SEQ: AtomicU64 = AtomicU64::new(1);

pub struct PortalSession {
    conn: zbus::Connection,
    session_path: OwnedObjectPath,
    pub node_id: u32,
    pub stream_width: i32,
    pub stream_height: i32,
    pub restore_token: String,
    pub pw_fd: OwnedFd,
    hotkey_task: Option<JoinHandle<()>>,
    hotkey_session: Option<OwnedObjectPath>,
    pub hotkey_armed: bool,
}

impl PortalSession {
    pub async fn start(
        conn: zbus::Connection,
        restore_token: &str,
        events: IpcWriter,
    ) -> Result<Self, String> {
        let sender_clean = clean_sender(&conn)?;

        // 1. Create combined RemoteDesktop + ScreenCast portal session.
        let tok = next_token("rd_create");
        let sess_tok = next_token("agy_sess");
        let mut opts: HashMap<&str, Value<'_>> = HashMap::new();
        opts.insert("handle_token", Value::from(tok.as_str()));
        opts.insert("session_handle_token", Value::from(sess_tok.as_str()));

        let rd_proxy = zbus::Proxy::new(&conn, PORTAL_DEST, PORTAL_PATH, RD_IFACE)
            .await
            .map_err(|e| format!("RemoteDesktop proxy: {e}"))?;
        let sc_proxy = zbus::Proxy::new(&conn, PORTAL_DEST, PORTAL_PATH, SC_IFACE)
            .await
            .map_err(|e| format!("ScreenCast proxy: {e}"))?;

        let create_res = portal_call(&conn, &sender_clean, &tok, "CreateSession", || async {
            rd_proxy
                .call::<_, _, OwnedObjectPath>("CreateSession", &(opts,))
                .await
        })
        .await?;

        let session_str = value_as_str(create_res.get("session_handle"))
            .ok_or_else(|| "portal CreateSession returned no session_handle".to_string())?;
        let session_path = OwnedObjectPath::try_from(session_str)
            .map_err(|e| format!("invalid session path: {e}"))?;

        // 2. Select input devices (keyboard=1 | pointer=2 -> 3).
        {
            let tok = next_token("rd_dev");
            let mut opts: HashMap<&str, Value<'_>> = HashMap::new();
            opts.insert("handle_token", Value::from(tok.as_str()));
            opts.insert("types", Value::from(3u32));
            opts.insert("persist_mode", Value::from(2u32));
            if !restore_token.is_empty() {
                opts.insert("restore_token", Value::from(restore_token));
            }
            let sp = session_path.as_ref();
            portal_call(&conn, &sender_clean, &tok, "SelectDevices", || async {
                rd_proxy
                    .call::<_, _, OwnedObjectPath>("SelectDevices", &(sp, opts))
                    .await
            })
            .await?;
        }

        // 3. Select ScreenCast monitor source on the exact same session handle.
        // Note: In a combined RemoteDesktop+ScreenCast session, persist_mode and
        // restore_token belong strictly on RemoteDesktop.SelectDevices.
        {
            let tok = next_token("sc_src");
            let mut opts: HashMap<&str, Value<'_>> = HashMap::new();
            opts.insert("handle_token", Value::from(tok.as_str()));
            opts.insert("types", Value::from(1u32)); // Monitor
            opts.insert("multiple", Value::from(false));
            opts.insert("cursor_mode", Value::from(1u32)); // Hidden cursor
            let sp = session_path.as_ref();
            portal_call(&conn, &sender_clean, &tok, "SelectSources", || async {
                sc_proxy
                    .call::<_, _, OwnedObjectPath>("SelectSources", &(sp, opts))
                    .await
            })
            .await?;
        }

        // 4. Start the combined session (prompts user once if no restore_token).
        let start_res = {
            let tok = next_token("rd_start");
            let mut opts: HashMap<&str, Value<'_>> = HashMap::new();
            opts.insert("handle_token", Value::from(tok.as_str()));
            let sp = session_path.as_ref();
            portal_call(&conn, &sender_clean, &tok, "RemoteDesktop.Start", || async {
                rd_proxy
                    .call::<_, _, OwnedObjectPath>("Start", &(sp, "", opts))
                    .await
            })
            .await?
        };

        let (node_id, stream_width, stream_height) = extract_first_stream(&start_res)?;
        let new_token = value_as_str(start_res.get("restore_token"))
            .unwrap_or_else(|| restore_token.to_string());

        // 5. Open PipeWire remote FD for low-latency frame capture.
        let empty_opts: HashMap<&str, Value<'_>> = HashMap::new();
        let fd_val: zbus::zvariant::OwnedFd = sc_proxy
            .call("OpenPipeWireRemote", &(session_path.as_ref(), empty_opts))
            .await
            .map_err(|e| format!("OpenPipeWireRemote: {e}"))?;
        let pw_fd: OwnedFd = fd_val.into();

        // 6. Arm GlobalShortcuts asynchronously so a shortcut-binding dialog never blocks start_session.
        let gs_conn = conn.clone();
        let gs_sender = sender_clean.clone();
        let hotkey_task = Some(tokio::spawn(async move {
            if let Err(e) = run_global_shortcut_loop(gs_conn, &gs_sender, events).await {
                eprintln!("[agy-cu-native] GlobalShortcuts unavailable (continuing): {e}");
            }
        }));

        Ok(Self {
            conn,
            session_path,
            node_id,
            stream_width,
            stream_height,
            restore_token: new_token,
            pw_fd,
            hotkey_task,
            hotkey_session: None,
            hotkey_armed: false,
        })
    }

    pub fn raw_pw_fd(&self) -> i32 {
        self.pw_fd.as_raw_fd()
    }

    pub async fn move_pointer_abs(&self, stream_x: f64, stream_y: f64) -> Result<(), String> {
        let proxy = zbus::Proxy::new(&self.conn, PORTAL_DEST, PORTAL_PATH, RD_IFACE)
            .await
            .map_err(|e| e.to_string())?;
        let opts: HashMap<&str, Value<'_>> = HashMap::new();
        proxy
            .call::<_, _, ()>(
                "NotifyPointerMotionAbsolute",
                &(self.session_path.as_ref(), opts, self.node_id, stream_x, stream_y),
            )
            .await
            .map_err(|e| format!("NotifyPointerMotionAbsolute: {e}"))
    }

    pub async fn pointer_button(&self, button_code: i32, pressed: bool) -> Result<(), String> {
        let proxy = zbus::Proxy::new(&self.conn, PORTAL_DEST, PORTAL_PATH, RD_IFACE)
            .await
            .map_err(|e| e.to_string())?;
        let opts: HashMap<&str, Value<'_>> = HashMap::new();
        let state: u32 = if pressed { 1 } else { 0 };
        proxy
            .call::<_, _, ()>(
                "NotifyPointerButton",
                &(self.session_path.as_ref(), opts, button_code, state),
            )
            .await
            .map_err(|e| format!("NotifyPointerButton: {e}"))
    }

    pub async fn pointer_scroll(&self, dx: f64, dy: f64) -> Result<(), String> {
        let proxy = zbus::Proxy::new(&self.conn, PORTAL_DEST, PORTAL_PATH, RD_IFACE)
            .await
            .map_err(|e| e.to_string())?;
        let opts: HashMap<&str, Value<'_>> = HashMap::new();
        if dy.abs() > 0.01 {
            let steps = dy.round() as i32;
            let steps = if steps == 0 { dy.signum() as i32 } else { steps };
            proxy
                .call::<_, _, ()>(
                    "NotifyPointerAxisDiscrete",
                    &(self.session_path.as_ref(), opts.clone(), 0u32, steps),
                )
                .await
                .map_err(|e| format!("NotifyPointerAxisDiscrete(v): {e}"))?;
        }
        if dx.abs() > 0.01 {
            let steps = dx.round() as i32;
            let steps = if steps == 0 { dx.signum() as i32 } else { steps };
            proxy
                .call::<_, _, ()>(
                    "NotifyPointerAxisDiscrete",
                    &(self.session_path.as_ref(), opts, 1u32, steps),
                )
                .await
                .map_err(|e| format!("NotifyPointerAxisDiscrete(h): {e}"))?;
        }
        Ok(())
    }

    pub async fn keyboard_keysym(&self, keysym: i32, pressed: bool) -> Result<(), String> {
        let proxy = zbus::Proxy::new(&self.conn, PORTAL_DEST, PORTAL_PATH, RD_IFACE)
            .await
            .map_err(|e| e.to_string())?;
        let opts: HashMap<&str, Value<'_>> = HashMap::new();
        let state: u32 = if pressed { 1 } else { 0 };
        proxy
            .call::<_, _, ()>(
                "NotifyKeyboardKeysym",
                &(self.session_path.as_ref(), opts, keysym, state),
            )
            .await
            .map_err(|e| format!("NotifyKeyboardKeysym: {e}"))
    }

    pub async fn close(mut self) {
        if let Some(task) = self.hotkey_task.take() {
            task.abort();
        }
        if let Some(hs) = self.hotkey_session.take() {
            close_portal_session(&self.conn, hs.as_ref()).await;
        }
        close_portal_session(&self.conn, self.session_path.as_ref()).await;
    }
}

async fn close_portal_session(conn: &zbus::Connection, path: ObjectPath<'_>) {
    if let Ok(p) = zbus::Proxy::new(conn, PORTAL_DEST, path, SESSION_IFACE).await {
        let _: Result<(), _> = p.call("Close", &()).await;
    }
}

async fn run_global_shortcut_loop(
    conn: zbus::Connection,
    sender_clean: &str,
    events: IpcWriter,
) -> Result<(), String> {
    let gs_proxy = zbus::Proxy::new(&conn, PORTAL_DEST, PORTAL_PATH, GS_IFACE)
        .await
        .map_err(|e| e.to_string())?;

    let tok = next_token("gs_create");
    let sess_tok = next_token("agy_gs");
    let mut opts: HashMap<&str, Value<'_>> = HashMap::new();
    opts.insert("handle_token", Value::from(tok.as_str()));
    opts.insert("session_handle_token", Value::from(sess_tok.as_str()));

    let res = portal_call(&conn, sender_clean, &tok, "GlobalShortcuts.CreateSession", || async {
        gs_proxy
            .call::<_, _, OwnedObjectPath>("CreateSession", &(opts,))
            .await
    })
    .await?;

    let hs_str = value_as_str(res.get("session_handle"))
        .ok_or_else(|| "GlobalShortcuts returned no session_handle".to_string())?;
    let hs_path = OwnedObjectPath::try_from(hs_str).map_err(|e| e.to_string())?;

    // Bind emergency abort shortcut (Ctrl+Alt+Escape).
    let bind_tok = next_token("gs_bind");
    let mut sc_props: HashMap<&str, Value<'_>> = HashMap::new();
    sc_props.insert("description", Value::from("Stop Antigravity Computer Use"));
    sc_props.insert("preferred_trigger", Value::from("CTRL+ALT+Escape"));
    let shortcuts: Vec<(&str, HashMap<&str, Value<'_>>)> = vec![("agy_abort", sc_props)];
    let mut bind_opts: HashMap<&str, Value<'_>> = HashMap::new();
    bind_opts.insert("handle_token", Value::from(bind_tok.as_str()));

    let sp = hs_path.as_ref();
    let _ = portal_call(&conn, sender_clean, &bind_tok, "GlobalShortcuts.BindShortcuts", || async {
        gs_proxy
            .call::<_, _, OwnedObjectPath>("BindShortcuts", &(sp, shortcuts, "", bind_opts))
            .await
    })
    .await?;

    let proxy = zbus::Proxy::new(&conn, PORTAL_DEST, PORTAL_PATH, GS_IFACE)
        .await
        .map_err(|e| e.to_string())?;
    let mut stream = proxy
        .receive_signal("Activated")
        .await
        .map_err(|e| e.to_string())?;
    while let Some(msg) = stream.next().await {
        if let Ok((sess, shortcut_id, _ts, _opts)) = msg.body().deserialize::<(
            OwnedObjectPath,
            String,
            u64,
            HashMap<String, OwnedValue>,
        )>() {
            if sess == hs_path && shortcut_id == "agy_abort" {
                events.emit_abort("portal_global_shortcut");
            }
        }
    }
    Ok(())
}

use futures_lite::StreamExt;

async fn portal_call<F, Fut>(
    conn: &zbus::Connection,
    sender_clean: &str,
    handle_token: &str,
    step_name: &str,
    invoke: F,
) -> Result<HashMap<String, OwnedValue>, String>
where
    F: FnOnce() -> Fut,
    Fut: std::future::Future<Output = zbus::Result<OwnedObjectPath>>,
{
    let req_path = format!("/org/freedesktop/portal/desktop/request/{sender_clean}/{handle_token}");
    let req_proxy = zbus::Proxy::new(conn, PORTAL_DEST, req_path.as_str(), REQ_IFACE)
        .await
        .map_err(|e| format!("{step_name} request proxy: {e}"))?;
    let mut signals = req_proxy
        .receive_signal("Response")
        .await
        .map_err(|e| format!("{step_name} subscribe Response: {e}"))?;

    invoke()
        .await
        .map_err(|e| format!("{step_name} call failed: {e}"))?;

    let msg = tokio::time::timeout(Duration::from_secs(90), signals.next())
        .await
        .map_err(|_| format!("{step_name} timed out waiting for portal dialog/response"))?
        .ok_or_else(|| format!("{step_name} Response stream closed"))?;

    let (code, results): (u32, HashMap<String, OwnedValue>) = msg
        .body()
        .deserialize()
        .map_err(|e| format!("{step_name} deserialize Response: {e}"))?;

    if code != 0 {
        return Err(format!("{step_name} cancelled or denied (response={code})"));
    }
    Ok(results)
}

fn extract_first_stream(results: &HashMap<String, OwnedValue>) -> Result<(u32, i32, i32), String> {
    let streams_val = results
        .get("streams")
        .ok_or_else(|| "portal Start returned no streams".to_string())?;
    let streams: Vec<(u32, HashMap<String, OwnedValue>)> = streams_val
        .try_clone()
        .map_err(|e| e.to_string())?
        .try_into()
        .map_err(|e| format!("decode streams: {e}"))?;

    let (node_id, props) = streams
        .into_iter()
        .next()
        .ok_or_else(|| "portal Start returned empty streams list".to_string())?;

    let mut w = 0;
    let mut h = 0;
    if let Some(size_val) = props.get("size") {
        if let Ok(s) = Structure::try_from(size_val.try_clone().unwrap()) {
            let fields = s.fields();
            if fields.len() >= 2 {
                w = i32::try_from(&fields[0]).unwrap_or(0);
                h = i32::try_from(&fields[1]).unwrap_or(0);
            }
        }
    }
    Ok((node_id, w, h))
}

fn clean_sender(conn: &zbus::Connection) -> Result<String, String> {
    let unique = conn
        .unique_name()
        .ok_or_else(|| "D-Bus connection has no unique name".to_string())?;
    Ok(unique.as_str().trim_start_matches(':').replace('.', "_"))
}

fn next_token(prefix: &str) -> String {
    let n = TOKEN_SEQ.fetch_add(1, Ordering::Relaxed);
    format!("{prefix}_{}_{n}", std::process::id())
}

fn value_as_str(v: Option<&OwnedValue>) -> Option<String> {
    let val = v?;
    String::try_from(val.try_clone().ok()?).ok()
}
