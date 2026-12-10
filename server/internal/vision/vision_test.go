package vision

import (
	"bytes"
	"image/jpeg"
	"testing"

	"agy-computer-use/internal/coords"
	"agy-computer-use/internal/policy"
	"agy-computer-use/internal/types"
)

func TestRenderTargetMasksProtectedRegion(t *testing.T) {
	w, h := 200, 100
	data := make([]byte, w*h*4)
	// Fill entire frame bright white.
	for i := 0; i < len(data); i += 4 {
		data[i] = 255
		data[i+1] = 255
		data[i+2] = 255
		data[i+3] = 255
	}
	frame := types.Frame{
		Meta: types.FrameMeta{Width: w, Height: h, Stride: w * 4, Format: "rgba8"},
		Data: data,
	}
	mapper := coords.Mapper{
		Monitor:      types.MonitorInfo{ID: "m1", X: 0, Y: 0, Width: w, Height: h, Scale: 1},
		TargetBounds: types.Rect{X: 0, Y: 0, Width: w, Height: h},
		StreamWidth:  w,
		StreamHeight: h,
	}
	enc, err := RenderTarget(frame, mapper, RenderOptions{
		MaxWidth:       200,
		Quality:        95,
		ProtectedMasks: []policy.MaskRegion{{Rect: types.Rect{X: 100, Y: 0, Width: 100, Height: 100}}},
	})
	if err != nil {
		t.Fatalf("RenderTarget failed: %v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(enc.JPEG))
	if err != nil {
		t.Fatalf("jpeg decode failed: %v", err)
	}
	// Left half should stay bright white; right half (Antigravity) must be dark masked.
	rL, gL, bL, _ := decoded.At(25, 50).RGBA()
	rR, gR, bR, _ := decoded.At(150, 50).RGBA()
	if rL < 60000 || gL < 60000 || bL < 60000 {
		t.Fatalf("left unprotected pixel should remain white, got (%d,%d,%d)", rL, gL, bL)
	}
	if rR > 15000 || gR > 15000 || bR > 15000 {
		t.Fatalf("right protected pixel must be masked dark, got (%d,%d,%d)", rR, gR, bR)
	}
}
