// Smooth 60fps click-through Wayland glowing border overlay (zwlr_layer_shell_v1).
//
// Visual design:
// - Soft luminous animated aurora border (cyan -> indigo -> violet when active;
//   warm pulsing amber when paused) with rounded corners and feathered inner glow.
// - Smooth cubic ease-out interpolation when transitioning between monitor and
//   selected window bounds.
// - 100% click-through everywhere except a compact frosted top-center pill with
//   an interactive STOP button.

use std::ffi::CString;
use std::fs::File;
use std::os::fd::{AsFd, FromRawFd};
use std::ptr;
use std::sync::{Arc, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use wayland_client::protocol::{
    wl_buffer, wl_compositor, wl_output, wl_pointer, wl_region, wl_registry, wl_seat, wl_shm,
    wl_shm_pool, wl_surface,
};
use wayland_client::{Connection, Dispatch, QueueHandle, WEnum};
use wayland_protocols_wlr::layer_shell::v1::client::{zwlr_layer_shell_v1, zwlr_layer_surface_v1};

use crate::ipc::IpcWriter;
use crate::platform::OverlayState;

const BORDER_BAND: i32 = 24; // outer glow + crisp core thickness in pixels
const PILL_W_ACTIVE: i32 = 244;
const PILL_W_PAUSED: i32 = 286;
const PILL_H: i32 = 34;
const STOP_BTN_W: i32 = 64;
const RESUME_BTN_W: i32 = 76;
const BTN_MARGIN: i32 = 6;

#[derive(Clone)]
struct SharedTarget {
    state: OverlayState,
    shutdown: bool,
}

pub struct WaylandOverlay {
    shared: Arc<Mutex<SharedTarget>>,
    thread: Option<JoinHandle<()>>,
}

impl WaylandOverlay {
    pub fn update(&mut self, state: OverlayState, events: IpcWriter) -> Result<(), String> {
        if !state.visible {
            self.hide();
            return Ok(());
        }

        if let Ok(mut guard) = self.shared.lock() {
            guard.state = state;
            guard.shutdown = false;
        }

        if self.thread.is_none() {
            let shared = self.shared.clone();
            let handle = thread::spawn(move || {
                if let Err(e) = run_overlay_loop(shared, events) {
                    eprintln!("[agy-cu-native] overlay exited: {e}");
                }
            });
            self.thread = Some(handle);
        }
        Ok(())
    }

    pub fn hide(&mut self) {
        if let Ok(mut guard) = self.shared.lock() {
            guard.state.visible = false;
            guard.shutdown = true;
        }
        if let Some(h) = self.thread.take() {
            let _ = h.join();
        }
    }

    pub fn new() -> Self {
        Self {
            shared: Arc::new(Mutex::new(SharedTarget {
                state: OverlayState {
                    visible: false,
                    state: "active".to_string(),
                    x: 0,
                    y: 0,
                    width: 0,
                    height: 0,
                    monitor_name: String::new(),
                    label: String::new(),
                },
                shutdown: false,
            })),
            thread: None,
        }
    }
}

impl Drop for WaylandOverlay {
    fn drop(&mut self) {
        self.hide();
    }
}

struct ShmBuffer {
    _file: File,
    ptr: *mut u8,
    len: usize,
    width: i32,
    height: i32,
    pool: wl_shm_pool::WlShmPool,
    buffer: wl_buffer::WlBuffer,
    prev_rect: Option<[i32; 4]>,
    prev_pill: Option<(i32, i32, i32, i32)>,
    initialized: bool,
}

impl ShmBuffer {
    fn new(
        shm: &wl_shm::WlShm,
        qh: &QueueHandle<AppState>,
        width: i32,
        height: i32,
        slot: usize,
    ) -> Result<Self, String> {
        let len = (width as usize) * (height as usize) * 4;
        let name = CString::new("agy-cu-overlay").unwrap();
        let fd = unsafe { libc::memfd_create(name.as_ptr(), libc::MFD_CLOEXEC) };
        if fd < 0 {
            return Err("memfd_create failed".to_string());
        }
        let file = unsafe { File::from_raw_fd(fd) };
        file.set_len(len as u64).map_err(|e| format!("ftruncate: {e}"))?;

        let map = unsafe {
            libc::mmap(
                ptr::null_mut(),
                len,
                libc::PROT_READ | libc::PROT_WRITE,
                libc::MAP_SHARED,
                fd,
                0,
            )
        };
        if map == libc::MAP_FAILED {
            return Err("mmap shm failed".to_string());
        }

        let pool = shm.create_pool(file.as_fd(), len as i32, qh, ());
        let buffer = pool.create_buffer(0, width, height, width * 4, wl_shm::Format::Argb8888, qh, slot);

        Ok(Self {
            _file: file,
            ptr: map as *mut u8,
            len,
            width,
            height,
            pool,
            buffer,
            prev_rect: None,
            prev_pill: None,
            initialized: false,
        })
    }

    fn pixels_mut(&mut self) -> &mut [u32] {
        unsafe { std::slice::from_raw_parts_mut(self.ptr as *mut u32, self.len / 4) }
    }
}

impl Drop for ShmBuffer {
    fn drop(&mut self) {
        self.buffer.destroy();
        self.pool.destroy();
        unsafe {
            libc::munmap(self.ptr as *mut libc::c_void, self.len);
        }
    }
}

struct OutputEntry {
    wl: wl_output::WlOutput,
    name: String,
}

struct AppState {
    compositor: Option<wl_compositor::WlCompositor>,
    shm: Option<wl_shm::WlShm>,
    layer_shell: Option<zwlr_layer_shell_v1::ZwlrLayerShellV1>,
    seat: Option<wl_seat::WlSeat>,
    pointer: Option<wl_pointer::WlPointer>,
    outputs: Vec<OutputEntry>,

    configured: bool,
    closed: bool,
    surface_w: i32,
    surface_h: i32,

    pointer_x: f64,
    pointer_y: f64,
    pointer_inside: bool,
    stop_rect: (i32, i32, i32, i32),           // x, y, w, h
    resume_rect: Option<(i32, i32, i32, i32)>, // only present while paused
    buf_busy: [bool; 3],
    events: IpcWriter,
}

fn run_overlay_loop(shared: Arc<Mutex<SharedTarget>>, events: IpcWriter) -> Result<(), String> {
    let conn = Connection::connect_to_env().map_err(|e| format!("wayland connect: {e}"))?;
    let mut event_queue = conn.new_event_queue();
    let qh = event_queue.handle();

    let mut app = AppState {
        compositor: None,
        shm: None,
        layer_shell: None,
        seat: None,
        pointer: None,
        outputs: Vec::new(),
        configured: false,
        closed: false,
        surface_w: 0,
        surface_h: 0,
        pointer_x: 0.0,
        pointer_y: 0.0,
        pointer_inside: false,
        stop_rect: (0, 0, 0, 0),
        resume_rect: None,
        buf_busy: [false; 3],
        events,
    };

    conn.display().get_registry(&qh, ());
    event_queue.roundtrip(&mut app).map_err(|e| e.to_string())?;
    event_queue.roundtrip(&mut app).map_err(|e| e.to_string())?;

    let compositor = app
        .compositor
        .clone()
        .ok_or_else(|| "missing wl_compositor".to_string())?;
    let shm = app.shm.clone().ok_or_else(|| "missing wl_shm".to_string())?;
    let layer_shell = app
        .layer_shell
        .clone()
        .ok_or_else(|| "compositor does not support zwlr_layer_shell_v1".to_string())?;

    let initial_mon = shared
        .lock()
        .map(|s| s.state.monitor_name.clone())
        .unwrap_or_default();
    let chosen_output = app
        .outputs
        .iter()
        .find(|o| !initial_mon.is_empty() && o.name == initial_mon)
        .map(|o| &o.wl);

    let surface = compositor.create_surface(&qh, ());
    let layer_surface = layer_shell.get_layer_surface(
        &surface,
        chosen_output,
        zwlr_layer_shell_v1::Layer::Overlay,
        "agy-computer-use-border".to_string(),
        &qh,
        (),
    );

    layer_surface.set_anchor(
        zwlr_layer_surface_v1::Anchor::Top
            | zwlr_layer_surface_v1::Anchor::Bottom
            | zwlr_layer_surface_v1::Anchor::Left
            | zwlr_layer_surface_v1::Anchor::Right,
    );
    layer_surface.set_exclusive_zone(-1);
    layer_surface.set_keyboard_interactivity(zwlr_layer_surface_v1::KeyboardInteractivity::None);
    surface.commit();

    // Wait for initial configure with surface dimensions.
    while !app.configured && !app.closed {
        event_queue.blocking_dispatch(&mut app).map_err(|e| e.to_string())?;
    }
    if app.closed || app.surface_w <= 0 || app.surface_h <= 0 {
        return Ok(());
    }

    let mut bufs = [
        ShmBuffer::new(&shm, &qh, app.surface_w, app.surface_h, 0)?,
        ShmBuffer::new(&shm, &qh, app.surface_w, app.surface_h, 1)?,
        ShmBuffer::new(&shm, &qh, app.surface_w, app.surface_h, 2)?,
    ];

    // Animated border rect in surface coordinates (lerped smoothly at 60fps).
    let mut cur_rect: Option<[f32; 4]> = None;
    let mut last_input_regions: ((i32, i32, i32, i32), Option<(i32, i32, i32, i32)>) =
        ((0, 0, 0, 0), None);
    let start_time = Instant::now();
    let frame_dt = Duration::from_micros(16_666);

    loop {
        let frame_start = Instant::now();
        let _ = event_queue.dispatch_pending(&mut app);
        let _ = conn.flush();
        if let Some(guard) = conn.prepare_read() {
            let _ = guard.read();
        }
        let _ = event_queue.dispatch_pending(&mut app);

        let snap = match shared.lock() {
            Ok(g) => g.clone(),
            Err(_) => break,
        };
        if snap.shutdown || !snap.state.visible || app.closed {
            break;
        }

        // Pick a buffer released by the compositor so we never write while KWin reads it.
        let Some(buf_idx) = app.buf_busy.iter().position(|&busy| !busy) else {
            thread::sleep(Duration::from_millis(4));
            continue;
        };

        // Compute target rect clamped inside surface.
        let tw = if snap.state.width > 0 {
            snap.state.width.min(app.surface_w)
        } else {
            app.surface_w
        };
        let th = if snap.state.height > 0 {
            snap.state.height.min(app.surface_h)
        } else {
            app.surface_h
        };
        let tx = snap.state.x.clamp(0, (app.surface_w - tw).max(0));
        let ty = snap.state.y.clamp(0, (app.surface_h - th).max(0));
        let target = [tx as f32, ty as f32, tw as f32, th as f32];

        let cur = match cur_rect {
            None => target,
            Some(c) => {
                // Smooth exponential ease-out at 60fps.
                let k = 0.22f32;
                let mut n = [
                    c[0] + (target[0] - c[0]) * k,
                    c[1] + (target[1] - c[1]) * k,
                    c[2] + (target[2] - c[2]) * k,
                    c[3] + (target[3] - c[3]) * k,
                ];
                for i in 0..4 {
                    if (n[i] - target[i]).abs() < 0.5 {
                        n[i] = target[i];
                    }
                }
                n
            }
        };
        cur_rect = Some(cur);

        let rx = cur[0].round() as i32;
        let ry = cur[1].round() as i32;
        let rw = cur[2].round() as i32;
        let rh = cur[3].round() as i32;

        let paused = snap.state.state == "paused";
        let pill_w = if paused { PILL_W_PAUSED } else { PILL_W_ACTIVE };
        // Bottom-center floating pill inside the border so it never obstructs browser tabs or title bars.
        let pill_x = (rx + (rw - pill_w) / 2).clamp(8, (app.surface_w - pill_w - 8).max(8));
        let pill_y = (ry + rh - PILL_H - 14).clamp(8, (app.surface_h - PILL_H - 8).max(8));
        let pill_rect = (pill_x, pill_y, pill_w, PILL_H);
        let stop_rect = (
            pill_x + pill_w - STOP_BTN_W - BTN_MARGIN,
            pill_y + BTN_MARGIN,
            STOP_BTN_W,
            PILL_H - BTN_MARGIN * 2,
        );
        let resume_rect = if paused {
            Some((
                stop_rect.0 - RESUME_BTN_W - BTN_MARGIN,
                pill_y + BTN_MARGIN,
                RESUME_BTN_W,
                PILL_H - BTN_MARGIN * 2,
            ))
        } else {
            None
        };
        app.stop_rect = stop_rect;
        app.resume_rect = resume_rect;

        // Keep entire screen click-through EXCEPT interactive STOP (and RESUME when paused) buttons.
        if (stop_rect, resume_rect) != last_input_regions {
            let region = compositor.create_region(&qh, ());
            region.add(stop_rect.0, stop_rect.1, stop_rect.2, stop_rect.3);
            if let Some(rr) = resume_rect {
                region.add(rr.0, rr.1, rr.2, rr.3);
            }
            surface.set_input_region(Some(&region));
            region.destroy();
            last_input_regions = (stop_rect, resume_rect);
        }

        let t = start_time.elapsed().as_secs_f32();
        let fade_in = (t / 0.20).clamp(0.0, 1.0);
        let stop_hovered = app.pointer_inside
            && point_in_rect(app.pointer_x as i32, app.pointer_y as i32, stop_rect);
        let resume_hovered = app.pointer_inside
            && resume_rect
                .map(|rr| point_in_rect(app.pointer_x as i32, app.pointer_y as i32, rr))
                .unwrap_or(false);

        let buf = &mut bufs[buf_idx];
        let sw = buf.width;
        let sh = buf.height;
        let prev_rect = buf.prev_rect;
        let prev_pill = buf.prev_pill;
        let was_init = buf.initialized;
        let pixels = buf.pixels_mut();

        // Clear THIS buffer's own previous border and pill rects (prevents multi-buffer ghosting).
        if !was_init {
            pixels.fill(0);
        } else {
            if let Some(pr) = prev_rect {
                clear_border_only(pixels, sw, sh, pr);
            }
            if let Some(pp) = prev_pill {
                clear_rect(pixels, sw, sh, pp.0 - 6, pp.1 - 6, pp.2 + 12, pp.3 + 12);
            }
        }

        draw_glowing_border(pixels, sw, sh, rx, ry, rw, rh, t, fade_in, paused);
        draw_status_pill(
            pixels,
            sw,
            sh,
            pill_rect,
            stop_rect,
            resume_rect,
            t,
            fade_in,
            paused,
            stop_hovered,
            resume_hovered,
        );

        buf.initialized = true;
        buf.prev_rect = Some([rx, ry, rw, rh]);
        buf.prev_pill = Some(pill_rect);
        app.buf_busy[buf_idx] = true;

        surface.attach(Some(&buf.buffer), 0, 0);
        surface.damage_buffer(0, 0, sw, sh);
        surface.commit();
        let _ = conn.flush();

        let elapsed = frame_start.elapsed();
        if elapsed < frame_dt {
            thread::sleep(frame_dt - elapsed);
        }
    }

    layer_surface.destroy();
    surface.destroy();
    let _ = conn.flush();
    Ok(())
}

fn clear_border_only(pixels: &mut [u32], sw: i32, sh: i32, r: [i32; 4]) {
    let pad = BORDER_BAND + 22;
    let [rx, ry, rw, rh] = r;
    clear_rect(pixels, sw, sh, rx - 4, ry - 4, rw + 8, pad + 8);
    clear_rect(pixels, sw, sh, rx - 4, ry + rh - pad - 4, rw + 8, pad + 8);
    clear_rect(pixels, sw, sh, rx - 4, ry - 4, pad + 8, rh + 8);
    clear_rect(pixels, sw, sh, rx + rw - pad - 4, ry - 4, pad + 8, rh + 8);
}

fn clear_rect(pixels: &mut [u32], sw: i32, sh: i32, x: i32, y: i32, w: i32, h: i32) {
    let x0 = x.clamp(0, sw);
    let y0 = y.clamp(0, sh);
    let x1 = (x + w).clamp(0, sw);
    let y1 = (y + h).clamp(0, sh);
    for py in y0..y1 {
        let row = (py as usize) * (sw as usize);
        pixels[row + x0 as usize..row + x1 as usize].fill(0);
    }
}

/// Renders a luminous border flush to the outer window/monitor edges with silky
/// rounded inner corners and a flowing gradient halo.
fn draw_glowing_border(
    pixels: &mut [u32],
    sw: i32,
    sh: i32,
    rx: i32,
    ry: i32,
    rw: i32,
    rh: i32,
    t: f32,
    fade_in: f32,
    paused: bool,
) {
    if rw < 24 || rh < 24 {
        return;
    }
    let band = BORDER_BAND;
    let core_w = 3.2f32;
    let inner_radius = 16.0f32.min(rw as f32 * 0.2).min(rh as f32 * 0.2);
    let cx = rx as f32 + rw as f32 * 0.5;
    let cy = ry as f32 + rh as f32 * 0.5;
    let inner_hw = (rw as f32 * 0.5 - core_w).max(1.0);
    let inner_hh = (rh as f32 * 0.5 - core_w).max(1.0);

    // Calm slow breathing when paused; lively subtle pulse when active.
    let breathe = if paused {
        0.52 + 0.14 * (t * 2.0).sin()
    } else {
        0.86 + 0.14 * (t * 2.1).sin()
    };

    let y0 = ry.clamp(0, sh);
    let y1 = (ry + rh).clamp(0, sh);
    let x0 = rx.clamp(0, sw);
    let x1 = (rx + rw).clamp(0, sw);

    let corner_span = (band + inner_radius.ceil() as i32).min(rw / 2).min(rh / 2);

    for py in y0..y1 {
        let in_v_band = py < ry + corner_span || py >= ry + rh - corner_span;
        let row_off = (py as usize) * (sw as usize);

        let mut draw_span = |sx0: i32, sx1: i32| {
            for px in sx0..sx1 {
                // Flush to the exact outer window rect [rx..rx+rw, ry..ry+rh], while
                // sculpting a smooth rounded inner aperture of radius `inner_radius`.
                let qx = (px as f32 + 0.5 - cx).abs() - (inner_hw - inner_radius);
                let qy = (py as f32 + 0.5 - cy).abs() - (inner_hh - inner_radius);
                // Positive outside the inset rounded rect (the solid flush frame + corner fillets),
                // negative inside the inset rounded rect (feathered inner halo).
                let d_inner = qx.max(0.0).hypot(qy.max(0.0)) + qx.max(qy).min(0.0) - inner_radius;

                if d_inner < -(band as f32) {
                    continue;
                }

                // Crisp flush rim + rounded inner fillet + smooth exponential inner glow.
                let intensity = if d_inner >= 0.0 {
                    1.0
                } else {
                    (-((-d_inner) / 5.4)).exp()
                };
                let max_alpha = if paused { 0.72 } else { 0.94 };
                let alpha = (intensity * breathe * fade_in * max_alpha).clamp(0.0, 1.0);
                if alpha < 0.008 {
                    continue;
                }

                // Flowing gradient angle around perimeter.
                let angle = (py as f32 - cy).atan2(px as f32 - cx);
                let wave = 0.5 + 0.5 * (angle * 2.0 - t * if paused { 1.1 } else { 2.4 }).sin();
                let wave2 = 0.5 + 0.5 * (angle * 1.0 + t * if paused { 0.8 } else { 1.5 }).cos();

                let (r, g, b) = if paused {
                    // Sleek calm frosted silver / cool ice-slate standby glow.
                    let r1 = lerp(148.0, 226.0, wave);
                    let g1 = lerp(163.0, 232.0, wave);
                    let b1 = lerp(184.0, 240.0, wave);
                    (
                        lerp(r1, 100.0, wave2 * 0.35),
                        lerp(g1, 116.0, wave2 * 0.35),
                        lerp(b1, 139.0, wave2 * 0.35),
                    )
                } else {
                    // Electric cyan (#22D3EE) -> Indigo (#6366F1) -> Violet (#C084FC)
                    let r1 = lerp(34.0, 99.0, wave);
                    let g1 = lerp(211.0, 102.0, wave);
                    let b1 = lerp(238.0, 241.0, wave);
                    (
                        lerp(r1, 192.0, wave2 * 0.55),
                        lerp(g1, 132.0, wave2 * 0.55),
                        lerp(b1, 252.0, wave2 * 0.55),
                    )
                };

                // Subtle specular sheen along outermost 2px rim.
                let near_outer = (px - rx).min(rx + rw - 1 - px).min(py - ry).min(ry + rh - 1 - py);
                let highlight = if near_outer < 2 {
                    if paused { 0.14 } else { 0.24 }
                } else {
                    0.0
                };
                let rf = (r + (255.0 - r) * highlight).clamp(0.0, 255.0);
                let gf = (g + (255.0 - g) * highlight).clamp(0.0, 255.0);
                let bf = (b + (255.0 - b) * highlight).clamp(0.0, 255.0);

                pixels[row_off + px as usize] = pack_premul_argb(rf, gf, bf, alpha);
            }
        };

        if in_v_band {
            draw_span(x0, x1);
        } else {
            draw_span(x0, (rx + band + 4).min(x1));
            draw_span((rx + rw - band - 4).max(x0), x1);
        }
    }
}

fn draw_status_pill(
    pixels: &mut [u32],
    sw: i32,
    sh: i32,
    pill: (i32, i32, i32, i32),
    stop: (i32, i32, i32, i32),
    resume: Option<(i32, i32, i32, i32)>,
    t: f32,
    fade_in: f32,
    paused: bool,
    stop_hovered: bool,
    resume_hovered: bool,
) {
    // Frosted dark rounded pill body.
    draw_rounded_box(pixels, sw, sh, pill, 16.0, (14.0, 18.0, 29.0), 0.88 * fade_in);
    // Subtle pill outline matching active/paused hue.
    let outline = if paused {
        (148.0, 163.0, 184.0)
    } else {
        (56.0, 189.0, 248.0)
    };
    draw_rounded_stroke(pixels, sw, sh, pill, 16.0, outline, 0.55 * fade_in);

    // Pulsing status LED dot.
    let dot_cx = pill.0 + 18;
    let dot_cy = pill.1 + pill.3 / 2;
    let pulse = (0.65 + 0.35 * (t * if paused { 2.0 } else { 4.0 }).sin()) * fade_in;
    let dot_col = if paused {
        (203.0, 213.0, 225.0)
    } else {
        (52.0, 211.0, 153.0)
    };
    draw_circle(pixels, sw, sh, dot_cx, dot_cy, 4.5, dot_col, pulse);

    // Status label text.
    let label = if paused { "PAUSED" } else { "AGENT ACTIVE" };
    draw_text_5x7(
        pixels,
        sw,
        sh,
        pill.0 + 30,
        pill.1 + (pill.3 - 10) / 2,
        label,
        (236.0, 244.0, 255.0),
    );

    // Interactive RESUME button while paused.
    if let Some(rr) = resume {
        let res_col = if resume_hovered {
            (56.0, 189.0, 248.0)
        } else {
            (37.0, 99.0, 235.0)
        };
        draw_rounded_box(pixels, sw, sh, rr, 10.0, res_col, 0.94 * fade_in);
        draw_text_5x7(
            pixels,
            sw,
            sh,
            rr.0 + 17,
            rr.1 + (rr.3 - 10) / 2,
            "RESUME",
            (255.0, 255.0, 255.0),
        );
    }

    // Interactive STOP button.
    let btn_col = if stop_hovered {
        (239.0, 68.0, 68.0)
    } else {
        (185.0, 28.0, 28.0)
    };
    draw_rounded_box(pixels, sw, sh, stop, 10.0, btn_col, 0.94 * fade_in);
    draw_text_5x7(
        pixels,
        sw,
        sh,
        stop.0 + 18,
        stop.1 + (stop.3 - 10) / 2,
        "STOP",
        (255.0, 255.0, 255.0),
    );
}

fn draw_rounded_box(
    pixels: &mut [u32],
    sw: i32,
    sh: i32,
    rect: (i32, i32, i32, i32),
    radius: f32,
    rgb: (f32, f32, f32),
    alpha: f32,
) {
    let (rx, ry, rw, rh) = rect;
    let cx = rx as f32 + rw as f32 * 0.5;
    let cy = ry as f32 + rh as f32 * 0.5;
    let hw = rw as f32 * 0.5;
    let hh = rh as f32 * 0.5;
    let y0 = ry.clamp(0, sh);
    let y1 = (ry + rh).clamp(0, sh);
    let x0 = rx.clamp(0, sw);
    let x1 = (rx + rw).clamp(0, sw);
    for py in y0..y1 {
        let row = (py as usize) * (sw as usize);
        for px in x0..x1 {
            let qx = (px as f32 + 0.5 - cx).abs() - (hw - radius);
            let qy = (py as f32 + 0.5 - cy).abs() - (hh - radius);
            let d = qx.max(0.0).hypot(qy.max(0.0)) + qx.max(qy).min(0.0) - radius;
            let cov = (0.5 - d).clamp(0.0, 1.0);
            if cov > 0.01 {
                pixels[row + px as usize] = pack_premul_argb(rgb.0, rgb.1, rgb.2, alpha * cov);
            }
        }
    }
}

fn draw_rounded_stroke(
    pixels: &mut [u32],
    sw: i32,
    sh: i32,
    rect: (i32, i32, i32, i32),
    radius: f32,
    rgb: (f32, f32, f32),
    alpha: f32,
) {
    let (rx, ry, rw, rh) = rect;
    let cx = rx as f32 + rw as f32 * 0.5;
    let cy = ry as f32 + rh as f32 * 0.5;
    let hw = rw as f32 * 0.5;
    let hh = rh as f32 * 0.5;
    let y0 = ry.clamp(0, sh);
    let y1 = (ry + rh).clamp(0, sh);
    let x0 = rx.clamp(0, sw);
    let x1 = (rx + rw).clamp(0, sw);
    for py in y0..y1 {
        let row = (py as usize) * (sw as usize);
        for px in x0..x1 {
            let qx = (px as f32 + 0.5 - cx).abs() - (hw - radius);
            let qy = (py as f32 + 0.5 - cy).abs() - (hh - radius);
            let d = qx.max(0.0).hypot(qy.max(0.0)) + qx.max(qy).min(0.0) - radius;
            if d <= 0.5 && d >= -1.6 {
                let cov = (1.0 - (d + 0.5).abs()).clamp(0.0, 1.0);
                let dst = pixels[row + px as usize];
                pixels[row + px as usize] = blend_over(dst, pack_premul_argb(rgb.0, rgb.1, rgb.2, alpha * cov));
            }
        }
    }
}

fn draw_circle(
    pixels: &mut [u32],
    sw: i32,
    sh: i32,
    cx: i32,
    cy: i32,
    r: f32,
    rgb: (f32, f32, f32),
    alpha: f32,
) {
    let rad = r.ceil() as i32 + 1;
    for py in (cy - rad).max(0)..(cy + rad + 1).min(sh) {
        let row = (py as usize) * (sw as usize);
        for px in (cx - rad).max(0)..(cx + rad + 1).min(sw) {
            let d = ((px - cx) as f32).hypot((py - cy) as f32) - r;
            let cov = (0.5 - d).clamp(0.0, 1.0);
            if cov > 0.01 {
                let src = pack_premul_argb(rgb.0, rgb.1, rgb.2, alpha * cov);
                pixels[row + px as usize] = blend_over(pixels[row + px as usize], src);
            }
        }
    }
}

fn draw_text_5x7(
    pixels: &mut [u32],
    sw: i32,
    sh: i32,
    x: i32,
    y: i32,
    text: &str,
    rgb: (f32, f32, f32),
) {
    let col = pack_premul_argb(rgb.0, rgb.1, rgb.2, 0.96);
    let mut cx = x;
    for ch in text.chars() {
        let glyph = glyph_5x7(ch);
        for (gy, row_bits) in glyph.iter().enumerate() {
            for gx in 0..5 {
                if (row_bits & (1 << (4 - gx))) != 0 {
                    let px = cx + gx as i32;
                    let py = y + gy as i32 + 1;
                    if px >= 0 && px < sw && py >= 0 && py < sh {
                        pixels[(py as usize) * (sw as usize) + px as usize] = col;
                    }
                }
            }
        }
        cx += 7;
    }
}

fn glyph_5x7(c: char) -> [u8; 7] {
    match c.to_ascii_uppercase() {
        'A' => [0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11],
        'C' => [0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E],
        'D' => [0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E],
        'E' => [0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F],
        'G' => [0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F],
        'I' => [0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E],
        'M' => [0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11],
        'N' => [0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11],
        'O' => [0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E],
        'P' => [0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10],
        'R' => [0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11],
        'S' => [0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E],
        'T' => [0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04],
        'U' => [0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E],
        'V' => [0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04],
        _ => [0; 7],
    }
}

#[inline]
fn lerp(a: f32, b: f32, t: f32) -> f32 {
    a + (b - a) * t
}

#[inline]
fn pack_premul_argb(r: f32, g: f32, b: f32, alpha: f32) -> u32 {
    let a = (alpha * 255.0).clamp(0.0, 255.0) as u32;
    let rp = (r * alpha).clamp(0.0, 255.0) as u32;
    let gp = (g * alpha).clamp(0.0, 255.0) as u32;
    let bp = (b * alpha).clamp(0.0, 255.0) as u32;
    (a << 24) | (rp << 16) | (gp << 8) | bp
}

#[inline]
fn blend_over(dst: u32, src: u32) -> u32 {
    let sa = (src >> 24) & 0xFF;
    let inv = 255 - sa;
    let da = (dst >> 24) & 0xFF;
    let dr = (dst >> 16) & 0xFF;
    let dg = (dst >> 8) & 0xFF;
    let db = dst & 0xFF;
    let sr = (src >> 16) & 0xFF;
    let sg = (src >> 8) & 0xFF;
    let sb = src & 0xFF;

    let oa = (sa + (da * inv) / 255).min(255);
    let or = (sr + (dr * inv) / 255).min(255);
    let og = (sg + (dg * inv) / 255).min(255);
    let ob = (sb + (db * inv) / 255).min(255);
    (oa << 24) | (or << 16) | (og << 8) | ob
}

fn point_in_rect(x: i32, y: i32, r: (i32, i32, i32, i32)) -> bool {
    x >= r.0 && x < r.0 + r.2 && y >= r.1 && y < r.1 + r.3
}

impl Dispatch<wl_registry::WlRegistry, ()> for AppState {
    fn event(
        state: &mut Self,
        registry: &wl_registry::WlRegistry,
        event: wl_registry::Event,
        _: &(),
        _: &Connection,
        qh: &QueueHandle<Self>,
    ) {
        if let wl_registry::Event::Global {
            name,
            interface,
            version,
        } = event
        {
            match interface.as_str() {
                "wl_compositor" => {
                    state.compositor = Some(registry.bind(name, version.min(4), qh, ()));
                }
                "wl_shm" => {
                    state.shm = Some(registry.bind(name, 1, qh, ()));
                }
                "zwlr_layer_shell_v1" => {
                    state.layer_shell = Some(registry.bind(name, version.min(4), qh, ()));
                }
                "wl_seat" => {
                    let seat: wl_seat::WlSeat = registry.bind(name, version.min(5), qh, ());
                    state.seat = Some(seat);
                }
                "wl_output" => {
                    let idx = state.outputs.len();
                    let wl: wl_output::WlOutput = registry.bind(name, version.min(4), qh, idx);
                    state.outputs.push(OutputEntry {
                        wl,
                        name: String::new(),
                    });
                }
                _ => {}
            }
        }
    }
}

impl Dispatch<wl_output::WlOutput, usize> for AppState {
    fn event(
        state: &mut Self,
        _: &wl_output::WlOutput,
        event: wl_output::Event,
        idx: &usize,
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        if let wl_output::Event::Name { name } = event {
            if let Some(entry) = state.outputs.get_mut(*idx) {
                entry.name = name;
            }
        }
    }
}

impl Dispatch<wl_seat::WlSeat, ()> for AppState {
    fn event(
        state: &mut Self,
        seat: &wl_seat::WlSeat,
        event: wl_seat::Event,
        _: &(),
        _: &Connection,
        qh: &QueueHandle<Self>,
    ) {
        if let wl_seat::Event::Capabilities {
            capabilities: WEnum::Value(caps),
        } = event
        {
            if caps.contains(wl_seat::Capability::Pointer) && state.pointer.is_none() {
                state.pointer = Some(seat.get_pointer(qh, ()));
            }
        }
    }
}

impl Dispatch<wl_pointer::WlPointer, ()> for AppState {
    fn event(
        state: &mut Self,
        _: &wl_pointer::WlPointer,
        event: wl_pointer::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        match event {
            wl_pointer::Event::Enter {
                surface_x,
                surface_y,
                ..
            } => {
                state.pointer_inside = true;
                state.pointer_x = surface_x;
                state.pointer_y = surface_y;
            }
            wl_pointer::Event::Leave { .. } => {
                state.pointer_inside = false;
            }
            wl_pointer::Event::Motion {
                surface_x,
                surface_y,
                ..
            } => {
                state.pointer_x = surface_x;
                state.pointer_y = surface_y;
            }
            wl_pointer::Event::Button {
                button,
                state: WEnum::Value(wl_pointer::ButtonState::Pressed),
                ..
            } => {
                // BTN_LEFT = 0x110 (272)
                if button == 0x110 {
                    let px = state.pointer_x as i32;
                    let py = state.pointer_y as i32;
                    if point_in_rect(px, py, state.stop_rect) {
                        state.events.emit_overlay_stop_clicked();
                    } else if state
                        .resume_rect
                        .map(|rr| point_in_rect(px, py, rr))
                        .unwrap_or(false)
                    {
                        state.events.emit_overlay_resume_clicked();
                    }
                }
            }
            _ => {}
        }
    }
}

impl Dispatch<zwlr_layer_surface_v1::ZwlrLayerSurfaceV1, ()> for AppState {
    fn event(
        state: &mut Self,
        surface: &zwlr_layer_surface_v1::ZwlrLayerSurfaceV1,
        event: zwlr_layer_surface_v1::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        match event {
            zwlr_layer_surface_v1::Event::Configure {
                serial,
                width,
                height,
            } => {
                surface.ack_configure(serial);
                state.surface_w = width as i32;
                state.surface_h = height as i32;
                state.configured = true;
            }
            zwlr_layer_surface_v1::Event::Closed => {
                state.closed = true;
            }
            _ => {}
        }
    }
}

impl Dispatch<wl_buffer::WlBuffer, usize> for AppState {
    fn event(
        state: &mut Self,
        _: &wl_buffer::WlBuffer,
        event: wl_buffer::Event,
        slot: &usize,
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        if let wl_buffer::Event::Release = event {
            if *slot < state.buf_busy.len() {
                state.buf_busy[*slot] = false;
            }
        }
    }
}

wayland_client::delegate_noop!(AppState: ignore wl_compositor::WlCompositor);
wayland_client::delegate_noop!(AppState: ignore wl_surface::WlSurface);
wayland_client::delegate_noop!(AppState: ignore wl_region::WlRegion);
wayland_client::delegate_noop!(AppState: ignore wl_shm::WlShm);
wayland_client::delegate_noop!(AppState: ignore wl_shm_pool::WlShmPool);
wayland_client::delegate_noop!(AppState: ignore zwlr_layer_shell_v1::ZwlrLayerShellV1);
