use std::fs::{self, File};
use std::io::Read;
use std::os::fd::AsRawFd;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use crate::ipc::IpcWriter;

const EV_KEY: u16 = 0x01;
const EV_REL: u16 = 0x02;
const REL_X: u16 = 0x00;
const REL_Y: u16 = 0x01;
const KEY_ESC: u16 = 1;
const KEY_LEFTCTRL: u16 = 29;
const KEY_RIGHTCTRL: u16 = 97;
const KEY_LEFTALT: u16 = 56;
const KEY_RIGHTALT: u16 = 100;

const MOUSE_PAUSE_THRESHOLD_PX: f64 = 28.0;
const MOUSE_WINDOW_MS: u64 = 350;
const STARTUP_GRACE_MS: u64 = 900;
const DOUBLE_ESC_WINDOW_MS: u64 = 450;

#[repr(C)]
#[derive(Clone, Copy)]
struct InputEvent {
    tv_sec: libc::time_t,
    tv_usec: libc::suseconds_t,
    type_: u16,
    code: u16,
    value: i32,
}

pub struct EvdevWatcher {
    stop: Arc<AtomicBool>,
    handle: Option<JoinHandle<()>>,
    pub mouse_armed: bool,
    pub key_armed: bool,
}

impl EvdevWatcher {
    /// Opens readable hardware /dev/input/event* devices (skipping virtual devices
    /// so agent-injected portal/uinput events never trigger false user takeovers).
    pub fn start(events: IpcWriter) -> Self {
        let mut files = Vec::new();
        let mut mouse_armed = false;
        let mut key_armed = false;

        if let Ok(entries) = fs::read_dir("/dev/input") {
            for entry in entries.flatten() {
                let name = entry.file_name().to_string_lossy().to_string();
                if !name.starts_with("event") {
                    continue;
                }
                let sys_name_path = format!("/sys/class/input/{name}/device/name");
                let dev_name = fs::read_to_string(&sys_name_path)
                    .unwrap_or_default()
                    .trim()
                    .to_ascii_lowercase();
                if is_virtual_device(&dev_name) {
                    continue;
                }
                let caps_ev = fs::read_to_string(format!("/sys/class/input/{name}/device/capabilities/ev"))
                    .unwrap_or_default();
                let ev_bits = u64::from_str_radix(caps_ev.trim(), 16).unwrap_or(0);
                let has_rel = (ev_bits & (1 << EV_REL)) != 0;
                let has_key = (ev_bits & (1 << EV_KEY)) != 0;
                if !has_rel && !has_key {
                    continue;
                }

                let path = entry.path();
                if let Ok(file) = File::open(&path) {
                    let fd = file.as_raw_fd();
                    unsafe {
                        let flags = libc::fcntl(fd, libc::F_GETFL);
                        libc::fcntl(fd, libc::F_SETFL, flags | libc::O_NONBLOCK);
                    }
                    if has_rel {
                        mouse_armed = true;
                    }
                    if has_key {
                        key_armed = true;
                    }
                    files.push(file);
                }
            }
        }

        let stop = Arc::new(AtomicBool::new(false));
        if files.is_empty() {
            return Self {
                stop,
                handle: None,
                mouse_armed: false,
                key_armed: false,
            };
        }

        let stop_clone = stop.clone();
        let handle = thread::spawn(move || {
            watch_loop(files, stop_clone, events);
        });

        Self {
            stop,
            handle: Some(handle),
            mouse_armed,
            key_armed,
        }
    }

    pub fn stop(&mut self) {
        self.stop.store(true, Ordering::SeqCst);
        if let Some(h) = self.handle.take() {
            let _ = h.join();
        }
    }
}

impl Drop for EvdevWatcher {
    fn drop(&mut self) {
        self.stop();
    }
}

fn is_virtual_device(name: &str) -> bool {
    name.contains("virtual")
        || name.contains("uinput")
        || name.contains("ydotool")
        || name.contains("libei")
        || name.contains("remote")
        || name.contains("xtest")
        || name.contains("portal")
}

fn watch_loop(mut files: Vec<File>, stop: Arc<AtomicBool>, events: IpcWriter) {
    let mut pollfds: Vec<libc::pollfd> = files
        .iter()
        .map(|f| libc::pollfd {
            fd: f.as_raw_fd(),
            events: libc::POLLIN,
            revents: 0,
        })
        .collect();

    let ev_size = std::mem::size_of::<InputEvent>();
    let mut buf = vec![0u8; ev_size * 32];

    let started_at = Instant::now();
    let mut acc_dx: i32 = 0;
    let mut acc_dy: i32 = 0;
    let mut acc_since = Instant::now();
    let mut last_mouse_emit = Instant::now() - Duration::from_secs(5);

    let mut ctrl_down = false;
    let mut alt_down = false;
    let mut last_esc = Instant::now() - Duration::from_secs(5);

    while !stop.load(Ordering::Relaxed) {
        let rc = unsafe { libc::poll(pollfds.as_mut_ptr(), pollfds.len() as libc::nfds_t, 80) };
        if rc <= 0 {
            continue;
        }
        let now = Instant::now();
        if now.duration_since(acc_since) > Duration::from_millis(MOUSE_WINDOW_MS) {
            acc_dx = 0;
            acc_dy = 0;
            acc_since = now;
        }

        for (i, pfd) in pollfds.iter().enumerate() {
            if (pfd.revents & libc::POLLIN) == 0 {
                continue;
            }
            loop {
                match files[i].read(&mut buf) {
                    Ok(n) if n >= ev_size => {
                        let count = n / ev_size;
                        for k in 0..count {
                            let ev: InputEvent = unsafe {
                                std::ptr::read_unaligned(buf.as_ptr().add(k * ev_size) as *const InputEvent)
                            };
                            match ev.type_ {
                                EV_REL => {
                                    // Brief grace window after session start so hands lifting off
                                    // the mouse after approving a prompt do not instantly pause.
                                    if now.duration_since(started_at)
                                        < Duration::from_millis(STARTUP_GRACE_MS)
                                    {
                                        continue;
                                    }
                                    if ev.code == REL_X {
                                        acc_dx += ev.value;
                                    } else if ev.code == REL_Y {
                                        acc_dy += ev.value;
                                    }
                                    let dist = ((acc_dx as f64).powi(2) + (acc_dy as f64).powi(2)).sqrt();
                                    if dist >= MOUSE_PAUSE_THRESHOLD_PX
                                        && now.duration_since(last_mouse_emit) > Duration::from_millis(500)
                                    {
                                        events.emit_user_mouse_move(acc_dx, acc_dy);
                                        last_mouse_emit = now;
                                        acc_dx = 0;
                                        acc_dy = 0;
                                        acc_since = now;
                                    }
                                }
                                EV_KEY => {
                                    let pressed = ev.value != 0;
                                    match ev.code {
                                        KEY_LEFTCTRL | KEY_RIGHTCTRL => ctrl_down = pressed,
                                        KEY_LEFTALT | KEY_RIGHTALT => alt_down = pressed,
                                        KEY_ESC if ev.value == 1 => {
                                            if ctrl_down && alt_down {
                                                events.emit_abort("hotkey_ctrl_alt_esc");
                                            } else if now.duration_since(last_esc)
                                                <= Duration::from_millis(DOUBLE_ESC_WINDOW_MS)
                                            {
                                                events.emit_abort("hotkey_double_esc");
                                                last_esc = now - Duration::from_secs(5);
                                            } else {
                                                last_esc = now;
                                            }
                                        }
                                        _ => {}
                                    }
                                }
                                _ => {}
                            }
                        }
                    }
                    _ => break,
                }
            }
        }
    }
}
