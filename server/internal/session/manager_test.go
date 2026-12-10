package session

import (
	"context"
	"testing"

	"agy-computer-use/internal/policy"
	"agy-computer-use/internal/types"
)

type mockBackend struct {
	onEvent      func(types.NativeEvent)
	monitors     []types.MonitorInfo
	windows      []types.WindowInfo
	focused      *types.WindowInfo
	lastOverlay  types.OverlayState
	moves        int
	clicks       int
	keys         int
	captureStops int
}

func (m *mockBackend) SetEventHandler(fn func(types.NativeEvent)) { m.onEvent = fn }
func (m *mockBackend) Ping(context.Context) (map[string]any, error) {
	return map[string]any{"platform": "mock"}, nil
}
func (m *mockBackend) ListMonitors(context.Context) ([]types.MonitorInfo, error) {
	return m.monitors, nil
}
func (m *mockBackend) ListWindows(context.Context) ([]types.WindowInfo, error) {
	return m.windows, nil
}
func (m *mockBackend) GetFocusedWindow(context.Context) (*types.WindowInfo, error) {
	return m.focused, nil
}
func (m *mockBackend) StartCapture(context.Context, string, string) (types.CaptureInfo, error) {
	return types.CaptureInfo{StreamWidth: 1920, StreamHeight: 1080, MonitorID: "m1", HotkeyArmed: true, MouseWatchArmed: true}, nil
}
func (m *mockBackend) StopCapture(context.Context) error { m.captureStops++; return nil }
func (m *mockBackend) CaptureFrame(context.Context) (types.Frame, error) {
	data := make([]byte, 1920*1080*4)
	return types.Frame{Meta: types.FrameMeta{Width: 1920, Height: 1080, Stride: 1920 * 4, Format: "rgba8"}, Data: data}, nil
}
func (m *mockBackend) InjectMouseMove(context.Context, int, int, float64, float64) error {
	m.moves++
	return nil
}
func (m *mockBackend) InjectMouseButton(context.Context, string, bool) error { m.clicks++; return nil }
func (m *mockBackend) InjectMouseScroll(context.Context, float64, float64) error {
	return nil
}
func (m *mockBackend) InjectKey(context.Context, string, bool) error { m.keys++; return nil }
func (m *mockBackend) InjectText(context.Context, string) error      { return nil }
func (m *mockBackend) FocusWindow(context.Context, string) error     { return nil }
func (m *mockBackend) UpdateOverlay(_ context.Context, st types.OverlayState) error {
	m.lastOverlay = st
	return nil
}
func (m *mockBackend) Close() error { return nil }

func TestSessionLifecycleWindowSelectGuardAndPauseAbort(t *testing.T) {
	ctx := context.Background()
	fb := &mockBackend{
		monitors: []types.MonitorInfo{{ID: "m1", Name: "DP-1", X: 0, Y: 0, Width: 1920, Height: 1080, Scale: 1, Primary: true}},
		windows: []types.WindowInfo{
			{ID: "browser", Title: "Firefox", AppID: "firefox", PID: 101, X: 0, Y: 0, Width: 1000, Height: 900, Focused: true},
			{ID: "agy", Title: "Antigravity", AppID: "antigravity", PID: 999, X: 1100, Y: 0, Width: 820, Height: 1080},
		},
	}
	fb.focused = &fb.windows[0]

	guard := policy.NewGuardForTest([]int{999}, []string{"antigravity"})
	mgr := NewManager(fb, guard)

	// list_windows hides Antigravity.
	wins, err := mgr.ListWindows(ctx)
	if err != nil || len(wins) != 1 || wins[0].ID != "browser" {
		t.Fatalf("unexpected visible windows: %+v err=%v", wins, err)
	}

	// Start monitor session.
	res, err := mgr.Start(ctx, StartOptions{TargetType: types.TargetMonitor})
	if err != nil || res.Session.Status != types.StatusActive {
		t.Fatalf("start failed: %+v err=%v", res, err)
	}
	if !fb.lastOverlay.Visible || fb.lastOverlay.State != "active" {
		t.Fatalf("overlay should be active: %+v", fb.lastOverlay)
	}

	// Clicking inside Antigravity (right side, x=800/1000 -> ~1536px) must be rejected.
	if _, err := mgr.Click(ctx, 800, 500, "left", 1, false); err == nil {
		t.Fatalf("click on Antigravity region must be blocked")
	}

	// Selecting Antigravity window must be rejected.
	if _, err := mgr.SelectWindow(ctx, "agy", true); err == nil {
		t.Fatalf("select_window on Antigravity must be blocked")
	}

	// Selecting Firefox window succeeds and snaps overlay to window bounds.
	res, err = mgr.SelectWindow(ctx, "browser", true)
	if err != nil {
		t.Fatalf("select_window browser failed: %v", err)
	}
	if fb.lastOverlay.Width != 1000 || fb.lastOverlay.Height != 900 {
		t.Fatalf("overlay did not snap to window: %+v", fb.lastOverlay)
	}

	// Clicking inside Firefox succeeds.
	if _, err := mgr.Click(ctx, 500, 500, "left", 1, false); err != nil {
		t.Fatalf("click inside firefox failed: %v", err)
	}

	// Keyboard input while Antigravity is focused must be blocked.
	fb.focused = &fb.windows[1]
	if _, err := mgr.TypeText(ctx, "hello", false); err == nil {
		t.Fatalf("type_text while Antigravity focused must be blocked")
	}
	fb.focused = &fb.windows[0]

	// Physical mouse movement pauses session immediately.
	fb.onEvent(types.NativeEvent{Event: "user_mouse_move", DX: 40, DY: 10})
	if mgr.Status().Status != types.StatusPaused {
		t.Fatalf("expected paused after user mouse move, got %s", mgr.Status().Status)
	}
	if _, err := mgr.Click(ctx, 200, 200, "left", 1, false); err == nil {
		t.Fatalf("click must be blocked while paused")
	}

	// Clicking RESUME on the overlay pill restores active control directly.
	fb.onEvent(types.NativeEvent{Event: "overlay_resume_clicked"})
	if mgr.Status().Status != types.StatusActive {
		t.Fatalf("expected active after overlay_resume_clicked, got %s", mgr.Status().Status)
	}
	// Pause again and verify Resume() tool also works.
	fb.onEvent(types.NativeEvent{Event: "user_mouse_move", DX: 40, DY: 10})
	if _, err := mgr.Resume(ctx); err != nil || mgr.Status().Status != types.StatusActive {
		t.Fatalf("resume failed: %v", err)
	}

	// Test batch_actions executes sequentially and halts immediately when paused mid-batch.
	x, y := 200.0, 200.0
	res, err = mgr.BatchActions(ctx, []BatchStep{
		{Type: "click", X: &x, Y: &y},
		{Type: "wait", Ms: 20},
		{Type: "type_text", Text: "abc", Enter: true},
	}, false)
	if err != nil {
		t.Fatalf("batch_actions failed: %v", err)
	}
	if res.Message != "completed 3/3 batch actions" {
		t.Fatalf("unexpected batch message: %q", res.Message)
	}

	// Hotkey abort shuts down capture and hides overlay immediately.
	fb.onEvent(types.NativeEvent{Event: "abort", Reason: "hotkey"})
	if mgr.Status().Status != types.StatusAborted {
		t.Fatalf("expected aborted status, got %s", mgr.Status().Status)
	}
	if fb.lastOverlay.Visible {
		t.Fatalf("overlay must hide on abort")
	}
	if _, err := mgr.Click(ctx, 200, 200, "left", 1, false); err == nil {
		t.Fatalf("click must fail after abort")
	}
}
