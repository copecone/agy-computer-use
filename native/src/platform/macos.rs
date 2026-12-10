// macOS backend scaffold implementing the cross-platform Platform trait.
// Target native APIs:
// - Screen capture: ScreenCaptureKit (SCContentFilter excluding Antigravity PIDs)
// - Input injection: CoreGraphics CGEventPost
// - Window listing / focus: CGWindowListCopyWindowInfo + AXUIElement
// - Abort hotkey + physical mouse guard: CGEventTap (checks kCGEventSourceStateID)
// - Smooth 60fps border overlay: borderless NSWindow (ignoresMouseEvents = true) + CALayer / Metal

use crate::ipc::IpcWriter;
use crate::platform::{CaptureInfo, FrameMeta, MonitorInfo, OverlayState, Platform, PlatformInfo, WindowInfo};

pub struct MacosPlatform;

impl MacosPlatform {
    pub fn new() -> Self {
        Self
    }
}

impl Platform for MacosPlatform {
    fn info(&self) -> PlatformInfo {
        PlatformInfo {
            platform: "macos",
            session_type: "quartz".to_string(),
            capabilities: vec!["scaffold"],
        }
    }

    fn list_monitors(&self) -> Result<Vec<MonitorInfo>, String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn list_windows(&self) -> Result<Vec<WindowInfo>, String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn get_focused_window(&self) -> Result<Option<WindowInfo>, String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn start_capture(&mut self, _: &str, _: &str, _: IpcWriter) -> Result<CaptureInfo, String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn stop_capture(&mut self) -> Result<(), String> {
        Ok(())
    }
    fn capture_frame(&self) -> Result<(FrameMeta, Vec<u8>), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_mouse_move(&self, _: i32, _: i32, _: f64, _: f64) -> Result<(), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_mouse_button(&self, _: &str, _: bool) -> Result<(), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_mouse_scroll(&self, _: f64, _: f64) -> Result<(), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_key(&self, _: &str, _: bool) -> Result<(), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn inject_text(&self, _: &str) -> Result<(), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn focus_window(&self, _: &str) -> Result<(), String> {
        Err("macOS backend not yet implemented (scaffold ready)".to_string())
    }
    fn update_overlay(&mut self, _: OverlayState, _: IpcWriter) -> Result<(), String> {
        Ok(())
    }
}
