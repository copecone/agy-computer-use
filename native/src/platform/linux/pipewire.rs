use std::ffi::c_void;
use std::os::fd::RawFd;
use std::ptr;

use crate::platform::FrameMeta;

extern "C" {
    fn pw_cap_start(pw_fd: i32, node_id: u32) -> *mut c_void;
    fn pw_cap_latest_frame(
        cap: *mut c_void,
        timeout_ms: i32,
        out_data: *mut *mut u8,
        out_len: *mut usize,
        out_width: *mut i32,
        out_height: *mut i32,
        out_timestamp_ms: *mut i64,
    ) -> i32;
    fn pw_cap_free_buffer(buf: *mut u8);
    fn pw_cap_stop(cap: *mut c_void);
}

pub struct PipeWireCapture {
    handle: *mut c_void,
}

unsafe impl Send for PipeWireCapture {}
unsafe impl Sync for PipeWireCapture {}

impl PipeWireCapture {
    pub fn start(pw_fd: RawFd, node_id: u32) -> Result<Self, String> {
        let handle = unsafe { pw_cap_start(pw_fd, node_id) };
        if handle.is_null() {
            return Err(format!("failed to start PipeWire capture on node {node_id}"));
        }
        Ok(Self { handle })
    }

    pub fn latest_frame(&self, timeout_ms: i32) -> Result<(FrameMeta, Vec<u8>), String> {
        let mut ptr_out: *mut u8 = ptr::null_mut();
        let mut len: usize = 0;
        let mut width: i32 = 0;
        let mut height: i32 = 0;
        let mut ts_ms: i64 = 0;

        let rc = unsafe {
            pw_cap_latest_frame(
                self.handle,
                timeout_ms,
                &mut ptr_out,
                &mut len,
                &mut width,
                &mut height,
                &mut ts_ms,
            )
        };
        if rc != 0 || ptr_out.is_null() || len == 0 {
            return Err(format!("PipeWire frame not ready (rc={rc})"));
        }

        let bytes = unsafe {
            let slice = std::slice::from_raw_parts(ptr_out, len);
            let vec = slice.to_vec();
            pw_cap_free_buffer(ptr_out);
            vec
        };

        Ok((
            FrameMeta {
                width,
                height,
                stride: width * 4,
                format: "rgba8".to_string(),
                timestamp_ms: ts_ms,
            },
            bytes,
        ))
    }
}

impl Drop for PipeWireCapture {
    fn drop(&mut self) {
        if !self.handle.is_null() {
            unsafe { pw_cap_stop(self.handle) };
            self.handle = ptr::null_mut();
        }
    }
}
