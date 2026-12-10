# agy-computer-use

Fast, high-accuracy multiplatform computer use plugin and MCP server for **Google Antigravity**.

Built with a two-process architecture: a zero-CGO **Go** MCP brain (`agy-cu-server`) paired with a low-level **Rust** native daemon (`agy-cu-native`) for hardware-speed screen capture, input injection, window management, and a smooth 60fps glowing control border.

## Highlights

- **Explicit session lifecycle (`start_session` / `end_session`):** Control starts and ends cleanly on demand; all capture streams, hooks, and overlays tear down immediately when finished.
- **High click accuracy (<1% miss rate):**
  - Canonical `0..1000` normalized coordinate space inside the active monitor or target window, cleanly separating logical pointer coordinates from physical HiDPI/fractional-scaled capture buffers.
  - `zoom_region` crops and magnifies tiny UI controls at native capture resolution with a 4×4 precision grid.
  - Optional post-click landing reticle confirms exact hit locations.
- **Selectable window targeting (`list_windows` / `select_window`):** Agents can lock onto a single window instead of the whole screen, giving 2–4× higher effective visual resolution per UI element.
- **Smooth 60fps control border overlay:** Flush-edged glowing animated aurora border with rounded inner halo that smoothly glides between monitors and windows, plus a click-through floating pill with clickable `STOP` (and `RESUME` when paused) buttons.
- **Instant user takeover:**
  - Move your physical mouse -> session auto-pauses immediately (cool-silver standby border + clickable `RESUME` / `STOP`).
  - Press `Ctrl+Alt+Esc` or double-`Esc`, or click `STOP` -> session aborts immediately.
- **Antigravity self-exclusion (enabled by default):** Antigravity's own windows are omitted from `list_windows`, hatched-masked out of screenshots (Z-order aware), and hard-blocked from pointer and keyboard injection.
- **Batch execution (`batch_actions`):** Execute up to 30 actions in a single turn with immediate mid-batch abort/pause checks.

## Architecture

```text
Antigravity <--(MCP stdio)--> [Go: agy-cu-server] <--(JSON + raw binary RGBA)--> [Rust: agy-cu-native]
```

- **`server/` (`agy-cu-server`, pure Go stdlib):** MCP JSON-RPC stdio server, session state machine, cursor tracking, coordinate mapper, Z-order Antigravity exclusion guard, frame cropping/masking/JPEG encoding, and persistent portal `restore_token` storage (`~/.local/state/agy-computer-use/restore_token`).
- **`native/` (`agy-cu-native`, Rust):** Cross-platform `Platform` trait handling OS capture, input injection, window discovery/focus, global abort hooks, and 60fps click-through border rendering.
- **`plugin/`:** Antigravity plugin manifest (`plugin.json`), MCP config (`mcp_config.json`), and agent workflow skill (`skills/computer-use/SKILL.md`).
- **`protocol/SPEC.md`:** IPC protocol specification between Go and Rust.

## Platform Support

| Platform | Status | Implementation |
| :--- | :--- | :--- |
| **Linux (KDE Plasma 6 Wayland)** | Implemented & live-tested | `xdg-desktop-portal` (`ScreenCast` + `RemoteDesktop`), `libpipewire-0.3`, KWin D-Bus scripting, `evdev` hardware watch, `zwlr_layer_shell_v1` 60fps overlay |
| **macOS** | Scaffolded (`Platform` trait) | Target: `ScreenCaptureKit`, `CGEvent`, `NSWindow` + `CALayer` |
| **Windows** | Scaffolded (`Platform` trait) | Target: `DXGI` / `WGC`, `SendInput`, `WH_MOUSE_LL`, Direct2D layered overlay |

## Prerequisites (Linux)

- Go 1.24+
- Rust (`cargo` / `rustc`)
- `pkg-config`, C compiler (`gcc` or `clang`), and PipeWire development headers (`libpipewire-0.3`)
- KDE Plasma Wayland (`kscreen-doctor`, `xdg-desktop-portal-kde`)
- *(Optional, for physical-mouse auto-pause and hardware `evdev` hotkeys)* Add your user to the `input` group and re-login:
  ```bash
  sudo usermod -aG input "$USER"
  ```

## Build & Install

### Quick install script (recommended)

Builds from a local checkout (or downloads prebuilt GitHub Release binaries with SHA-256 verification when `--repo` is passed) and installs a self-contained plugin with `AGY_ALLOW_SELF_CONTROL=0`:

```bash
# From a local clone
./install.sh

# Or from a prebuilt GitHub Release
curl -fsSL https://raw.githubusercontent.com/copecone/agy-computer-use/main/install.sh | sh

# Uninstall
./install.sh --uninstall
```

### Manual Make targets

```bash
# Build both Go server and Rust native daemon
make all

# Run unit tests (Go + Rust)
make test

# Install self-contained plugin into ~/.gemini/config/plugins/agy-computer-use
make install-plugin

# Validate plugin manifest with Antigravity CLI (optional)
agy plugin validate ~/.gemini/config/plugins/agy-computer-use
```

If `go` or `cargo` is in a custom location, override via env:
```bash
GO=/path/to/go CARGO=/path/to/cargo make install-plugin
```

After installing, enable **Antigravity Computer Use** in Antigravity's Customizations/Plugins panel (or `agy plugin enable agy-computer-use`). On your first session, approve the KDE Remote Control / Screen Sharing dialog once — the `restore_token` is saved locally (`0600`) so subsequent sessions start without repeated prompts.

## MCP Tools

| Tool | Purpose |
| :--- | :--- |
| `list_monitors` | List displays with logical bounds and scale factors |
| `list_windows` | List visible targetable windows (Antigravity excluded by default) |
| `start_session` | Start session on a monitor or window, show border, return screenshot |
| `select_window` / `select_monitor` | Switch active target mid-session; border glides to new bounds |
| `screenshot` | Capture active target with Z-order privacy masking |
| `zoom_region` | Magnify a `0..1000` sub-region at native resolution with 4×4 grid |
| `click` / `move_mouse` / `drag` / `scroll` | Pointer actions in `0..1000` normalized target coordinates |
| `type_text` / `press_key` | Keyboard input (blocked if a protected window holds focus) |
| `batch_actions` | Run up to 30 sequential actions in one turn (interruptible mid-batch) |
| `resume_session` / `end_session` | Resume a paused session or tear down control cleanly |

## Security & Configuration

- **Antigravity self-exclusion is ON by default** (`"AGY_ALLOW_SELF_CONTROL": "0"` in `plugin/mcp_config.json`).
- You can protect additional applications by setting a comma-separated `AGY_PROTECTED_APPS` environment variable (matched against app ID / executable, never window titles).
- **Warning:** Setting `AGY_ALLOW_SELF_CONTROL=1` in your local `mcp_config.json` disables Antigravity self-exclusion, allowing active sessions to see and interact with Antigravity's own UI. Keep it set to `"0"` whenever browsing untrusted websites or applications to guard against prompt injection.

## License

Licensed under the [GNU Lesser General Public License v3.0 or later (LGPL-3.0-or-later)](LICENSE).
