package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"

	"agy-computer-use/internal/types"
)

// Backend abstracts the Rust native daemon so session logic can be tested cleanly.
type Backend interface {
	SetEventHandler(fn func(types.NativeEvent))
	Ping(ctx context.Context) (map[string]any, error)
	ListMonitors(ctx context.Context) ([]types.MonitorInfo, error)
	ListWindows(ctx context.Context) ([]types.WindowInfo, error)
	GetFocusedWindow(ctx context.Context) (*types.WindowInfo, error)
	StartCapture(ctx context.Context, monitorID, restoreToken string) (types.CaptureInfo, error)
	StopCapture(ctx context.Context) error
	CaptureFrame(ctx context.Context) (types.Frame, error)
	InjectMouseMove(ctx context.Context, logicalX, logicalY int, streamX, streamY float64) error
	InjectMouseButton(ctx context.Context, button string, pressed bool) error
	InjectMouseScroll(ctx context.Context, dx, dy float64) error
	InjectKey(ctx context.Context, key string, pressed bool) error
	InjectText(ctx context.Context, text string) error
	FocusWindow(ctx context.Context, id string) error
	UpdateOverlay(ctx context.Context, state types.OverlayState) error
	Close() error
}

type rpcRequest struct {
	ID     uint64 `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type rpcMessage struct {
	Type      string          `json:"type"`
	ID        uint64          `json:"id,omitempty"`
	OK        bool            `json:"ok,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	BinaryLen int             `json:"binary_len,omitempty"`
	Event     string          `json:"event,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	DX        int             `json:"dx,omitempty"`
	DY        int             `json:"dy,omitempty"`
}

type rpcResponse struct {
	OK     bool
	Result json.RawMessage
	Error  string
	Binary []byte
}

// Client manages the agy-cu-native child process over stdin/stdout.
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	writeMu sync.Mutex
	nextID  atomic.Uint64

	pendingMu sync.Mutex
	pending   map[uint64]chan rpcResponse

	eventMu sync.RWMutex
	onEvent func(types.NativeEvent)

	closed chan struct{}
	once   sync.Once
}

// ResolveBinary locates agy-cu-native via AGY_CU_NATIVE_BIN or next to the server executable.
func ResolveBinary() (string, error) {
	if envPath := os.Getenv("AGY_CU_NATIVE_BIN"); envPath != "" {
		if _, err := os.Stat(envPath); err == nil {
			return envPath, nil
		}
		return "", fmt.Errorf("AGY_CU_NATIVE_BIN=%q not found", envPath)
	}
	exe, err := os.Executable()
	if err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "agy-cu-native")
		if _, err := os.Stat(sibling); err == nil {
			return sibling, nil
		}
	}
	if p, err := exec.LookPath("agy-cu-native"); err == nil {
		return p, nil
	}
	return "", errors.New("agy-cu-native binary not found (set AGY_CU_NATIVE_BIN or place next to agy-cu-server)")
}

// Spawn starts the agy-cu-native child process and begins reading responses/events.
func Spawn(binPath string) (*Client, error) {
	cmd := exec.Command(binPath)
	cmd.Stderr = os.Stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", binPath, err)
	}

	c := &Client{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		pending: make(map[uint64]chan rpcResponse),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *Client) SetEventHandler(fn func(types.NativeEvent)) {
	c.eventMu.Lock()
	c.onEvent = fn
	c.eventMu.Unlock()
}

func (c *Client) readLoop() {
	defer c.shutdownPending(errors.New("native daemon exited"))
	r := bufio.NewReaderSize(c.stdout, 256*1024)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			fmt.Fprintf(os.Stderr, "[agy-cu-server] bad native IPC line: %v\n", err)
			continue
		}

		var bin []byte
		if msg.BinaryLen > 0 {
			bin = make([]byte, msg.BinaryLen)
			if _, err := io.ReadFull(r, bin); err != nil {
				return
			}
		}

		switch msg.Type {
		case "response":
			c.pendingMu.Lock()
			ch, ok := c.pending[msg.ID]
			if ok {
				delete(c.pending, msg.ID)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- rpcResponse{
					OK:     msg.OK,
					Result: msg.Result,
					Error:  msg.Error,
					Binary: bin,
				}
			}
		case "event":
			c.eventMu.RLock()
			fn := c.onEvent
			c.eventMu.RUnlock()
			if fn != nil {
				// Dispatch asynchronously so event handlers can safely invoke RPCs without deadlocking readLoop.
				ev := types.NativeEvent{
					Event:  msg.Event,
					Reason: msg.Reason,
					DX:     msg.DX,
					DY:     msg.DY,
				}
				go fn(ev)
			}
		}
	}
}

func (c *Client) shutdownPending(err error) {
	c.once.Do(func() {
		close(c.closed)
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			ch <- rpcResponse{OK: false, Error: err.Error()}
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	})
}

func (c *Client) call(ctx context.Context, method string, params any) (rpcResponse, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)

	c.pendingMu.Lock()
	select {
	case <-c.closed:
		c.pendingMu.Unlock()
		return rpcResponse{}, errors.New("native daemon is closed")
	default:
		c.pending[id] = ch
	}
	c.pendingMu.Unlock()

	payload, err := json.Marshal(rpcRequest{ID: id, Method: method, Params: params})
	if err != nil {
		c.removePending(id)
		return rpcResponse{}, err
	}
	payload = append(payload, '\n')

	c.writeMu.Lock()
	_, err = c.stdin.Write(payload)
	c.writeMu.Unlock()
	if err != nil {
		c.removePending(id)
		return rpcResponse{}, fmt.Errorf("write native request %s: %w", method, err)
	}

	select {
	case resp := <-ch:
		if !resp.OK {
			return rpcResponse{}, errors.New(resp.Error)
		}
		return resp, nil
	case <-ctx.Done():
		c.removePending(id)
		return rpcResponse{}, ctx.Err()
	case <-c.closed:
		c.removePending(id)
		return rpcResponse{}, errors.New("native daemon exited while waiting for response")
	}
}

func (c *Client) removePending(id uint64) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

func (c *Client) Ping(ctx context.Context) (map[string]any, error) {
	resp, err := c.call(ctx, "ping", nil)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListMonitors(ctx context.Context) ([]types.MonitorInfo, error) {
	resp, err := c.call(ctx, "list_monitors", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Monitors []types.MonitorInfo `json:"monitors"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, err
	}
	return out.Monitors, nil
}

func (c *Client) ListWindows(ctx context.Context) ([]types.WindowInfo, error) {
	resp, err := c.call(ctx, "list_windows", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Windows []types.WindowInfo `json:"windows"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, err
	}
	return out.Windows, nil
}

func (c *Client) GetFocusedWindow(ctx context.Context) (*types.WindowInfo, error) {
	resp, err := c.call(ctx, "get_focused_window", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Window *types.WindowInfo `json:"window"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, err
	}
	return out.Window, nil
}

func (c *Client) StartCapture(ctx context.Context, monitorID, restoreToken string) (types.CaptureInfo, error) {
	resp, err := c.call(ctx, "start_capture", map[string]any{
		"monitor_id":    monitorID,
		"restore_token": restoreToken,
	})
	if err != nil {
		return types.CaptureInfo{}, err
	}
	var out types.CaptureInfo
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return types.CaptureInfo{}, err
	}
	return out, nil
}

func (c *Client) StopCapture(ctx context.Context) error {
	_, err := c.call(ctx, "stop_capture", nil)
	return err
}

func (c *Client) CaptureFrame(ctx context.Context) (types.Frame, error) {
	resp, err := c.call(ctx, "capture_frame", nil)
	if err != nil {
		return types.Frame{}, err
	}
	var meta types.FrameMeta
	if err := json.Unmarshal(resp.Result, &meta); err != nil {
		return types.Frame{}, err
	}
	return types.Frame{Meta: meta, Data: resp.Binary}, nil
}

func (c *Client) InjectMouseMove(ctx context.Context, logicalX, logicalY int, streamX, streamY float64) error {
	_, err := c.call(ctx, "inject_mouse_move", map[string]any{
		"x":        logicalX,
		"y":        logicalY,
		"stream_x": streamX,
		"stream_y": streamY,
	})
	return err
}

func (c *Client) InjectMouseButton(ctx context.Context, button string, pressed bool) error {
	_, err := c.call(ctx, "inject_mouse_button", map[string]any{
		"button":  button,
		"pressed": pressed,
	})
	return err
}

func (c *Client) InjectMouseScroll(ctx context.Context, dx, dy float64) error {
	_, err := c.call(ctx, "inject_mouse_scroll", map[string]any{
		"dx": dx,
		"dy": dy,
	})
	return err
}

func (c *Client) InjectKey(ctx context.Context, key string, pressed bool) error {
	_, err := c.call(ctx, "inject_key", map[string]any{
		"key":     key,
		"pressed": pressed,
	})
	return err
}

func (c *Client) InjectText(ctx context.Context, text string) error {
	_, err := c.call(ctx, "inject_text", map[string]any{
		"text": text,
	})
	return err
}

func (c *Client) FocusWindow(ctx context.Context, id string) error {
	_, err := c.call(ctx, "focus_window", map[string]any{"id": id})
	return err
}

func (c *Client) UpdateOverlay(ctx context.Context, state types.OverlayState) error {
	_, err := c.call(ctx, "overlay_update", state)
	return err
}

func (c *Client) Close() error {
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_ = c.cmd.Wait()
	c.shutdownPending(errors.New("client closed"))
	return nil
}
