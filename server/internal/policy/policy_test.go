package policy

import (
	"testing"

	"agy-computer-use/internal/types"
)

func TestGuardBlocksAntigravity(t *testing.T) {
	g := NewGuardForTest([]int{4242}, []string{"antigravity"})
	windows := []types.WindowInfo{
		{ID: "w1", Title: "Antigravity Docs — Mozilla Firefox", AppID: "firefox", PID: 1001, X: 0, Y: 0, Width: 1200, Height: 900, StackOrder: 10},
		{ID: "w2", Title: "Antigravity — Workspace", AppID: "antigravity", PID: 4242, X: 0, Y: 0, Width: 1920, Height: 1080, StackOrder: 5},
		{ID: "w3", Title: "Helper", AppID: "electron", PID: 4242, X: 1300, Y: 100, Width: 300, Height: 200, StackOrder: 12},
	}

	allowed, protected := g.FilterWindows(windows)
	if len(allowed) != 1 || allowed[0].ID != "w1" {
		t.Fatalf("expected only firefox allowed, got %+v", allowed)
	}
	if len(protected) != 2 {
		t.Fatalf("expected 2 protected windows, got %d", len(protected))
	}

	// Firefox (stack 10) sits above Antigravity (stack 5) at (500,500) -> allowed!
	if err := g.CheckPoint(500, 500, windows); err != nil {
		t.Fatalf("point inside firefox above Antigravity should be allowed: %v", err)
	}
	// Exposed Antigravity area at (1250, 200) -> blocked!
	if err := g.CheckPoint(1250, 200, windows); err == nil {
		t.Fatalf("point inside exposed Antigravity must be blocked")
	}
	// Protected Helper (stack 12) at (1400, 150) -> blocked!
	if err := g.CheckPoint(1400, 150, windows); err == nil {
		t.Fatalf("point inside protected helper must be blocked")
	}
	if err := g.CheckKeyboard(&windows[1]); err == nil {
		t.Fatalf("keyboard input while Antigravity is focused must be blocked")
	}
	if err := g.CheckKeyboard(&windows[0]); err != nil {
		t.Fatalf("keyboard input while Firefox is focused should be allowed: %v", err)
	}
}

func TestAllowSelfControlEnvFlag(t *testing.T) {
	agy := types.WindowInfo{ID: "agy", Title: "Antigravity", AppID: "antigravity", PID: 999999, X: 0, Y: 0, Width: 800, Height: 600}

	t.Setenv("AGY_ALLOW_SELF_CONTROL", "")
	if !NewGuard().IsProtectedWindow(agy) {
		t.Fatalf("default guard must protect Antigravity")
	}

	t.Setenv("AGY_ALLOW_SELF_CONTROL", "1")
	if NewGuard().IsProtectedWindow(agy) {
		t.Fatalf("AGY_ALLOW_SELF_CONTROL=1 should allow targeting Antigravity")
	}
}
