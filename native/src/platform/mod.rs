use serde::{Deserialize, Serialize};

use crate::ipc::IpcWriter;

#[cfg(target_os = "linux")]
pub mod linux;
#[cfg(target_os = "macos")]
pub mod macos;
#[cfg(target_os = "windows")]
pub mod windows;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MonitorInfo {
    pub id: String,
    pub name: String,
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    pub scale: f64,
    pub primary: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WindowInfo {
    pub id: String,
    pub title: String,
    pub app_id: String,
    pub pid: i32,
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    pub monitor_id: String,
    pub focused: bool,
    pub minimized: bool,
    #[serde(default)]
    pub stack_order: i32,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CaptureInfo {
    pub stream_width: i32,
    pub stream_height: i32,
    pub monitor_id: String,
    pub restore_token: String,
    pub hotkey_armed: bool,
    pub mouse_watch_armed: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FrameMeta {
    pub width: i32,
    pub height: i32,
    pub stride: i32,
    pub format: String,
    pub timestamp_ms: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OverlayState {
    pub visible: bool,
    pub state: String,
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    #[serde(default)]
    pub monitor_name: String,
    #[serde(default)]
    pub label: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct PlatformInfo {
    pub platform: &'static str,
    pub session_type: String,
    pub capabilities: Vec<&'static str>,
}

pub trait Platform {
    fn info(&self) -> PlatformInfo;
    fn list_monitors(&self) -> Result<Vec<MonitorInfo>, String>;
    fn list_windows(&self) -> Result<Vec<WindowInfo>, String>;
    fn get_focused_window(&self) -> Result<Option<WindowInfo>, String>;
    fn start_capture(
        &mut self,
        monitor_id: &str,
        restore_token: &str,
        events: IpcWriter,
    ) -> Result<CaptureInfo, String>;
    fn stop_capture(&mut self) -> Result<(), String>;
    fn capture_frame(&self) -> Result<(FrameMeta, Vec<u8>), String>;
    fn inject_mouse_move(
        &self,
        logical_x: i32,
        logical_y: i32,
        stream_x: f64,
        stream_y: f64,
    ) -> Result<(), String>;
    fn inject_mouse_button(&self, button: &str, pressed: bool) -> Result<(), String>;
    fn inject_mouse_scroll(&self, dx: f64, dy: f64) -> Result<(), String>;
    fn inject_key(&self, key: &str, pressed: bool) -> Result<(), String>;
    fn inject_text(&self, text: &str) -> Result<(), String>;
    fn focus_window(&self, id: &str) -> Result<(), String>;
    fn update_overlay(&mut self, state: OverlayState, events: IpcWriter) -> Result<(), String>;
}

pub fn create_platform() -> Box<dyn Platform> {
    #[cfg(target_os = "linux")]
    {
        Box::new(linux::LinuxPlatform::new())
    }
    #[cfg(target_os = "macos")]
    {
        Box::new(macos::MacosPlatform::new())
    }
    #[cfg(target_os = "windows")]
    {
        Box::new(windows::WindowsPlatform::new())
    }
}
