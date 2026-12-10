# agy-computer-use IPC Protocol

Transport: `agy-cu-server` (Go) spawns `agy-cu-native` (Rust) as a child process and communicates over `stdin`/`stdout`. All diagnostic logs from `agy-cu-native` go strictly to `stderr`.

## Framing

### Requests (Go -> Rust `stdin`)
One compact JSON line terminated by `\n`:
```json
{"id":1,"method":"capture_frame","params":{}}
```

### Responses (Rust -> Go `stdout`)
One compact JSON line terminated by `\n`:
```json
{"type":"response","id":1,"ok":true,"result":{"width":1920,"height":1080,"stride":7680,"format":"rgba8","timestamp_ms":1733530000},"binary_len":8294400}
```
If `binary_len > 0`, exactly `binary_len` raw payload bytes immediately follow the `\n` with no extra delimiter. Rust serializes writes under a single mutex so events never interleave inside a binary payload.

Error response:
```json
{"type":"response","id":1,"ok":false,"error":"reason"}
```

### Async Events (Rust -> Go `stdout`)
One compact JSON line terminated by `\n`:
```json
{"type":"event","event":"abort","reason":"hotkey"}
{"type":"event","event":"user_mouse_move","dx":36,"dy":-12}
{"type":"event","event":"overlay_stop_clicked"}
```

## Methods

- `ping` -> `{platform, session_type, capabilities}`
- `list_monitors` -> `{monitors: [MonitorInfo]}`
- `list_windows` -> `{windows: [WindowInfo]}`
- `get_focused_window` -> `{window: WindowInfo | null}`
- `start_capture` -> `{monitor_id?, restore_token?}` -> `{stream_width, stream_height, monitor_id, restore_token, hotkey_armed, mouse_watch_armed}`
- `stop_capture` -> `{}`
- `capture_frame` -> `{width, height, stride, format, timestamp_ms}` + raw `rgba8` binary payload
- `inject_mouse_move` -> `{x, y, stream_x, stream_y}`
- `inject_mouse_button` -> `{button, pressed}`
- `inject_mouse_scroll` -> `{dx, dy}`
- `inject_key` -> `{key, pressed}`
- `inject_text` -> `{text}`
- `focus_window` -> `{id}`
- `overlay_update` -> `{visible, state, x, y, width, height, monitor_name, label}`
