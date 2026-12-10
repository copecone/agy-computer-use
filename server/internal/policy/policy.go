package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agy-computer-use/internal/types"
)

const borderSafetyMarginPx = 2

// Guard enforces self-exclusion so the agent can neither see nor control
// Antigravity (or any user-configured protected application).
type Guard struct {
	protectedPIDs map[int]struct{}
	denylist      []string
}

// NewGuard discovers Antigravity ancestor/sibling PIDs automatically and merges
// the default denylist with AGY_PROTECTED_APPS (comma-separated).
// Set AGY_ALLOW_SELF_CONTROL=1 in the server environment to disable Antigravity
// self-exclusion (not recommended when browsing untrusted content).
func NewGuard() *Guard {
	allowSelf := strings.EqualFold(strings.TrimSpace(os.Getenv("AGY_ALLOW_SELF_CONTROL")), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("AGY_ALLOW_SELF_CONTROL")), "true")

	g := &Guard{
		protectedPIDs: make(map[int]struct{}),
		denylist:      []string{"agy-cu-native"},
	}
	if allowSelf {
		fmt.Fprintln(os.Stderr, "[agy-cu-server] WARNING: AGY_ALLOW_SELF_CONTROL enabled; Antigravity self-exclusion is disabled")
	} else {
		g.denylist = append(g.denylist, "antigravity")
	}

	if extra := strings.TrimSpace(os.Getenv("AGY_PROTECTED_APPS")); extra != "" {
		for _, item := range strings.Split(extra, ",") {
			item = strings.ToLower(strings.TrimSpace(item))
			if item != "" {
				g.denylist = append(g.denylist, item)
			}
		}
	}

	if !allowSelf {
		g.discoverAncestorPIDs(os.Getpid())
	}
	return g
}

// NewGuardForTest creates a guard with explicit PIDs and app substrings.
func NewGuardForTest(pids []int, denylist []string) *Guard {
	g := &Guard{
		protectedPIDs: make(map[int]struct{}, len(pids)),
		denylist:      make([]string, 0, len(denylist)),
	}
	for _, p := range pids {
		g.protectedPIDs[p] = struct{}{}
	}
	for _, d := range denylist {
		g.denylist = append(g.denylist, strings.ToLower(d))
	}
	return g
}

func (g *Guard) discoverAncestorPIDs(startPID int) {
	pid := startPID
	seen := make(map[int]struct{})
	for pid > 1 {
		if _, ok := seen[pid]; ok {
			break
		}
		seen[pid] = struct{}{}

		comm := strings.ToLower(readProcName(pid))
		exe := strings.ToLower(readProcExe(pid))
		if g.matchesDenylist(comm) || g.matchesDenylist(exe) {
			g.protectedPIDs[pid] = struct{}{}
		}

		ppid := readProcPPID(pid)
		if ppid <= 1 || ppid == pid {
			break
		}
		pid = ppid
	}
}

func (g *Guard) matchesDenylist(s string) bool {
	if s == "" {
		return false
	}
	ls := strings.ToLower(s)
	for _, d := range g.denylist {
		if d != "" && strings.Contains(ls, d) {
			return true
		}
	}
	return false
}

// IsProtectedWindow returns true if the window belongs to Antigravity or a protected app.
func (g *Guard) IsProtectedWindow(w types.WindowInfo) bool {
	if w.PID > 0 {
		if _, ok := g.protectedPIDs[w.PID]; ok {
			return true
		}
		// Check live process exe/comm when available (catches Electron helper/renderer windows).
		if g.matchesDenylist(readProcName(w.PID)) || g.matchesDenylist(readProcExe(w.PID)) {
			return true
		}
	}
	// Match strictly on app identity (PID, executable, AppID) rather than window
	// title so browsers/file managers visiting an "antigravity" page or folder are not blocked.
	if g.matchesDenylist(w.AppID) {
		return true
	}
	return false
}

// FilterWindows splits windows into agent-visible windows and protected windows.
func (g *Guard) FilterWindows(all []types.WindowInfo) (allowed []types.WindowInfo, protected []types.WindowInfo) {
	for _, w := range all {
		if g.IsProtectedWindow(w) {
			protected = append(protected, w)
		} else {
			allowed = append(allowed, w)
		}
	}
	return allowed, protected
}

// MaskRegion describes a protected window rectangle to black out, along with
// rectangles of allowed windows stacked strictly above it that should remain visible.
type MaskRegion struct {
	Rect         types.Rect
	ExcludeAbove []types.Rect
}

// CheckPoint rejects any pointer action whose topmost visible window at (x, y)
// is a protected Antigravity window. If an allowed window is stacked strictly
// above a protected window at (x, y), the click targets the allowed window and
// is permitted.
func (g *Guard) CheckPoint(logicalX, logicalY int, allWindows []types.WindowInfo) error {
	topProtectedOrder := -1
	topAllowedOrder := -1
	hasProtectedHit := false

	for _, w := range allWindows {
		if w.Minimized || w.Bounds().Empty() {
			continue
		}
		if g.IsProtectedWindow(w) {
			if w.Bounds().ContainsMargin(logicalX, logicalY, borderSafetyMarginPx) {
				hasProtectedHit = true
				if w.StackOrder > topProtectedOrder {
					topProtectedOrder = w.StackOrder
				}
			}
		} else {
			if w.Bounds().Contains(logicalX, logicalY) {
				if w.StackOrder > topAllowedOrder {
					topAllowedOrder = w.StackOrder
				}
			}
		}
	}

	if !hasProtectedHit {
		return nil
	}
	// Only permit if stacking order is known (>0) and an allowed window sits strictly above.
	if topAllowedOrder > 0 && topProtectedOrder > 0 && topAllowedOrder > topProtectedOrder {
		return nil
	}
	return fmt.Errorf("blocked: target coordinate (%d, %d) overlaps protected Antigravity window", logicalX, logicalY)
}

// CheckKeyboard rejects keyboard input whenever a protected window holds focus.
func (g *Guard) CheckKeyboard(focused *types.WindowInfo) error {
	if focused != nil && g.IsProtectedWindow(*focused) {
		return fmt.Errorf("blocked: protected Antigravity window currently holds keyboard focus")
	}
	return nil
}

// MaskRegions builds Z-order-aware blackout mask regions from all desktop windows.
func (g *Guard) MaskRegions(allWindows []types.WindowInfo) []MaskRegion {
	allowed, protected := g.FilterWindows(allWindows)
	regions := make([]MaskRegion, 0, len(protected))
	for _, p := range protected {
		if p.Minimized || p.Bounds().Empty() {
			continue
		}
		mr := MaskRegion{Rect: p.Bounds()}
		if p.StackOrder > 0 {
			for _, a := range allowed {
				if a.Minimized || a.Bounds().Empty() {
					continue
				}
				if a.StackOrder > p.StackOrder {
					if ov := p.Bounds().Intersect(a.Bounds()); !ov.Empty() {
						mr.ExcludeAbove = append(mr.ExcludeAbove, ov)
					}
				}
			}
		}
		regions = append(regions, mr)
	}
	return regions
}

func readProcName(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readProcExe(pid int) string {
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return ""
	}
	return filepath.Base(target) + " " + target
}

func readProcPPID(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	// /proc/<pid>/stat format: "<pid> (<comm>) <state> <ppid> ..."
	s := string(b)
	idx := strings.LastIndexByte(s, ')')
	if idx < 0 || idx+2 >= len(s) {
		return 0
	}
	fields := strings.Fields(s[idx+2:])
	if len(fields) < 2 {
		return 0
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0
	}
	return ppid
}
