package gpusurface

import "math"

// Viewport scales the fitted video about its centre, then translates it in
// physical drawable pixels (positive right/down). Zero selects fit-to-window.
type Viewport struct {
	NativePixels            bool
	Scale, OffsetX, OffsetY float64
	// Cursor is the tip of a GPU-drawn pointer in source pixels. A zero
	// CursorSize hides it. Its size in drawable pixels is independent of zoom.
	CursorX, CursorY, CursorSize float64
}

func (v Viewport) valid() bool {
	for _, x := range [...]float64{v.OffsetX, v.OffsetY, v.CursorX, v.CursorY} {
		if !(math.Abs(x) <= 1<<24) {
			return false
		}
	}
	return (v.Scale == 0 || v.Scale >= 1.0/1024 && v.Scale <= 1024) && v.CursorSize >= 0 && v.CursorSize <= 4096
}

func (v Viewport) scale() float64 {
	if v.Scale == 0 {
		return 1
	}
	return v.Scale
}

// ZoomAt keeps the source point under the gesture anchor stationary.
func (v Viewport) ZoomAt(scale, x, y float64, dw, dh int) Viewport {
	factor := scale / v.scale()
	v.OffsetX += (1 - factor) * (x - float64(dw)/2 - v.OffsetX)
	v.OffsetY += (1 - factor) * (y - float64(dh)/2 - v.OffsetY)
	v.Scale = scale
	return v
}

// Bounds returns the unclipped destination rectangle. NativePixels uses
// exact pixel dimensions, avoiding rounding from the fitted aspect ratio.
func (v Viewport) Bounds(fw, fh, dw, dh int) (x, y, w, h float64) {
	left, top, width, height := FitRect(fw, fh, dw, dh)
	if v.NativePixels {
		width, height = fw, fh
		left, top = (dw-width)/2, (dh-height)/2
	}
	w, h = float64(width)*v.scale(), float64(height)*v.scale()
	x = float64(left)*v.scale() + (1-v.scale())*float64(dw)/2 + v.OffsetX
	y = float64(top)*v.scale() + (1-v.scale())*float64(dh)/2 + v.OffsetY
	return
}

// SourcePoint excludes letterbox bars and points outside the drawable.
func (v Viewport) SourcePoint(px, py float64, fw, fh, dw, dh int) (float64, float64, bool) {
	x, y, w, h := v.Bounds(fw, fh, dw, dh)
	if fw <= 0 || fh <= 0 || !(px >= 0 && px < float64(dw) && py >= 0 && py < float64(dh) && px >= x && px < x+w && py >= y && py < y+h) {
		return 0, 0, false
	}
	return (px - x) * float64(fw) / w, (py - y) * float64(fh) / h, true
}

func (v Viewport) uniforms(fw, fh, dw, dh int) (fit, cursor [4]float32, bars bool) {
	x, y, w, h := v.Bounds(fw, fh, dw, dh)
	dx, dy := float64(dw), float64(dh)
	fit = [4]float32{float32(w / dx), float32(h / dy), float32((2*x+w)/dx - 1), float32(1 - (2*y+h)/dy)}
	if v.CursorSize > 0 {
		cursor = [4]float32{float32(v.CursorX / float64(fw)), float32(v.CursorY / float64(fh)), float32(w / v.CursorSize), float32(h / v.CursorSize)}
	}
	return fit, cursor, x > 0 || y > 0 || x+w < dx || y+h < dy
}
