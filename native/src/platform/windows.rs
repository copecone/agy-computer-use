// Windows backend scaffold implementing the cross-platform Platform trait.
// Target native APIs:
// - Screen capture: DXGI Desktop Duplication / Windows.Graphics.Capture
// - Input injection: Win32 SendInput
// - Window listing / focus: EnumWindows + DwmGetWindowAttribute(DWMWA_EXTENDED_FRAME_BOUNDS)
// - Abort hotkey + physical mouse guard: RegisterHotKey + WH_MOUSE_LL (checks LLMHF_INJECTED)
// - Smooth 60fps border overlay: WS_EX_LAYERED | WS_EX_TRANSPARENT | WS_EX_TOPMOST + Direct2D/DirectComposition

use crate::ipc::IpcWriter;
use crate::platform::{CaptureInfo, FrameMeta, MonitorInfo, OverlayState, Platform, PlatformInfo, WindowInfo};

pub struct WindowsPlatform;

impl WindowsPlatform {
    pub fn new() -> Self {
        Self
    }
}

impl Platform for WindowsPlatform {
    fn info(&self) -> PlatformInfo {
        PlatformInfo {
            platform: "windows",
            session_type: "win32".to_string(),
            capabilities: vec!["scaffold"],
        }
    }

    fn list_monitors(&self) -> Result<Vec<MonitorInfo>, String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn list_windows(&self) -> Result<Vec<WindowInfo>, String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn get_focused_window(&self) -> Result<Option<WindowInfo>, String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn start_capture(&mut self, _: &str, _: &str, _: IpcWriter) -> Result<CaptureInfo, String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn stop_capture(&mut self) -> Result<(), String> {
        Ok(())
    }
    fn capture_frame(&self) -> Result<(FrameMeta, Vec<u8>), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_mouse_move(&self, _: i32, _: i32, _: f64, _: f64) -> Result<(), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_mouse_button(&self, _: &str, _: bool) -> Result<(), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_mouse_scroll(&self, _: f64, _: f64) -> Result<(), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_key(&self, _: &str, _: bool) -> Result<(), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_text(&self, _: &str) -> Result<(), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn focus_window(&self, _: &str) -> Result<(), String> {
        Err("Windows backend not yet implemented (scaffold ready)".to_string())
    }
    fn update_overlay(&mut self, _: OverlayState, _: IpcWriter) -> Result<(), String> {
        Ok(())
    }
}
