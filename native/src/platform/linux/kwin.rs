// KDE Plasma 6 (and 5) KWin window enumeration and focus via D-Bus Scripting + zbus callback.

use std::fs;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tokio::sync::oneshot;
use zbus::interface;

use crate::platform::WindowInfo;

static SCRIPT_SEQ: AtomicU64 = AtomicU64::new(1);

struct KWinCallback {
    tx: Arc<Mutex<Option<oneshot::Sender<String>>>>,
}

#[interface(name = "org.agy.ComputerUse.KWinReply")]
impl KWinCallback {
    fn report(&self, payload: String) {
        if let Ok(mut slot) = self.tx.lock() {
            if let Some(tx) = slot.take() {
                let _ = tx.send(payload);
            }
        }
    }
}

pub async fn list_windows(conn: &zbus::Connection) -> Result<Vec<WindowInfo>, String> {
    let unique_name = conn
        .unique_name()
        .ok_or_else(|| "missing D-Bus unique name".to_string())?
        .to_string();
    let seq = SCRIPT_SEQ.fetch_add(1, Ordering::Relaxed);
    let obj_path = format!("/org/agy/ComputerUse/KWinReply/{seq}");

    let (tx, rx) = oneshot::channel::<String>();
    let cb = KWinCallback {
        tx: Arc::new(Mutex::new(Some(tx))),
    };
    conn.object_server()
        .at(obj_path.as_str(), cb)
        .await
        .map_err(|e| format!("register KWin callback: {e}"))?;

    let script = format!(
        r#"
(function() {{
  var wins = (typeof workspace.windowList === 'function') ? workspace.windowList() : workspace.clientList();
  var stack = workspace.stackingOrder || wins;
  var rank = {{}};
  for (var s = 0; s < stack.length; s++) {{
    if (stack[s]) rank[String(stack[s].internalId)] = s + 1;
  }}
  var active = workspace.activeWindow || workspace.activeClient;
  var out = [];
  for (var i = 0; i < wins.length; i++) {{
    var w = wins[i];
    if (!w || w.desktopWindow || w.dock || w.specialWindow || w.skipTaskbar) continue;
    var g = w.frameGeometry || w.geometry;
    if (!g || g.width <= 1 || g.height <= 1) continue;
    var mon = "";
    try {{
      if (w.output && w.output.name) mon = String(w.output.name);
    }} catch (e) {{}}
    var wid = String(w.internalId);
    out.push({{
      id: wid,
      title: String(w.caption || ""),
      app_id: String(w.resourceClass || w.desktopFileName || ""),
      pid: Number(w.pid || 0),
      x: Math.round(g.x),
      y: Math.round(g.y),
      width: Math.round(g.width),
      height: Math.round(g.height),
      monitor_id: mon,
      focused: (active && String(active.internalId) === wid) ? true : false,
      minimized: Boolean(w.minimized),
      stack_order: rank[wid] || (i + 1)
    }});
  }}
  callDBus("{unique_name}", "{obj_path}", "org.agy.ComputerUse.KWinReply", "Report", JSON.stringify(out));
}})();
"#
    );

    let result = run_kwin_script(conn, &script, Some(rx)).await;
    let _ = conn.object_server().remove::<KWinCallback, _>(obj_path.as_str()).await;

    let json = result?;
    serde_json::from_str::<Vec<WindowInfo>>(&json)
        .map_err(|e| format!("parse KWin window JSON: {e}"))
}

pub async fn focus_window(conn: &zbus::Connection, target_id: &str) -> Result<(), String> {
    let escaped = serde_json::to_string(target_id).map_err(|e| e.to_string())?;
    let script = format!(
        r#"
(function() {{
  var want = {escaped};
  var wins = (typeof workspace.windowList === 'function') ? workspace.windowList() : workspace.clientList();
  for (var i = 0; i < wins.length; i++) {{
    var w = wins[i];
    if (w && String(w.internalId) === want) {{
      if (w.minimized) w.minimized = false;
      if ('activeWindow' in workspace) workspace.activeWindow = w;
      else workspace.activeClient = w;
      break;
    }}
  }}
}})();
"#
    );
    let _ = run_kwin_script(conn, &script, None).await?;
    Ok(())
}

async fn run_kwin_script(
    conn: &zbus::Connection,
    script: &str,
    rx: Option<oneshot::Receiver<String>>,
) -> Result<String, String> {
    let seq = SCRIPT_SEQ.fetch_add(1, Ordering::Relaxed);
    let pid = std::process::id();
    let script_path = format!("/tmp/agy-cu-kwin-{pid}-{seq}.js");
    let plugin_name = format!("agy_cu_{pid}_{seq}");

    fs::write(&script_path, script).map_err(|e| format!("write temp KWin script: {e}"))?;

    let proxy = zbus::Proxy::new(conn, "org.kde.KWin", "/Scripting", "org.kde.kwin.Scripting")
        .await
        .map_err(|e| format!("KWin scripting proxy: {e}"))?;

    let script_id: i32 = proxy
        .call("loadScript", &(script_path.as_str(), plugin_name.as_str()))
        .await
        .map_err(|e| format!("KWin loadScript: {e}"))?;

    if script_id < 0 {
        let _ = fs::remove_file(&script_path);
        return Err("KWin loadScript returned -1".to_string());
    }

    // Plasma 6 uses /Scripting/Script<id>; Plasma 5 used /<id>.
    let run_path = format!("/Scripting/Script{script_id}");
    let run_res = async {
        let sp = zbus::Proxy::new(conn, "org.kde.KWin", run_path.as_str(), "org.kde.kwin.Script")
            .await
            .map_err(|e| e.to_string())?;
        sp.call::<_, _, ()>("run", &()).await.map_err(|e| e.to_string())
    }
    .await;

    if run_res.is_err() {
        let fallback_path = format!("/{script_id}");
        if let Ok(sp) = zbus::Proxy::new(conn, "org.kde.KWin", fallback_path.as_str(), "org.kde.kwin.Script").await {
            let _ = sp.call::<_, _, ()>("run", &()).await;
        }
    }

    let out = if let Some(rx) = rx {
        match tokio::time::timeout(Duration::from_millis(800), rx).await {
            Ok(Ok(s)) => Ok(s),
            Ok(Err(_)) => Err("KWin callback dropped".to_string()),
            Err(_) => Err("timed out waiting for KWin window list".to_string()),
        }
    } else {
        Ok(String::new())
    };

    let _: Result<bool, _> = proxy.call("unloadScript", &(plugin_name.as_str(),)).await;
    let _ = fs::remove_file(&script_path);
    out
}
