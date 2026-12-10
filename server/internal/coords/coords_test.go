package coords

import (
	"math"
	"testing"

	"agy-computer-use/internal/types"
)

func TestMapperMonitorAndHiDPI(t *testing.T) {
	// KDE Plasma 6 fractional scaling (1.25x): logical 2048x1152, portal 2048x1152,
	// physical PipeWire buffer 2560x1440, targeting right-half Firefox window.
	m := Mapper{
		Monitor:      types.MonitorInfo{ID: "DP-6", X: 0, Y: 0, Width: 2048, Height: 1152, Scale: 1.25},
		TargetBounds: types.Rect{X: 1024, Y: 0, Width: 1024, Height: 1112},
		PortalWidth:  2048,
		PortalHeight: 1152,
		StreamWidth:  2560,
		StreamHeight: 1440,
	}

	pt, err := m.NormalizedToPoint(210, 748)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pt.LogicalX != 1239 || pt.LogicalY != 831 {
		t.Fatalf("logical got (%d,%d), want (1239,831)", pt.LogicalX, pt.LogicalY)
	}
	// Pointer stream coords must stay in portal logical space (1239, 831), NOT scaled by 1.25!
	if math.Abs(pt.StreamX-1239.0) > 1.0 || math.Abs(pt.StreamY-831.0) > 1.0 {
		t.Fatalf("portal pointer got (%.1f,%.1f), want ~(1239,831)", pt.StreamX, pt.StreamY)
	}

	// Meanwhile frame crop must project to physical PipeWire pixels (1280..2560, 0..1390).
	crop := m.TargetCropInStream()
	if crop.X != 1280 || crop.Width != 1280 || crop.Height != 1390 {
		t.Fatalf("pipewire crop got %+v, want X=1280 W=1280 H=1390", crop)
	}
}

func TestMapperWindowTarget(t *testing.T) {
	m := Mapper{
		Monitor:      types.MonitorInfo{ID: "DP-1", X: 0, Y: 0, Width: 2560, Height: 1440, Scale: 1.0},
		TargetBounds: types.Rect{X: 300, Y: 200, Width: 1000, Height: 800},
		StreamWidth:  2560,
		StreamHeight: 1440,
	}

	pt, err := m.NormalizedToPoint(250, 500)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pt.LogicalX != 550 || pt.LogicalY != 600 {
		t.Fatalf("window point got (%d,%d), want (550,600)", pt.LogicalX, pt.LogicalY)
	}

	if _, err := m.NormalizedToPoint(-1, 500); err == nil {
		t.Fatalf("expected out-of-range error")
	}
	if _, err := m.NormalizedToPoint(1001, 500); err == nil {
		t.Fatalf("expected out-of-range error")
	}
}
