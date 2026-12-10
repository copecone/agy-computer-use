package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agy-computer-use/internal/coords"
	"agy-computer-use/internal/native"
	"agy-computer-use/internal/policy"
	"agy-computer-use/internal/types"
	"agy-computer-use/internal/vision"
)

type StartOptions struct {
	TargetType types.TargetType
	TargetID   string
	MaxWidth   int
}

type SessionSnapshot struct {
	Status          types.SessionStatus `json:"status"`
	TargetType      types.TargetType    `json:"target_type,omitempty"`
	TargetID        string              `json:"target_id,omitempty"`
	TargetLabel     string              `json:"target_label,omitempty"`
	TargetBounds    types.Rect          `json:"target_bounds"`
	Monitor         types.MonitorInfo   `json:"monitor"`
	Cursor          types.CursorState   `json:"cursor"`
	HotkeyArmed     bool                `json:"hotkey_armed"`
	MouseWatchArmed bool                `json:"mouse_watch_armed"`
	PauseReason     string              `json:"pause_reason,omitempty"`
	AbortReason     string              `json:"abort_reason,omitempty"`
	CoordSpace      string              `json:"coord_space"`
}

type ActionResult struct {
	Session SessionSnapshot      `json:"session"`
	Image   *vision.EncodedImage `json:"-"`
	Message string               `json:"message,omitempty"`
}

type Manager struct {
	backend native.Backend
	guard   *policy.Guard

	mu              sync.Mutex
	status          types.SessionStatus
	targetType      types.TargetType
	targetID        string
	targetLabel     string
	targetBounds    types.Rect
	monitor         types.MonitorInfo
	portalWidth     int
	portalHeight    int
	streamWidth     int
	streamHeight    int
	maxWidth        int
	restoreToken    string
	tokenPath       string
	hotkeyArmed     bool
	mouseWatchArmed bool
	cursor          types.CursorState
	pauseReason     string
	abortReason     string
}

func NewManager(backend native.Backend, guard *policy.Guard) *Manager {
	tp := defaultTokenPath()
	m := &Manager{
		backend:      backend,
		guard:        guard,
		status:       types.StatusIdle,
		maxWidth:     vision.DefaultMaxWidth,
		tokenPath:    tp,
		restoreToken: loadRestoreToken(tp),
	}
	backend.SetEventHandler(m.handleNativeEvent)
	return m
}

func (m *Manager) handleNativeEvent(ev types.NativeEvent) {
	m.mu.Lock()
	switch ev.Event {
	case "abort", "overlay_stop_clicked":
		if m.status == types.StatusIdle {
			m.mu.Unlock()
			return
		}
		reason := ev.Reason
		if reason == "" {
			reason = ev.Event
		}
		m.status = types.StatusAborted
		m.abortReason = reason
		m.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.backend.UpdateOverlay(ctx, types.OverlayState{Visible: false, State: "stopping"})
		_ = m.backend.StopCapture(ctx)
		return

	case "user_mouse_move":
		if m.status != types.StatusActive {
			m.mu.Unlock()
			return
		}
		m.status = types.StatusPaused
		m.pauseReason = fmt.Sprintf("user moved physical mouse (dx=%d, dy=%d)", ev.DX, ev.DY)
		overlay := m.overlayStateLocked("paused", "PAUSED · Click RESUME or STOP")
		m.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.backend.UpdateOverlay(ctx, overlay)
		return

	case "overlay_resume_clicked":
		if m.status != types.StatusPaused {
			m.mu.Unlock()
			return
		}
		m.status = types.StatusActive
		m.pauseReason = ""
		overlay := m.overlayStateLocked("active", fmt.Sprintf("Agent Controlling · %s", m.targetLabel))
		m.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.backend.UpdateOverlay(ctx, overlay)
		return
	}
	m.mu.Unlock()
}

func (m *Manager) ListMonitors(ctx context.Context) ([]types.MonitorInfo, error) {
	return m.backend.ListMonitors(ctx)
}

func (m *Manager) ListWindows(ctx context.Context) ([]types.WindowInfo, error) {
	all, err := m.backend.ListWindows(ctx)
	if err != nil {
		return nil, err
	}
	allowed, _ := m.guard.FilterWindows(all)
	return allowed, nil
}

func (m *Manager) Start(ctx context.Context, opts StartOptions) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.status == types.StatusActive || m.status == types.StatusPaused {
		return ActionResult{}, fmt.Errorf("session already %s; call end_session first or select_window to switch target", m.status)
	}

	monitors, err := m.backend.ListMonitors(ctx)
	if err != nil || len(monitors) == 0 {
		return ActionResult{}, fmt.Errorf("list monitors: %w", err)
	}
	allWindows, _ := m.backend.ListWindows(ctx)

	targetType := opts.TargetType
	if targetType == "" {
		targetType = types.TargetMonitor
	}

	var chosenMonitor types.MonitorInfo
	var targetBounds types.Rect
	var targetID, targetLabel string

	switch targetType {
	case types.TargetWindow:
		win, err := m.findAllowedWindow(allWindows, opts.TargetID)
		if err != nil {
			return ActionResult{}, err
		}
		chosenMonitor = pickMonitorForRect(monitors, win.Bounds(), win.MonitorID)
		targetBounds = win.Bounds()
		targetID = win.ID
		targetLabel = formatWindowLabel(win)
		_ = m.backend.FocusWindow(ctx, win.ID)
		time.Sleep(60 * time.Millisecond)
		if fresh, err := m.backend.ListWindows(ctx); err == nil {
			allWindows = fresh
		}

	case types.TargetMonitor:
		chosenMonitor = pickMonitorByID(monitors, opts.TargetID)
		targetBounds = chosenMonitor.Bounds()
		targetID = chosenMonitor.ID
		targetLabel = fmt.Sprintf("Monitor %s (%dx%d)", chosenMonitor.Name, chosenMonitor.Width, chosenMonitor.Height)

	default:
		return ActionResult{}, fmt.Errorf("unknown target_type %q (expected monitor or window)", targetType)
	}

	capInfo, err := m.backend.StartCapture(ctx, chosenMonitor.ID, m.restoreToken)
	if err != nil {
		return ActionResult{}, fmt.Errorf("start capture: %w", err)
	}

	if opts.MaxWidth > 0 {
		m.maxWidth = opts.MaxWidth
	} else {
		m.maxWidth = vision.DefaultMaxWidth
	}
	m.status = types.StatusActive
	m.targetType = targetType
	m.targetID = targetID
	m.targetLabel = targetLabel
	m.targetBounds = targetBounds
	m.monitor = chosenMonitor
	m.portalWidth = capInfo.StreamWidth
	m.portalHeight = capInfo.StreamHeight
	m.streamWidth = capInfo.StreamWidth
	m.streamHeight = capInfo.StreamHeight
	if capInfo.RestoreToken != "" {
		m.restoreToken = capInfo.RestoreToken
		saveRestoreToken(m.tokenPath, m.restoreToken)
	}
	m.hotkeyArmed = capInfo.HotkeyArmed
	m.mouseWatchArmed = capInfo.MouseWatchArmed
	m.cursor = types.CursorState{}
	m.pauseReason = ""
	m.abortReason = ""

	_ = m.backend.UpdateOverlay(ctx, m.overlayStateLocked("active", fmt.Sprintf("Agent Controlling · %s", m.targetLabel)))

	img, err := m.captureEncodedLocked(ctx, allWindows, false)
	if err != nil {
		return ActionResult{Session: m.snapshotLocked(), Message: fmt.Sprintf("session started (initial frame pending: %v)", err)}, nil
	}
	return ActionResult{
		Session: m.snapshotLocked(),
		Image:   &img,
		Message: "computer use session started",
	}, nil
}

func (m *Manager) SelectWindow(ctx context.Context, windowID string, focus bool) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	allWindows, err := m.backend.ListWindows(ctx)
	if err != nil {
		return ActionResult{}, fmt.Errorf("list windows: %w", err)
	}
	win, err := m.findAllowedWindow(allWindows, windowID)
	if err != nil {
		return ActionResult{}, err
	}
	if focus {
		_ = m.backend.FocusWindow(ctx, win.ID)
		time.Sleep(60 * time.Millisecond)
		if fresh, err := m.backend.ListWindows(ctx); err == nil {
			allWindows = fresh
		}
	}

	m.targetType = types.TargetWindow
	m.targetID = win.ID
	m.targetLabel = formatWindowLabel(win)
	m.targetBounds = win.Bounds()
	m.cursor.Known = false

	_ = m.backend.UpdateOverlay(ctx, m.overlayStateLocked("active", fmt.Sprintf("Agent Controlling · %s", m.targetLabel)))

	img, err := m.captureEncodedLocked(ctx, allWindows, false)
	if err != nil {
		return ActionResult{}, err
	}
	return ActionResult{
		Session: m.snapshotLocked(),
		Image:   &img,
		Message: fmt.Sprintf("switched target to window %s", m.targetLabel),
	}, nil
}

func (m *Manager) SelectMonitor(ctx context.Context, monitorID string) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	monitors, err := m.backend.ListMonitors(ctx)
	if err != nil || len(monitors) == 0 {
		return ActionResult{}, fmt.Errorf("list monitors: %w", err)
	}
	chosen := pickMonitorByID(monitors, monitorID)
	if chosen.ID != m.monitor.ID {
		_ = m.backend.StopCapture(ctx)
		capInfo, err := m.backend.StartCapture(ctx, chosen.ID, m.restoreToken)
		if err != nil {
			m.status = types.StatusIdle
			return ActionResult{}, fmt.Errorf("switch monitor capture: %w", err)
		}
		m.monitor = chosen
		m.portalWidth = capInfo.StreamWidth
		m.portalHeight = capInfo.StreamHeight
		m.streamWidth = capInfo.StreamWidth
		m.streamHeight = capInfo.StreamHeight
		if capInfo.RestoreToken != "" {
			m.restoreToken = capInfo.RestoreToken
			saveRestoreToken(m.tokenPath, m.restoreToken)
		}
	}

	m.targetType = types.TargetMonitor
	m.targetID = chosen.ID
	m.targetBounds = chosen.Bounds()
	m.targetLabel = fmt.Sprintf("Monitor %s (%dx%d)", chosen.Name, chosen.Width, chosen.Height)
	m.cursor.Known = false

	_ = m.backend.UpdateOverlay(ctx, m.overlayStateLocked("active", fmt.Sprintf("Agent Controlling · %s", m.targetLabel)))

	allWindows, _ := m.backend.ListWindows(ctx)
	img, err := m.captureEncodedLocked(ctx, allWindows, false)
	if err != nil {
		return ActionResult{}, err
	}
	return ActionResult{
		Session: m.snapshotLocked(),
		Image:   &img,
		Message: fmt.Sprintf("switched target to %s", m.targetLabel),
	}, nil
}

func (m *Manager) Screenshot(ctx context.Context, includeCursor bool) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.status != types.StatusActive && m.status != types.StatusPaused {
		return ActionResult{}, m.inactiveErrorLocked()
	}
	allWindows := m.refreshTargetAndWindowsLocked(ctx)
	img, err := m.captureEncodedLocked(ctx, allWindows, includeCursor)
	if err != nil {
		return ActionResult{}, err
	}
	return ActionResult{Session: m.snapshotLocked(), Image: &img}, nil
}

func (m *Manager) ZoomRegion(ctx context.Context, nx, ny, nw, nh float64) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.status != types.StatusActive && m.status != types.StatusPaused {
		return ActionResult{}, m.inactiveErrorLocked()
	}
	allWindows := m.refreshTargetAndWindowsLocked(ctx)
	frame, err := m.backend.CaptureFrame(ctx)
	if err != nil {
		return ActionResult{}, fmt.Errorf("capture frame: %w", err)
	}
	img, err := vision.RenderZoom(frame, m.mapperLocked(), nx, ny, nw, nh, vision.RenderOptions{
		MaxWidth:       m.maxWidth,
		ProtectedMasks: m.guard.MaskRegions(allWindows),
	})
	if err != nil {
		return ActionResult{}, err
	}
	msg := fmt.Sprintf("zoomed region x=[%.1f..%.1f], y=[%.1f..%.1f] in 0..1000 target space (grid lines at 25%%, 50%%, 75%%)",
		nx, min(nx+nw, coords.GridMax), ny, min(ny+nh, coords.GridMax))
	return ActionResult{Session: m.snapshotLocked(), Image: &img, Message: msg}, nil
}

func (m *Manager) MoveMouse(ctx context.Context, nx, ny float64) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	allWindows := m.refreshTargetAndWindowsLocked(ctx)
	pt, err := m.mapperLocked().NormalizedToPoint(nx, ny)
	if err != nil {
		return ActionResult{}, err
	}
	if err := m.guard.CheckPoint(pt.LogicalX, pt.LogicalY, allWindows); err != nil {
		return ActionResult{}, err
	}
	if err := m.backend.InjectMouseMove(ctx, pt.LogicalX, pt.LogicalY, pt.StreamX, pt.StreamY); err != nil {
		return ActionResult{}, err
	}
	m.cursor = types.CursorState{
		LogicalX:   pt.LogicalX,
		LogicalY:   pt.LogicalY,
		NormX:      pt.NormX,
		NormY:      pt.NormY,
		Known:      true,
		LastAction: "move",
	}
	return ActionResult{Session: m.snapshotLocked(), Message: fmt.Sprintf("moved cursor to (%.1f, %.1f)", nx, ny)}, nil
}

func (m *Manager) Click(ctx context.Context, nx, ny float64, button string, count int, screenshotAfter bool) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	if button == "" {
		button = "left"
	}
	if count <= 0 {
		count = 1
	}
	if count > 3 {
		count = 3
	}
	allWindows := m.refreshTargetAndWindowsLocked(ctx)
	pt, err := m.mapperLocked().NormalizedToPoint(nx, ny)
	if err != nil {
		return ActionResult{}, err
	}
	if err := m.guard.CheckPoint(pt.LogicalX, pt.LogicalY, allWindows); err != nil {
		return ActionResult{}, err
	}

	if err := m.backend.InjectMouseMove(ctx, pt.LogicalX, pt.LogicalY, pt.StreamX, pt.StreamY); err != nil {
		return ActionResult{}, err
	}
	time.Sleep(15 * time.Millisecond)

	for i := 0; i < count; i++ {
		if m.status != types.StatusActive {
			return ActionResult{}, m.inactiveErrorLocked()
		}
		if err := m.backend.InjectMouseButton(ctx, button, true); err != nil {
			return ActionResult{}, err
		}
		time.Sleep(30 * time.Millisecond)
		if err := m.backend.InjectMouseButton(ctx, button, false); err != nil {
			return ActionResult{}, err
		}
		if i+1 < count {
			time.Sleep(55 * time.Millisecond)
		}
	}

	m.cursor = types.CursorState{
		LogicalX:   pt.LogicalX,
		LogicalY:   pt.LogicalY,
		NormX:      pt.NormX,
		NormY:      pt.NormY,
		Known:      true,
		LastAction: fmt.Sprintf("%s_click(%d)", button, count),
	}

	res := ActionResult{
		Session: m.snapshotLocked(),
		Message: fmt.Sprintf("clicked %s x%d at (%.1f, %.1f) -> logical (%d, %d)", button, count, nx, ny, pt.LogicalX, pt.LogicalY),
	}
	if screenshotAfter {
		time.Sleep(90 * time.Millisecond)
		allWindows = m.refreshTargetAndWindowsLocked(ctx)
		if img, err := m.captureEncodedLocked(ctx, allWindows, true); err == nil {
			res.Image = &img
		}
	}
	return res, nil
}

func (m *Manager) Drag(ctx context.Context, fromX, fromY, toX, toY float64, button string, steps int) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	if button == "" {
		button = "left"
	}
	if steps <= 0 {
		steps = 12
	}
	if steps > 60 {
		steps = 60
	}

	allWindows := m.refreshTargetAndWindowsLocked(ctx)
	mapper := m.mapperLocked()
	p0, err := mapper.NormalizedToPoint(fromX, fromY)
	if err != nil {
		return ActionResult{}, err
	}
	p1, err := mapper.NormalizedToPoint(toX, toY)
	if err != nil {
		return ActionResult{}, err
	}
	// Guard entire drag path against protected Antigravity windows.
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		ix := fromX + (toX-fromX)*t
		iy := fromY + (toY-fromY)*t
		pi, err := mapper.NormalizedToPoint(ix, iy)
		if err != nil {
			return ActionResult{}, err
		}
		if err := m.guard.CheckPoint(pi.LogicalX, pi.LogicalY, allWindows); err != nil {
			return ActionResult{}, err
		}
	}

	if err := m.backend.InjectMouseMove(ctx, p0.LogicalX, p0.LogicalY, p0.StreamX, p0.StreamY); err != nil {
		return ActionResult{}, err
	}
	time.Sleep(15 * time.Millisecond)
	if err := m.backend.InjectMouseButton(ctx, button, true); err != nil {
		return ActionResult{}, err
	}
	defer func() {
		_ = m.backend.InjectMouseButton(context.Background(), button, false)
	}()

	for i := 1; i <= steps; i++ {
		if m.status != types.StatusActive {
			return ActionResult{}, m.inactiveErrorLocked()
		}
		t := float64(i) / float64(steps)
		ix := fromX + (toX-fromX)*t
		iy := fromY + (toY-fromY)*t
		pi, _ := mapper.NormalizedToPoint(ix, iy)
		if err := m.backend.InjectMouseMove(ctx, pi.LogicalX, pi.LogicalY, pi.StreamX, pi.StreamY); err != nil {
			return ActionResult{}, err
		}
		time.Sleep(10 * time.Millisecond)
	}

	m.cursor = types.CursorState{
		LogicalX:   p1.LogicalX,
		LogicalY:   p1.LogicalY,
		NormX:      p1.NormX,
		NormY:      p1.NormY,
		Known:      true,
		LastAction: "drag",
	}
	return ActionResult{
		Session: m.snapshotLocked(),
		Message: fmt.Sprintf("dragged from (%.1f, %.1f) to (%.1f, %.1f)", fromX, fromY, toX, toY),
	}, nil
}

func (m *Manager) Scroll(ctx context.Context, nx, ny *float64, dx, dy float64) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	allWindows := m.refreshTargetAndWindowsLocked(ctx)
	if nx != nil && ny != nil {
		pt, err := m.mapperLocked().NormalizedToPoint(*nx, *ny)
		if err != nil {
			return ActionResult{}, err
		}
		if err := m.guard.CheckPoint(pt.LogicalX, pt.LogicalY, allWindows); err != nil {
			return ActionResult{}, err
		}
		if err := m.backend.InjectMouseMove(ctx, pt.LogicalX, pt.LogicalY, pt.StreamX, pt.StreamY); err != nil {
			return ActionResult{}, err
		}
		m.cursor = types.CursorState{
			LogicalX:   pt.LogicalX,
			LogicalY:   pt.LogicalY,
			NormX:      pt.NormX,
			NormY:      pt.NormY,
			Known:      true,
			LastAction: "scroll",
		}
	}
	if err := m.backend.InjectMouseScroll(ctx, dx, dy); err != nil {
		return ActionResult{}, err
	}
	return ActionResult{Session: m.snapshotLocked(), Message: fmt.Sprintf("scrolled dx=%.1f dy=%.1f", dx, dy)}, nil
}

func (m *Manager) TypeText(ctx context.Context, text string, enter bool) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	focused, err := m.backend.GetFocusedWindow(ctx)
	if err == nil {
		if err := m.guard.CheckKeyboard(focused); err != nil {
			return ActionResult{}, err
		}
	}
	if err := m.backend.InjectText(ctx, text); err != nil {
		return ActionResult{}, err
	}
	if enter {
		if err := m.pressComboLocked(ctx, "Return"); err != nil {
			return ActionResult{}, err
		}
	}
	return ActionResult{Session: m.snapshotLocked(), Message: fmt.Sprintf("typed %d chars", len(text))}, nil
}

func (m *Manager) PressKey(ctx context.Context, combo string) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireActiveLocked(); err != nil {
		return ActionResult{}, err
	}
	focused, err := m.backend.GetFocusedWindow(ctx)
	if err == nil {
		if err := m.guard.CheckKeyboard(focused); err != nil {
			return ActionResult{}, err
		}
	}
	if err := m.pressComboLocked(ctx, combo); err != nil {
		return ActionResult{}, err
	}
	return ActionResult{Session: m.snapshotLocked(), Message: fmt.Sprintf("pressed %s", combo)}, nil
}

func (m *Manager) pressComboLocked(ctx context.Context, combo string) error {
	parts := strings.Split(combo, "+")
	keys := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			keys = append(keys, p)
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("empty key combination")
	}
	for _, k := range keys {
		if err := m.backend.InjectKey(ctx, k, true); err != nil {
			return err
		}
	}
	time.Sleep(25 * time.Millisecond)
	for i := len(keys) - 1; i >= 0; i-- {
		_ = m.backend.InjectKey(ctx, keys[i], false)
	}
	return nil
}

type BatchStep struct {
	Type   string   `json:"type"` // click, move_mouse, drag, scroll, type_text, press_key, wait
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	FromX  float64  `json:"from_x,omitempty"`
	FromY  float64  `json:"from_y,omitempty"`
	ToX    float64  `json:"to_x,omitempty"`
	ToY    float64  `json:"to_y,omitempty"`
	Button string   `json:"button,omitempty"`
	Count  int      `json:"count,omitempty"`
	Steps  int      `json:"steps,omitempty"`
	DX     float64  `json:"dx,omitempty"`
	DY     float64  `json:"dy,omitempty"`
	Text   string   `json:"text,omitempty"`
	Enter  bool     `json:"enter,omitempty"`
	Keys   string   `json:"keys,omitempty"`
	Ms     int      `json:"ms,omitempty"`
}

func (m *Manager) BatchActions(ctx context.Context, actions []BatchStep, screenshotAfter bool) (ActionResult, error) {
	if len(actions) == 0 {
		return ActionResult{}, fmt.Errorf("actions list is empty")
	}
	if len(actions) > 30 {
		return ActionResult{}, fmt.Errorf("too many batch actions (%d > max 30)", len(actions))
	}

	completed := 0
	for i, step := range actions {
		select {
		case <-ctx.Done():
			return ActionResult{}, ctx.Err()
		default:
		}
		if st := m.Status().Status; st != types.StatusActive {
			return ActionResult{}, fmt.Errorf("batch stopped at step %d/%d: session is %s", i+1, len(actions), st)
		}

		var err error
		switch step.Type {
		case "click":
			if step.X == nil || step.Y == nil {
				err = fmt.Errorf("click requires x and y")
			} else {
				_, err = m.Click(ctx, *step.X, *step.Y, step.Button, step.Count, false)
			}
		case "move_mouse":
			if step.X == nil || step.Y == nil {
				err = fmt.Errorf("move_mouse requires x and y")
			} else {
				_, err = m.MoveMouse(ctx, *step.X, *step.Y)
			}
		case "drag":
			_, err = m.Drag(ctx, step.FromX, step.FromY, step.ToX, step.ToY, step.Button, step.Steps)
		case "scroll":
			_, err = m.Scroll(ctx, step.X, step.Y, step.DX, step.DY)
		case "type_text":
			_, err = m.TypeText(ctx, step.Text, step.Enter)
		case "press_key":
			_, err = m.PressKey(ctx, step.Keys)
		case "wait":
			ms := step.Ms
			if ms < 0 {
				ms = 0
			}
			if ms > 5000 {
				ms = 5000
			}
			err = m.interruptibleWait(ctx, time.Duration(ms)*time.Millisecond)
		default:
			err = fmt.Errorf("unknown batch action type %q", step.Type)
		}

		if err != nil {
			return ActionResult{}, fmt.Errorf("batch step %d (%s) failed after %d completed: %w", i+1, step.Type, completed, err)
		}
		completed++
	}

	res := ActionResult{
		Session: m.Status(),
		Message: fmt.Sprintf("completed %d/%d batch actions", completed, len(actions)),
	}
	if screenshotAfter {
		if shot, err := m.Screenshot(ctx, true); err == nil {
			res.Image = shot.Image
			res.Session = shot.Session
		}
	}
	return res, nil
}

func (m *Manager) interruptibleWait(ctx context.Context, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if st := m.Status().Status; st != types.StatusActive {
			return fmt.Errorf("interrupted during wait: session is %s", st)
		}
		rem := time.Until(deadline)
		if rem > 50*time.Millisecond {
			rem = 50 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(rem):
		}
	}
	return nil
}

func (m *Manager) Resume(ctx context.Context) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.status != types.StatusPaused {
		return ActionResult{}, fmt.Errorf("cannot resume: session is %s (expected paused)", m.status)
	}
	m.status = types.StatusActive
	m.pauseReason = ""
	_ = m.backend.UpdateOverlay(ctx, m.overlayStateLocked("active", fmt.Sprintf("Agent Controlling · %s", m.targetLabel)))
	return ActionResult{Session: m.snapshotLocked(), Message: "session resumed"}, nil
}

func (m *Manager) End(ctx context.Context) (ActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.status == types.StatusIdle {
		return ActionResult{Session: m.snapshotLocked(), Message: "no active session"}, nil
	}
	_ = m.backend.UpdateOverlay(ctx, types.OverlayState{Visible: false, State: "stopping"})
	_ = m.backend.StopCapture(ctx)
	m.status = types.StatusIdle
	m.pauseReason = ""
	m.abortReason = ""
	m.cursor = types.CursorState{}
	return ActionResult{Session: m.snapshotLocked(), Message: "computer use session ended"}, nil
}

func (m *Manager) Status() SessionSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) requireActiveLocked() error {
	if m.status == types.StatusActive {
		return nil
	}
	return m.inactiveErrorLocked()
}

func (m *Manager) inactiveErrorLocked() error {
	switch m.status {
	case types.StatusIdle:
		return fmt.Errorf("no active session; call start_session first")
	case types.StatusPaused:
		return fmt.Errorf("session paused (%s); wait for user or call resume_session when user confirms", m.pauseReason)
	case types.StatusAborted:
		return fmt.Errorf("session aborted by user (%s); stop controlling and report to user", m.abortReason)
	default:
		return fmt.Errorf("session unavailable (%s)", m.status)
	}
}

func (m *Manager) refreshTargetAndWindowsLocked(ctx context.Context) []types.WindowInfo {
	allWindows, err := m.backend.ListWindows(ctx)
	if err != nil {
		return nil
	}
	if m.targetType == types.TargetWindow {
		for _, w := range allWindows {
			if w.ID == m.targetID && !w.Bounds().Empty() {
				if w.Bounds() != m.targetBounds {
					m.targetBounds = w.Bounds()
					m.targetLabel = formatWindowLabel(w)
					state := "active"
					label := fmt.Sprintf("Agent Controlling · %s", m.targetLabel)
					if m.status == types.StatusPaused {
						state = "paused"
						label = "PAUSED · User took control · Esc×2 or Stop to end"
					}
					_ = m.backend.UpdateOverlay(ctx, m.overlayStateLocked(state, label))
				}
				break
			}
		}
	}
	return allWindows
}

func (m *Manager) captureEncodedLocked(ctx context.Context, allWindows []types.WindowInfo, includeCursor bool) (vision.EncodedImage, error) {
	frame, err := m.backend.CaptureFrame(ctx)
	if err != nil {
		return vision.EncodedImage{}, fmt.Errorf("capture frame: %w", err)
	}
	if frame.Meta.Width > 0 && frame.Meta.Height > 0 {
		m.streamWidth = frame.Meta.Width
		m.streamHeight = frame.Meta.Height
	}
	opts := vision.RenderOptions{
		MaxWidth:       m.maxWidth,
		ProtectedMasks: m.guard.MaskRegions(allWindows),
	}
	if includeCursor && m.cursor.Known {
		nx, ny := m.cursor.NormX, m.cursor.NormY
		opts.CursorNormX = &nx
		opts.CursorNormY = &ny
	}
	return vision.RenderTarget(frame, m.mapperLocked(), opts)
}

func (m *Manager) mapperLocked() coords.Mapper {
	return coords.Mapper{
		Monitor:      m.monitor,
		TargetBounds: m.targetBounds,
		PortalWidth:  m.portalWidth,
		PortalHeight: m.portalHeight,
		StreamWidth:  m.streamWidth,
		StreamHeight: m.streamHeight,
	}
}

func defaultTokenPath() string {
	stateDir := os.Getenv("XDG_STATE_HOME")
	if stateDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			stateDir = filepath.Join(home, ".local", "state")
		}
	}
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, "agy-computer-use", "restore_token")
}

func loadRestoreToken(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveRestoreToken(path, token string) {
	if path == "" || token == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(path, []byte(token+"\n"), 0o600)
}

func (m *Manager) overlayStateLocked(state, label string) types.OverlayState {
	return types.OverlayState{
		Visible:     true,
		State:       state,
		X:           m.targetBounds.X - m.monitor.X,
		Y:           m.targetBounds.Y - m.monitor.Y,
		Width:       m.targetBounds.Width,
		Height:      m.targetBounds.Height,
		MonitorName: m.monitor.Name,
		Label:       label,
	}
}

func (m *Manager) snapshotLocked() SessionSnapshot {
	return SessionSnapshot{
		Status:          m.status,
		TargetType:      m.targetType,
		TargetID:        m.targetID,
		TargetLabel:     m.targetLabel,
		TargetBounds:    m.targetBounds,
		Monitor:         m.monitor,
		Cursor:          m.cursor,
		HotkeyArmed:     m.hotkeyArmed,
		MouseWatchArmed: m.mouseWatchArmed,
		PauseReason:     m.pauseReason,
		AbortReason:     m.abortReason,
		CoordSpace:      "0..1000 normalized within target_bounds",
	}
}

func (m *Manager) findAllowedWindow(all []types.WindowInfo, id string) (types.WindowInfo, error) {
	if id == "" {
		return types.WindowInfo{}, fmt.Errorf("window id is required")
	}
	for _, w := range all {
		if w.ID == id {
			if m.guard.IsProtectedWindow(w) {
				return types.WindowInfo{}, fmt.Errorf("blocked: cannot target protected Antigravity window")
			}
			if w.Bounds().Empty() {
				return types.WindowInfo{}, fmt.Errorf("window %q has empty bounds (minimized?)", id)
			}
			return w, nil
		}
	}
	return types.WindowInfo{}, fmt.Errorf("window %q not found", id)
}

func pickMonitorByID(monitors []types.MonitorInfo, id string) types.MonitorInfo {
	if id != "" {
		for _, mon := range monitors {
			if mon.ID == id || mon.Name == id {
				return mon
			}
		}
	}
	for _, mon := range monitors {
		if mon.Primary {
			return mon
		}
	}
	return monitors[0]
}

func pickMonitorForRect(monitors []types.MonitorInfo, r types.Rect, hintID string) types.MonitorInfo {
	if hintID != "" {
		for _, mon := range monitors {
			if mon.ID == hintID || mon.Name == hintID {
				return mon
			}
		}
	}
	cx, cy := r.X+r.Width/2, r.Y+r.Height/2
	for _, mon := range monitors {
		if mon.Bounds().Contains(cx, cy) {
			return mon
		}
	}
	return pickMonitorByID(monitors, "")
}

func formatWindowLabel(w types.WindowInfo) string {
	title := strings.TrimSpace(w.Title)
	if len(title) > 40 {
		title = title[:37] + "..."
	}
	if title == "" {
		return w.AppID
	}
	return title
}
