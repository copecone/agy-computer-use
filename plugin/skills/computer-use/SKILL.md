---
name: computer-use
description: Control desktop monitors or specific application windows through agy-computer-use sessions with high click accuracy, smooth visual control border, Antigravity self-exclusion, and instant user abort/pause.
---

# Computer Use Session Workflow

Use the `agy-computer-use` MCP tools whenever a task requires visually inspecting or interacting with native desktop applications.

## 1. Pick the tightest target
- Call `list_windows` first. If the task belongs to a single application, start the session directly on that window (`start_session(target_type="window", target_id=...)`) or switch mid-session with `select_window`.
- Window targeting gives 2–4× higher effective resolution per UI element and wraps the glowing control border tightly around that window.
- Antigravity windows are automatically hidden from `list_windows`, masked out of screenshots, and blocked from clicks and keyboard input. Never attempt to target Antigravity.

## 2. Hit <1% click miss rate
- Every coordinate is in canonical `0..1000` normalized space within the active target (`(0, 0)` = top-left, `(1000, 1000)` = bottom-right).
- Before clicking small targets (icons, checkboxes, dense toolbars, tiny links), call `zoom_region(x, y, width, height)` to inspect the area at full native resolution with a 4×4 precision grid, then compute the exact `0..1000` center coordinate.
- Verify important clicks using the returned post-click screenshot reticle before typing or clicking again.
- For predictable multi-step sequences (e.g., open tab -> type URL -> wait -> scroll), prefer `batch_actions` to cut latency in a single turn; it still halts immediately mid-batch on pause/abort.

## 3. Respect user takeover immediately
- **Paused (`status: "paused"`):** The user moved their physical mouse. Stop sending actions immediately, tell the user you paused because they took control, and only call `resume_session` after the user confirms.
- **Aborted (`status: "aborted"`):** The user pressed the kill-switch hotkey (`Ctrl+Alt+Esc` or double-`Esc`) or clicked the overlay `STOP` button. Do not restart the session automatically; report current state and wait for user instructions.

## 4. Always end cleanly
- Call `end_session` as soon as the desktop task finishes (or if you no longer need screen control) so the glowing border disappears and hooks release immediately.
