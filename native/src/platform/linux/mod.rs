mod evdev_watch;
mod keycodes;
mod kwin;
mod monitors;
mod overlay;
mod pipewire;
mod portal;

use std::env;
use std::thread;
use std::time::Duration;

use tokio::runtime::Runtime;

use crate::ipc::IpcWriter;
use crate::platform::{CaptureInfo, FrameMeta, MonitorInfo, OverlayState, Platform, PlatformInfo, WindowInfo};

use evdev_watch::EvdevWatcher;
use overlay::WaylandOverlay;
use pipewire::PipeWireCapture;
use portal::PortalSession;

pub struct LinuxPlatform {
    rt: Runtime,
    dbus: Option<zbus::Connection>,
    portal: Option<PortalSession>,
    capture: Option<PipeWireCapture>,
    watcher: Option<EvdevWatcher>,
    overlay: WaylandOverlay,
}

impl LinuxPlatform {
    pub fn new() -> Self {
        let rt = tokio::runtime::Builder::new_multi_thread()
            .worker_threads(2)
            .enable_all()
            .build()
            .expect("create tokio runtime");
        let dbus = rt.block_on(zbus::Connection::session()).ok();
        Self {
            rt,
            dbus,
            portal: None,
            capture: None,
            watcher: None,
            overlay: WaylandOverlay::new(),
        }
    }

    fn ensure_dbus(&mut self) -> Result<zbus::Connection, String> {
        if let Some(ref c) = self.dbus {
            return Ok(c.clone());
        }
        let c = self
            .rt
            .block_on(zbus::Connection::session())
            .map_err(|e| format!("connect session D-Bus: {e}"))?;
        self.dbus = Some(c.clone());
        Ok(c)
    }

    fn get_dbus(&self) -> Result<zbus::Connection, String> {
        if let Some(ref c) = self.dbus {
            return Ok(c.clone());
        }
        self.rt
            .block_on(zbus::Connection::session())
            .map_err(|e| format!("connect session D-Bus: {e}"))
    }
}

impl Platform for LinuxPlatform {
    fn info(&self) -> PlatformInfo {
        let session_type = env::var("XDG_SESSION_TYPE").unwrap_or_else(|_| "wayland".to_string());
        PlatformInfo {
            platform: "linux",
            session_type,
            capabilities: vec![
                "portal_screencast",
                "portal_remotedesktop",
                "pipewire_capture",
                "kwin_windows",
                "wayland_layer_shell_overlay",
                "evdev_mouse_guard",
            ],
        }
    }

    fn list_monitors(&self) -> Result<Vec<MonitorInfo>, String> {
        monitors::list_monitors()
    }

    fn list_windows(&self) -> Result<Vec<WindowInfo>, String> {
        let conn = self.get_dbus()?;
        self.rt.block_on(kwin::list_windows(&conn))
    }

    fn get_focused_window(&self) -> Result<Option<WindowInfo>, String> {
        let wins = self.list_windows()?;
        Ok(wins.into_iter().find(|w| w.focused))
    }

    fn start_capture(
        &mut self,
        monitor_id: &str,
        restore_token: &str,
        events: IpcWriter,
    ) -> Result<CaptureInfo, String> {
        let _ = self.stop_capture();

        let conn = self.ensure_dbus()?;
        let portal = self
            .rt
            .block_on(PortalSession::start(conn, restore_token, events.clone()))?;

        let pw = PipeWireCapture::start(portal.raw_pw_fd(), portal.node_id)?;
        let watcher = EvdevWatcher::start(events);

        let info = CaptureInfo {
            stream_width: portal.stream_width,
            stream_height: portal.stream_height,
            monitor_id: monitor_id.to_string(),
            restore_token: portal.restore_token.clone(),
            hotkey_armed: portal.hotkey_armed || watcher.key_armed,
            mouse_watch_armed: watcher.mouse_armed,
        };

        self.portal = Some(portal);
        self.capture = Some(pw);
        self.watcher = Some(watcher);
        Ok(info)
    }

    fn stop_capture(&mut self) -> Result<(), String> {
        self.overlay.hide();
        if let Some(mut w) = self.watcher.take() {
            w.stop();
        }
        self.capture = None;
        if let Some(p) = self.portal.take() {
            self.rt.block_on(p.close());
        }
        Ok(())
    }

    fn capture_frame(&self) -> Result<(FrameMeta, Vec<u8>), String> {
        let cap = self
            .capture
            .as_ref()
            .ok_or_else(|| "capture stream not active".to_string())?;
        cap.latest_frame(2000)
    }

    fn inject_mouse_move(
        &self,
        _logical_x: i32,
        _logical_y: i32,
        stream_x: f64,
        stream_y: f64,
    ) -> Result<(), String> {
        let p = self
            .portal
            .as_ref()
            .ok_or_else(|| "input portal not active".to_string())?;
        self.rt.block_on(p.move_pointer_abs(stream_x, stream_y))
    }

    fn inject_mouse_button(&self, button: &str, pressed: bool) -> Result<(), String> {
        let p = self
            .portal
            .as_ref()
            .ok_or_else(|| "input portal not active".to_string())?;
        let code = keycodes::mouse_button_code(button)?;
        self.rt.block_on(p.pointer_button(code, pressed))
    }

    fn inject_mouse_scroll(&self, dx: f64, dy: f64) -> Result<(), String> {
        let p = self
            .portal
            .as_ref()
            .ok_or_else(|| "input portal not active".to_string())?;
        self.rt.block_on(p.pointer_scroll(dx, dy))
    }

    fn inject_key(&self, key: &str, pressed: bool) -> Result<(), String> {
        let p = self
            .portal
            .as_ref()
            .ok_or_else(|| "input portal not active".to_string())?;
        let sym = keycodes::key_name_to_keysym(key)?;
        self.rt.block_on(p.keyboard_keysym(sym, pressed))
    }

    fn inject_text(&self, text: &str) -> Result<(), String> {
        let p = self
            .portal
            .as_ref()
            .ok_or_else(|| "input portal not active".to_string())?;
        for ch in text.chars() {
            let sym = keycodes::char_to_keysym(ch) as i32;
            self.rt.block_on(p.keyboard_keysym(sym, true))?;
            thread::sleep(Duration::from_millis(6));
            self.rt.block_on(p.keyboard_keysym(sym, false))?;
            thread::sleep(Duration::from_millis(4));
        }
        Ok(())
    }

    fn focus_window(&self, id: &str) -> Result<(), String> {
        let conn = self.get_dbus()?;
        self.rt.block_on(kwin::focus_window(&conn, id))
    }

    fn update_overlay(&mut self, state: OverlayState, events: IpcWriter) -> Result<(), String> {
        self.overlay.update(state, events)
    }
}
