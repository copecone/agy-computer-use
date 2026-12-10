package vision

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"

	"agy-computer-use/internal/coords"
	"agy-computer-use/internal/policy"
	"agy-computer-use/internal/types"
)

const (
	DefaultMaxWidth = 1280
	DefaultQuality  = 85
)

type RenderOptions struct {
	MaxWidth       int
	Quality        int
	ProtectedMasks []policy.MaskRegion // Z-order-aware protected regions in logical desktop coords
	CursorNormX    *float64            // optional cursor reticle in [0..1000] target space
	CursorNormY    *float64
}

type EncodedImage struct {
	JPEG   []byte
	Width  int
	Height int
}

// FrameToRGBA wraps a raw RGBA8 buffer into an *image.RGBA copy/view.
func FrameToRGBA(f types.Frame) (*image.RGBA, error) {
	if f.Meta.Width <= 0 || f.Meta.Height <= 0 {
		return nil, fmt.Errorf("invalid frame dimensions %dx%d", f.Meta.Width, f.Meta.Height)
	}
	stride := f.Meta.Stride
	if stride <= 0 {
		stride = f.Meta.Width * 4
	}
	need := stride * f.Meta.Height
	if len(f.Data) < need {
		return nil, fmt.Errorf("frame buffer too small: got %d, need %d", len(f.Data), need)
	}
	img := &image.RGBA{
		Pix:    make([]byte, need),
		Stride: stride,
		Rect:   image.Rect(0, 0, f.Meta.Width, f.Meta.Height),
	}
	copy(img.Pix, f.Data[:need])
	return img, nil
}

// RenderTarget crops the frame to the active target (monitor or window), masks
// any overlapping protected windows, downscales to MaxWidth, optionally draws a
// click/cursor landing reticle, and encodes as JPEG.
func RenderTarget(frame types.Frame, mapper coords.Mapper, opts RenderOptions) (EncodedImage, error) {
	rgba, err := FrameToRGBA(frame)
	if err != nil {
		return EncodedImage{}, err
	}

	// Mask protected windows in stream coordinates BEFORE cropping so partial overlaps are exact.
	applyPrivacyMasks(rgba, mapper, opts.ProtectedMasks)

	crop := mapper.TargetCropInStream()
	if crop.Empty() {
		crop = types.Rect{X: 0, Y: 0, Width: frame.Meta.Width, Height: frame.Meta.Height}
	}
	cropped := cropRGBA(rgba, crop)

	maxW := opts.MaxWidth
	if maxW <= 0 {
		maxW = DefaultMaxWidth
	}
	out := cropped
	if cropped.Bounds().Dx() > maxW {
		scale := float64(maxW) / float64(cropped.Bounds().Dx())
		newH := max(1, int(math.Round(float64(cropped.Bounds().Dy())*scale)))
		out = resizeBilinear(cropped, maxW, newH)
	}

	if opts.CursorNormX != nil && opts.CursorNormY != nil {
		cx := int(math.Round((*opts.CursorNormX / coords.GridMax) * float64(out.Bounds().Dx()-1)))
		cy := int(math.Round((*opts.CursorNormY / coords.GridMax) * float64(out.Bounds().Dy()-1)))
		drawReticle(out, cx, cy)
	}

	return encodeJPEG(out, opts.Quality)
}

// RenderZoom crops a sub-region (in [0..1000] target space) at full native capture
// resolution, upscales small regions for crisp inspection, and overlays a subtle
// 4x4 precision grid so the agent can pinpoint tiny controls accurately.
func RenderZoom(frame types.Frame, mapper coords.Mapper, nx, ny, nw, nh float64, opts RenderOptions) (EncodedImage, error) {
	rgba, err := FrameToRGBA(frame)
	if err != nil {
		return EncodedImage{}, err
	}

	applyPrivacyMasks(rgba, mapper, opts.ProtectedMasks)

	targetCrop := mapper.TargetCropInStream()
	if targetCrop.Empty() {
		targetCrop = types.Rect{X: 0, Y: 0, Width: frame.Meta.Width, Height: frame.Meta.Height}
	}
	targetImg := cropRGBA(rgba, targetCrop)

	subPx, err := coords.SubRegionInPixels(nx, ny, nw, nh, targetImg.Bounds().Dx(), targetImg.Bounds().Dy())
	if err != nil {
		return EncodedImage{}, err
	}
	zoomed := cropRGBA(targetImg, subPx)

	// Ensure tiny crops are magnified up to at least 640px wide (capped at 4x / 1280px).
	w, h := zoomed.Bounds().Dx(), zoomed.Bounds().Dy()
	targetW := w
	if targetW < 640 {
		targetW = min(640, w*4)
	}
	if targetW > DefaultMaxWidth {
		targetW = DefaultMaxWidth
	}
	if targetW != w {
		scale := float64(targetW) / float64(w)
		zoomed = resizeBilinear(zoomed, targetW, max(1, int(math.Round(float64(h)*scale))))
	}

	drawPrecisionGrid(zoomed)
	return encodeJPEG(zoomed, opts.Quality)
}

func encodeJPEG(img image.Image, quality int) (EncodedImage, error) {
	if quality <= 0 || quality > 100 {
		quality = DefaultQuality
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return EncodedImage{}, err
	}
	b := img.Bounds()
	return EncodedImage{
		JPEG:   buf.Bytes(),
		Width:  b.Dx(),
		Height: b.Dy(),
	}, nil
}

func cropRGBA(src *image.RGBA, r types.Rect) *image.RGBA {
	sb := src.Bounds()
	x0 := max(sb.Min.X, r.X)
	y0 := max(sb.Min.Y, r.Y)
	x1 := min(sb.Max.X, r.X+r.Width)
	y1 := min(sb.Max.Y, r.Y+r.Height)
	if x1 <= x0 || y1 <= y0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	w, h := x1-x0, y1-y0
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcOff := (y0+y)*src.Stride + x0*4
		dstOff := y * dst.Stride
		copy(dst.Pix[dstOff:dstOff+w*4], src.Pix[srcOff:srcOff+w*4])
	}
	return dst
}

func applyPrivacyMasks(img *image.RGBA, mapper coords.Mapper, masks []policy.MaskRegion) {
	for _, m := range masks {
		sr := mapper.LogicalRectToStreamRect(m.Rect)
		if sr.Empty() {
			continue
		}
		excl := make([]types.Rect, 0, len(m.ExcludeAbove))
		for _, er := range m.ExcludeAbove {
			if ser := mapper.LogicalRectToStreamRect(er); !ser.Empty() {
				excl = append(excl, ser)
			}
		}
		paintPrivacyMask(img, sr, excl)
	}
}

// paintPrivacyMask replaces exposed pixels of protected Antigravity windows with
// an opaque hatched mask while leaving allowed windows stacked above them intact.
func paintPrivacyMask(img *image.RGBA, r types.Rect, excludeAbove []types.Rect) {
	b := img.Bounds()
	x0 := max(b.Min.X, r.X)
	y0 := max(b.Min.Y, r.Y)
	x1 := min(b.Max.X, r.X+r.Width)
	y1 := min(b.Max.Y, r.Y+r.Height)
	for y := y0; y < y1; y++ {
		row := y * img.Stride
		for x := x0; x < x1; x++ {
			covered := false
			for _, ex := range excludeAbove {
				if ex.Contains(x, y) {
					covered = true
					break
				}
			}
			if covered {
				continue
			}
			off := row + x*4
			if ((x + y) / 12) % 2 == 0 {
				img.Pix[off] = 15
				img.Pix[off+1] = 19
				img.Pix[off+2] = 28
			} else {
				img.Pix[off] = 22
				img.Pix[off+1] = 28
				img.Pix[off+2] = 40
			}
			img.Pix[off+3] = 255
		}
	}
}

func drawReticle(img *image.RGBA, cx, cy int) {
	b := img.Bounds()
	ring := color.RGBA{R: 56, G: 232, B: 255, A: 255}
	dark := color.RGBA{R: 10, G: 14, B: 20, A: 255}
	set := func(x, y int, c color.RGBA) {
		if x >= b.Min.X && x < b.Max.X && y >= b.Min.Y && y < b.Max.Y {
			img.SetRGBA(x, y, c)
		}
	}
	// Outer ring + high-contrast crosshair.
	for deg := 0; deg < 360; deg += 5 {
		rad := float64(deg) * math.Pi / 180.0
		dx := int(math.Round(math.Cos(rad) * 11))
		dy := int(math.Round(math.Sin(rad) * 11))
		set(cx+dx, cy+dy, dark)
		dx2 := int(math.Round(math.Cos(rad) * 10))
		dy2 := int(math.Round(math.Sin(rad) * 10))
		set(cx+dx2, cy+dy2, ring)
	}
	for d := -16; d <= 16; d++ {
		if d > -5 && d < 5 {
			continue
		}
		set(cx+d, cy, ring)
		set(cx+d, cy+1, dark)
		set(cx, cy+d, ring)
		set(cx+1, cy+d, dark)
	}
	set(cx, cy, color.RGBA{R: 255, G: 70, B: 90, A: 255})
}

func drawPrecisionGrid(img *image.RGBA) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	// Subtle 4x4 translucent cyan guide lines (25%, 50%, 75%).
	for i := 1; i <= 3; i++ {
		gx := (w * i) / 4
		for y := 0; y < h; y++ {
			blendPixel(img, gx, y, 56, 232, 255, 0.35)
		}
		gy := (h * i) / 4
		for x := 0; x < w; x++ {
			blendPixel(img, x, gy, 56, 232, 255, 0.35)
		}
	}
}

func blendPixel(img *image.RGBA, x, y int, r, g, b uint8, alpha float64) {
	if !image.Pt(x, y).In(img.Bounds()) {
		return
	}
	off := img.PixOffset(x, y)
	inv := 1.0 - alpha
	img.Pix[off] = uint8(float64(img.Pix[off])*inv + float64(r)*alpha)
	img.Pix[off+1] = uint8(float64(img.Pix[off+1])*inv + float64(g)*alpha)
	img.Pix[off+2] = uint8(float64(img.Pix[off+2])*inv + float64(b)*alpha)
}

func resizeBilinear(src *image.RGBA, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)

	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(math.Floor(sy))
		y1 := min(y0+1, srcH-1)
		wy := sy - float64(y0)
		wy0 := 1.0 - wy

		dstRow := y * dst.Stride
		row0 := y0 * src.Stride
		row1 := y1 * src.Stride

		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(math.Floor(sx))
			x1 := min(x0+1, srcW-1)
			wx := sx - float64(x0)
			wx0 := 1.0 - wx

			o00 := row0 + x0*4
			o10 := row0 + x1*4
			o01 := row1 + x0*4
			o11 := row1 + x1*4

			w00 := wx0 * wy0
			w10 := wx * wy0
			w01 := wx0 * wy
			w11 := wx * wy

			do := dstRow + x*4
			dst.Pix[do] = uint8(float64(src.Pix[o00])*w00 + float64(src.Pix[o10])*w10 + float64(src.Pix[o01])*w01 + float64(src.Pix[o11])*w11)
			dst.Pix[do+1] = uint8(float64(src.Pix[o00+1])*w00 + float64(src.Pix[o10+1])*w10 + float64(src.Pix[o01+1])*w01 + float64(src.Pix[o11+1])*w11)
			dst.Pix[do+2] = uint8(float64(src.Pix[o00+2])*w00 + float64(src.Pix[o10+2])*w10 + float64(src.Pix[o01+2])*w01 + float64(src.Pix[o11+2])*w11)
			dst.Pix[do+3] = 255
		}
	}
	return dst
}
