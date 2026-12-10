package coords

import (
	"fmt"
	"math"

	"agy-computer-use/internal/types"
)

const GridMax = 1000.0

// Mapper converts between normalized [0..1000] target coordinates, desktop logical
// coordinates, portal pointer stream coordinates, and PipeWire frame buffer pixels.
type Mapper struct {
	Monitor      types.MonitorInfo
	TargetBounds types.Rect // logical desktop bounds of active target (monitor or window)
	PortalWidth  int        // pointer coordinate space reported by RemoteDesktop.Start (logical on KDE)
	PortalHeight int
	StreamWidth  int // capture frame buffer pixel width (physical PipeWire pixels)
	StreamHeight int
}

type MappedPoint struct {
	LogicalX int
	LogicalY int
	StreamX  float64 // pointer coordinate in portal stream space
	StreamY  float64
	NormX    float64
	NormY    float64
}

func (m Mapper) Validate() error {
	if m.TargetBounds.Empty() {
		return fmt.Errorf("target bounds are empty")
	}
	if m.Monitor.Width <= 0 || m.Monitor.Height <= 0 {
		return fmt.Errorf("monitor bounds are empty")
	}
	return nil
}

// NormalizedToPoint maps canonical [0..1000] coordinates inside TargetBounds to
// logical desktop pixels and exact floating-point portal pointer coordinates.
func (m Mapper) NormalizedToPoint(nx, ny float64) (MappedPoint, error) {
	if err := m.Validate(); err != nil {
		return MappedPoint{}, err
	}
	if math.IsNaN(nx) || math.IsNaN(ny) || nx < 0 || nx > GridMax || ny < 0 || ny > GridMax {
		return MappedPoint{}, fmt.Errorf("coordinates (%.2f, %.2f) out of range [0, %.0f]", nx, ny, GridMax)
	}

	// Map [0..1000] cleanly onto [0..W-1] so 0 hits first pixel and 1000 hits last pixel.
	fx := (nx / GridMax) * float64(m.TargetBounds.Width-1)
	fy := (ny / GridMax) * float64(m.TargetBounds.Height-1)

	logicalX := m.TargetBounds.X + int(math.Round(fx))
	logicalY := m.TargetBounds.Y + int(math.Round(fy))

	// Pointer injection uses portal stream space (logical monitor dimensions on KDE Plasma 6),
	// NOT physical PipeWire buffer dimensions, preventing fractional-scaling click drift.
	pw := m.PortalWidth
	ph := m.PortalHeight
	if pw <= 0 {
		pw = m.Monitor.Width
	}
	if ph <= 0 {
		ph = m.Monitor.Height
	}

	relX := (float64(m.TargetBounds.X) + fx - float64(m.Monitor.X)) / float64(m.Monitor.Width)
	relY := (float64(m.TargetBounds.Y) + fy - float64(m.Monitor.Y)) / float64(m.Monitor.Height)
	relX = clamp(relX, 0, 1)
	relY = clamp(relY, 0, 1)

	return MappedPoint{
		LogicalX: logicalX,
		LogicalY: logicalY,
		StreamX:  relX * float64(pw),
		StreamY:  relY * float64(ph),
		NormX:    nx,
		NormY:    ny,
	}, nil
}

// LogicalRectToStreamRect projects a logical desktop rect into the PipeWire/capture
// stream pixel space for the active monitor.
func (m Mapper) LogicalRectToStreamRect(r types.Rect) types.Rect {
	sw := m.StreamWidth
	sh := m.StreamHeight
	if sw <= 0 {
		sw = m.Monitor.Width
	}
	if sh <= 0 {
		sh = m.Monitor.Height
	}
	if m.Monitor.Width <= 0 || m.Monitor.Height <= 0 || r.Empty() {
		return types.Rect{}
	}

	scaleX := float64(sw) / float64(m.Monitor.Width)
	scaleY := float64(sh) / float64(m.Monitor.Height)

	x1 := int(math.Floor(float64(r.X-m.Monitor.X) * scaleX))
	y1 := int(math.Floor(float64(r.Y-m.Monitor.Y) * scaleY))
	x2 := int(math.Ceil(float64(r.X+r.Width-m.Monitor.X) * scaleX))
	y2 := int(math.Ceil(float64(r.Y+r.Height-m.Monitor.Y) * scaleY))

	streamBounds := types.Rect{X: 0, Y: 0, Width: sw, Height: sh}
	return streamBounds.Intersect(types.Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1})
}

// TargetCropInStream returns the target's pixel rect inside the full monitor stream.
func (m Mapper) TargetCropInStream() types.Rect {
	return m.LogicalRectToStreamRect(m.TargetBounds)
}

// SubRegionInPixels converts a normalized [0..1000] sub-region into pixel coordinates
// inside a cropped image of size (imgW, imgH).
func SubRegionInPixels(nx, ny, nw, nh float64, imgW, imgH int) (types.Rect, error) {
	if nw <= 0 || nh <= 0 {
		return types.Rect{}, fmt.Errorf("zoom region width/height must be > 0")
	}
	if nx < 0 || ny < 0 || nx >= GridMax || ny >= GridMax {
		return types.Rect{}, fmt.Errorf("zoom region origin out of bounds [0, %.0f)", GridMax)
	}
	nx2 := min(nx+nw, GridMax)
	ny2 := min(ny+nh, GridMax)

	x1 := int(math.Floor((nx / GridMax) * float64(imgW)))
	y1 := int(math.Floor((ny / GridMax) * float64(imgH)))
	x2 := int(math.Ceil((nx2 / GridMax) * float64(imgW)))
	y2 := int(math.Ceil((ny2 / GridMax) * float64(imgH)))

	if x2 <= x1 {
		x2 = min(x1+1, imgW)
	}
	if y2 <= y1 {
		y2 = min(y1+1, imgH)
	}
	return types.Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1}, nil
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
