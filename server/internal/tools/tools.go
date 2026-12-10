package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"agy-computer-use/internal/mcp"
	"agy-computer-use/internal/session"
	"agy-computer-use/internal/types"
)

func RegisterAll(srv *mcp.Server, mgr *session.Manager) {
	srv.Register(mcp.ToolDef{
		Name:        "list_monitors",
		Description: "List available displays with logical bounds and scale factor.",
		InputSchema: objSchema(nil, nil),
	}, func(ctx context.Context, _ json.RawMessage) mcp.ToolResult {
		monitors, err := mgr.ListMonitors(ctx)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return jsonResult(map[string]any{"monitors": monitors})
	})

	srv.Register(mcp.ToolDef{
		Name:        "list_windows",
		Description: "List visible desktop windows the agent may target. Antigravity windows are automatically excluded.",
		InputSchema: objSchema(nil, nil),
	}, func(ctx context.Context, _ json.RawMessage) mcp.ToolResult {
		windows, err := mgr.ListWindows(ctx)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return jsonResult(map[string]any{"windows": windows})
	})

	srv.Register(mcp.ToolDef{
		Name:        "start_session",
		Description: "Start a computer-use session, show the smooth animated border overlay on the chosen monitor or window, arm the user abort hotkey and physical-mouse auto-pause, and return the initial screenshot. Coordinates in all actions use canonical 0..1000 normalized space within the active target.",
		InputSchema: objSchema(map[string]any{
			"target_type": map[string]any{"type": "string", "enum": []string{"monitor", "window"}, "description": "Control an entire monitor or a specific window (default: monitor)."},
			"target_id":   map[string]any{"type": "string", "description": "Optional monitor ID/name or window ID from list_monitors / list_windows."},
			"max_width":   map[string]any{"type": "integer", "description": "Max screenshot width in pixels (default 1280)."},
		}, nil),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			TargetType string `json:"target_type"`
			TargetID   string `json:"target_id"`
			MaxWidth   int    `json:"max_width"`
		}
		_ = json.Unmarshal(raw, &p)
		res, err := mgr.Start(ctx, session.StartOptions{
			TargetType: types.TargetType(p.TargetType),
			TargetID:   p.TargetID,
			MaxWidth:   p.MaxWidth,
		})
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "select_window",
		Description: "Switch the active session target to a specific window (Antigravity windows are rejected). Re-frames capture, 0..1000 coordinate space, and the glowing border around that window.",
		InputSchema: objSchema(map[string]any{
			"window_id": map[string]any{"type": "string", "description": "Window ID from list_windows."},
			"focus":     map[string]any{"type": "boolean", "description": "Bring the window to focus (default true)."},
		}, []string{"window_id"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			WindowID string `json:"window_id"`
			Focus    *bool  `json:"focus"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		focus := true
		if p.Focus != nil {
			focus = *p.Focus
		}
		res, err := mgr.SelectWindow(ctx, p.WindowID, focus)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "select_monitor",
		Description: "Switch the active session target to a full monitor (Antigravity windows remain masked and click-blocked).",
		InputSchema: objSchema(map[string]any{
			"monitor_id": map[string]any{"type": "string", "description": "Optional monitor ID or name (default: primary)."},
		}, nil),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			MonitorID string `json:"monitor_id"`
		}
		_ = json.Unmarshal(raw, &p)
		res, err := mgr.SelectMonitor(ctx, p.MonitorID)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "screenshot",
		Description: "Capture the current target (monitor or window) with Antigravity regions masked out.",
		InputSchema: objSchema(map[string]any{
			"include_cursor": map[string]any{"type": "boolean", "description": "Overlay a reticle at the last agent cursor position (default true)."},
		}, nil),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			IncludeCursor *bool `json:"include_cursor"`
		}
		_ = json.Unmarshal(raw, &p)
		inc := true
		if p.IncludeCursor != nil {
			inc = *p.IncludeCursor
		}
		res, err := mgr.Screenshot(ctx, inc)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "zoom_region",
		Description: "Crop and magnify a sub-region in 0..1000 target coordinates at native resolution with a 4x4 precision grid. Use before clicking tiny UI controls to achieve <1% miss rate.",
		InputSchema: objSchema(map[string]any{
			"x":      map[string]any{"type": "number", "description": "Left edge in 0..1000 space."},
			"y":      map[string]any{"type": "number", "description": "Top edge in 0..1000 space."},
			"width":  map[string]any{"type": "number", "description": "Region width in 0..1000 space."},
			"height": map[string]any{"type": "number", "description": "Region height in 0..1000 space."},
		}, []string{"x", "y", "width", "height"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			X      float64 `json:"x"`
			Y      float64 `json:"y"`
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		res, err := mgr.ZoomRegion(ctx, p.X, p.Y, p.Width, p.Height)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "click",
		Description: "Click at canonical 0..1000 target coordinates. Automatically blocked if the coordinate overlaps Antigravity or the session was paused/aborted by the user.",
		InputSchema: objSchema(map[string]any{
			"x":                map[string]any{"type": "number", "description": "X coordinate in [0..1000]."},
			"y":                map[string]any{"type": "number", "description": "Y coordinate in [0..1000]."},
			"button":           map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}, "description": "Mouse button (default left)."},
			"count":            map[string]any{"type": "integer", "description": "Click count 1..3 (default 1)."},
			"screenshot_after": map[string]any{"type": "boolean", "description": "Return a post-click screenshot with landing reticle (default true)."},
		}, []string{"x", "y"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			X               float64 `json:"x"`
			Y               float64 `json:"y"`
			Button          string  `json:"button"`
			Count           int     `json:"count"`
			ScreenshotAfter *bool   `json:"screenshot_after"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		after := true
		if p.ScreenshotAfter != nil {
			after = *p.ScreenshotAfter
		}
		res, err := mgr.Click(ctx, p.X, p.Y, p.Button, p.Count, after)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "move_mouse",
		Description: "Move mouse cursor to canonical 0..1000 target coordinates without clicking.",
		InputSchema: objSchema(map[string]any{
			"x": map[string]any{"type": "number"},
			"y": map[string]any{"type": "number"},
		}, []string{"x", "y"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		res, err := mgr.MoveMouse(ctx, p.X, p.Y)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "drag",
		Description: "Drag smoothly from (from_x, from_y) to (to_x, to_y) in 0..1000 space.",
		InputSchema: objSchema(map[string]any{
			"from_x": map[string]any{"type": "number"},
			"from_y": map[string]any{"type": "number"},
			"to_x":   map[string]any{"type": "number"},
			"to_y":   map[string]any{"type": "number"},
			"button": map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
			"steps":  map[string]any{"type": "integer"},
		}, []string{"from_x", "from_y", "to_x", "to_y"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			FromX  float64 `json:"from_x"`
			FromY  float64 `json:"from_y"`
			ToX    float64 `json:"to_x"`
			ToY    float64 `json:"to_y"`
			Button string  `json:"button"`
			Steps  int     `json:"steps"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		res, err := mgr.Drag(ctx, p.FromX, p.FromY, p.ToX, p.ToY, p.Button, p.Steps)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "scroll",
		Description: "Scroll vertically (dy) and/or horizontally (dx), optionally moving to (x, y) first.",
		InputSchema: objSchema(map[string]any{
			"x":  map[string]any{"type": "number"},
			"y":  map[string]any{"type": "number"},
			"dx": map[string]any{"type": "number"},
			"dy": map[string]any{"type": "number"},
		}, []string{"dy"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			X  *float64 `json:"x"`
			Y  *float64 `json:"y"`
			DX float64  `json:"dx"`
			DY float64  `json:"dy"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		res, err := mgr.Scroll(ctx, p.X, p.Y, p.DX, p.DY)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "type_text",
		Description: "Type text into the currently focused window. Blocked if Antigravity holds focus.",
		InputSchema: objSchema(map[string]any{
			"text":  map[string]any{"type": "string"},
			"enter": map[string]any{"type": "boolean", "description": "Press Return after typing."},
		}, []string{"text"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			Text  string `json:"text"`
			Enter bool   `json:"enter"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		res, err := mgr.TypeText(ctx, p.Text, p.Enter)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "press_key",
		Description: "Press a key or key chord (e.g. 'Return', 'Ctrl+l', 'Alt+F4', 'Escape'). Blocked if Antigravity holds focus.",
		InputSchema: objSchema(map[string]any{
			"keys": map[string]any{"type": "string"},
		}, []string{"keys"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			Keys string `json:"keys"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		res, err := mgr.PressKey(ctx, p.Keys)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "batch_actions",
		Description: "Execute up to 30 desktop actions sequentially in one turn (click, move_mouse, drag, scroll, type_text, press_key, wait) with optional final screenshot. Stops immediately mid-batch if the user pauses or aborts.",
		InputSchema: objSchema(map[string]any{
			"actions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":   map[string]any{"type": "string", "enum": []string{"click", "move_mouse", "drag", "scroll", "type_text", "press_key", "wait"}},
						"x":      map[string]any{"type": "number"},
						"y":      map[string]any{"type": "number"},
						"from_x": map[string]any{"type": "number"},
						"from_y": map[string]any{"type": "number"},
						"to_x":   map[string]any{"type": "number"},
						"to_y":   map[string]any{"type": "number"},
						"button": map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
						"count":  map[string]any{"type": "integer"},
						"steps":  map[string]any{"type": "integer"},
						"dx":     map[string]any{"type": "number"},
						"dy":     map[string]any{"type": "number"},
						"text":   map[string]any{"type": "string"},
						"enter":  map[string]any{"type": "boolean"},
						"keys":   map[string]any{"type": "string"},
						"ms":     map[string]any{"type": "integer", "description": "Wait duration in ms (0..5000)."},
					},
					"required": []string{"type"},
				},
			},
			"screenshot_after": map[string]any{"type": "boolean", "description": "Return a final screenshot after the batch completes (default true)."},
		}, []string{"actions"}),
	}, func(ctx context.Context, raw json.RawMessage) mcp.ToolResult {
		var p struct {
			Actions         []session.BatchStep `json:"actions"`
			ScreenshotAfter *bool               `json:"screenshot_after"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return mcp.ErrorResult(err)
		}
		after := true
		if p.ScreenshotAfter != nil {
			after = *p.ScreenshotAfter
		}
		res, err := mgr.BatchActions(ctx, p.Actions, after)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "resume_session",
		Description: "Resume a paused session after the user confirms they are ready to hand control back.",
		InputSchema: objSchema(nil, nil),
	}, func(ctx context.Context, _ json.RawMessage) mcp.ToolResult {
		res, err := mgr.Resume(ctx)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})

	srv.Register(mcp.ToolDef{
		Name:        "end_session",
		Description: "End the active computer-use session, hide the border overlay, and release capture/input hooks.",
		InputSchema: objSchema(nil, nil),
	}, func(ctx context.Context, _ json.RawMessage) mcp.ToolResult {
		res, err := mgr.End(ctx)
		if err != nil {
			return mcp.ErrorResult(err)
		}
		return actionToMCP(res)
	})
}

func objSchema(props map[string]any, required []string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func jsonResult(v any) mcp.ToolResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcp.ErrorResult(err)
	}
	return mcp.ToolResult{Content: []mcp.ContentBlock{mcp.TextBlock(string(b))}}
}

func actionToMCP(res session.ActionResult) mcp.ToolResult {
	b, _ := json.MarshalIndent(res, "", "  ")
	blocks := []mcp.ContentBlock{mcp.TextBlock(string(b))}
	if res.Image != nil && len(res.Image.JPEG) > 0 {
		blocks = append(blocks, mcp.JPEGBlock(res.Image.JPEG))
	}
	return mcp.ToolResult{Content: blocks}
}

func FormatMeta(msg string, args ...any) string {
	return fmt.Sprintf(msg, args...)
}
