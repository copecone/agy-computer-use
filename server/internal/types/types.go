package types

type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (r Rect) Empty() bool {
	return r.Width <= 0 || r.Height <= 0
}

func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height
}

func (r Rect) ContainsMargin(x, y, margin int) bool {
	return x >= r.X-margin && x < r.X+r.Width+margin && y >= r.Y-margin && y < r.Y+r.Height+margin
}

func (r Rect) Intersect(other Rect) Rect {
	x1 := max(r.X, other.X)
	y1 := max(r.Y, other.Y)
	x2 := min(r.X+r.Width, other.X+other.Width)
	y2 := min(r.Y+r.Height, other.Y+other.Height)
	if x2 <= x1 || y2 <= y1 {
		return Rect{}
	}
	return Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1}
}

type MonitorInfo struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	X       int     `json:"x"`
	Y       int     `json:"y"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Scale   float64 `json:"scale"`
	Primary bool    `json:"primary"`
}

func (m MonitorInfo) Bounds() Rect {
	return Rect{X: m.X, Y: m.Y, Width: m.Width, Height: m.Height}
}

type WindowInfo struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	AppID     string `json:"app_id"`
	PID       int    `json:"pid"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	MonitorID  string `json:"monitor_id"`
	Focused    bool   `json:"focused"`
	Minimized  bool   `json:"minimized"`
	StackOrder int    `json:"stack_order"`
}

func (w WindowInfo) Bounds() Rect {
	return Rect{X: w.X, Y: w.Y, Width: w.Width, Height: w.Height}
}

type FrameMeta struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Stride      int    `json:"stride"`
	Format      string `json:"format"`
	TimestampMs int64  `json:"timestamp_ms"`
}

type Frame struct {
	Meta FrameMeta
	Data []byte
}

type CaptureInfo struct {
	StreamWidth     int    `json:"stream_width"`
	StreamHeight    int    `json:"stream_height"`
	MonitorID       string `json:"monitor_id"`
	RestoreToken    string `json:"restore_token"`
	HotkeyArmed     bool   `json:"hotkey_armed"`
	MouseWatchArmed bool   `json:"mouse_watch_armed"`
}

type OverlayState struct {
	Visible     bool   `json:"visible"`
	State       string `json:"state"` // "active", "paused", "stopping"
	X           int    `json:"x"`
	Y           int    `json:"y"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	MonitorName string `json:"monitor_name"`
	Label       string `json:"label"`
}

type SessionStatus string

const (
	StatusIdle    SessionStatus = "idle"
	StatusActive  SessionStatus = "active"
	StatusPaused  SessionStatus = "paused"
	StatusAborted SessionStatus = "aborted"
)

type TargetType string

const (
	TargetMonitor TargetType = "monitor"
	TargetWindow  TargetType = "window"
)

type CursorState struct {
	LogicalX   int     `json:"logical_x"`
	LogicalY   int     `json:"logical_y"`
	NormX      float64 `json:"norm_x"`
	NormY      float64 `json:"norm_y"`
	Known      bool    `json:"known"`
	LastAction string  `json:"last_action,omitempty"`
}

type NativeEvent struct {
	Event  string `json:"event"`
	Reason string `json:"reason,omitempty"`
	DX     int    `json:"dx,omitempty"`
	DY     int    `json:"dy,omitempty"`
}
