package gpusurface

import (
	"math"
	"testing"
)

func TestViewportMapping(t *testing.T) {
	var v Viewport
	if _, _, ok := v.SourcePoint(400, 100, 1600, 900, 800, 800); ok {
		t.Fatal("letterbox accepted")
	}
	x, y, ok := v.SourcePoint(200, 300, 1600, 900, 800, 800)
	if !ok || x != 400 || y != 250 {
		t.Fatalf("point %v %v %v", x, y, ok)
	}
	zoom := v.ZoomAt(2, 200, 300, 800, 800)
	a, b, ok := zoom.SourcePoint(200, 300, 1600, 900, 800, 800)
	if !ok || a != x || b != y {
		t.Fatal("anchor moved", a, b)
	}
	if _, _, ok := zoom.SourcePoint(-1, 200, 1600, 900, 800, 800); ok {
		t.Fatal("offscreen accepted")
	}
	v.NativePixels = true
	l, top, w, h := v.Bounds(1600, 900, 800, 800)
	if l != -400 || top != -50 || w != 1600 || h != 900 {
		t.Fatal(l, top, w, h)
	}
	for _, bad := range []Viewport{{Scale: -1}, {Scale: math.NaN()}, {OffsetX: math.Inf(1)}, {CursorSize: -1}} {
		if bad.valid() {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestMobileViewportClipAndPointer(t *testing.T) {
	v := Viewport{Scale: 2, OffsetX: 10, OffsetY: 5, CursorX: 50, CursorY: 25, CursorSize: 20}
	fit, cursor, bars := v.uniforms(100, 50, 100, 100)
	if fit != [4]float32{2, 1, 0.2, -0.1} || cursor != [4]float32{0.5, 0.5, 10, 5} || !bars {
		t.Fatal(fit, cursor, bars)
	}
	c, n := iosFixture()
	c.viewport = v
	if err := c.present(1, iosPixelBuffer, iosTestClock()); err != nil {
		t.Fatal(err)
	}
	if [4]float32(n.lastUniforms[0:4]) != fit || [4]float32(n.lastUniforms[20:]) != cursor {
		t.Fatal(n.lastUniforms)
	}
	core, backend := androidTestCore(t)
	if err := core.attach(1); err != nil {
		t.Fatal(err)
	}
	core.viewport = v
	var got [3]int64
	cb := func(tag, start, at int64) { got = [3]int64{tag, start, at} }
	core.onDisplayed.Store(&cb)
	if err := core.presentTagged(HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}, 42, func() int64 { return 55 }); err != nil {
		t.Fatal(err)
	}
	if backend.frame.viewport != v || backend.frame.displayed == nil {
		t.Fatal("lost viewport or completion")
	}
	(*backend.frame.displayed)(100)
	if got != [3]int64{42, 55, 100} {
		t.Fatal(got)
	}
}

func TestAndroidColorMatchesMetal(t *testing.T) {
	for _, tc := range []struct{ android, ios int }{{601, 1}, {709, 2}} {
		for _, full := range []bool{false, true} {
			format := iosNV12
			if full {
				format = iosNV12Full
			}
			u, err := iosFrameUniforms(iosTestNV12(format, tc.ios), iosTarget{width: 64, height: 36})
			if err != nil {
				t.Fatal(err)
			}
			levels, m := androidYUV(tc.android, full)
			if levels != [4]float32(u[4:8]) || m != [4]float32{u[10], u[13], u[14], u[17]} {
				t.Fatal(levels, m, u)
			}
		}
	}
}
