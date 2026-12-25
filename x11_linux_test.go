//go:build linux && !android && (amd64 || arm64)

package gpusurface

import (
	"slices"
	"testing"
)

func TestBuildDMABufImageAttribsNV12WithModifier(t *testing.T) {
	d := DMABuf{
		Fourcc:   FourccNV12,
		Modifier: 0x0100000000000002,
		Width:    1920,
		Height:   1080,
		Planes:   2,
		FDs:      [4]int32{11, 12},
		Offsets:  [4]uint32{0, 2073600},
		Pitches:  [4]uint32{1920, 1920},
	}
	got := buildDMABufImageAttribs(&d, true)
	want := []int32{
		eglWidth, 1920,
		eglHeight, 1080,
		eglLinuxDRMFourccExt, int32(FourccNV12),
		eglDMABufPlane0FDExt, 11,
		eglDMABufPlane0OffsetExt, 0,
		eglDMABufPlane0PitchExt, 1920,
		eglDMABufPlane0ModLoExt, 0x00000002,
		eglDMABufPlane0ModHiExt, 0x01000000,
		eglDMABufPlane1FDExt, 12,
		eglDMABufPlane1OffsetExt, 2073600,
		eglDMABufPlane1PitchExt, 1920,
		eglDMABufPlane1ModLoExt, 0x00000002,
		eglDMABufPlane1ModHiExt, 0x01000000,
		eglYUVColorSpaceHintExt, eglITURec709Ext,
		eglSampleRangeHintExt, eglYUVNarrowRangeExt,
		eglYUVChromaHSitingExt, eglYUVChromaSiting0Ext,
		eglYUVChromaVSitingExt, eglYUVChromaSiting0Ext,
		eglNone,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("attribs mismatch\ngot:  %v\nwant: %v", got, want)
	}
}

func TestBuildDMABufImageAttribsXRGBWithoutModifier(t *testing.T) {
	d := DMABuf{
		Fourcc:   FourccXRGB8888,
		Modifier: modifierInvalid,
		Width:    1280,
		Height:   720,
		Planes:   1,
		FDs:      [4]int32{7},
		Offsets:  [4]uint32{0},
		Pitches:  [4]uint32{5120},
	}
	got := buildDMABufImageAttribs(&d, true)
	want := []int32{
		eglWidth, 1280,
		eglHeight, 720,
		eglLinuxDRMFourccExt, int32(FourccXRGB8888),
		eglDMABufPlane0FDExt, 7,
		eglDMABufPlane0OffsetExt, 0,
		eglDMABufPlane0PitchExt, 5120,
		eglNone,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("attribs mismatch\ngot:  %v\nwant: %v", got, want)
	}
}

func TestHasExtension(t *testing.T) {
	exts := "EGL_KHR_image EGL_EXT_image_dma_buf_import EGL_EXT_image_dma_buf_import_modifiers"
	if !hasExtension(exts, "EGL_EXT_image_dma_buf_import") {
		t.Fatal("expected exact extension match")
	}
	if hasExtension(exts, "EGL_EXT_image_dma_buf") {
		t.Fatal("unexpected prefix match")
	}
	if hasExtension("", "EGL_EXT_image_dma_buf_import") {
		t.Fatal("unexpected empty string match")
	}
}

func TestX11SurfaceModifierAccepts(t *testing.T) {
	x := &x11Surface{
		modifiers: map[uint32][]uint64{
			FourccNV12: {0, 0x0100000000000002},
		},
	}
	if !x.SupportsDMABufFormat(FourccNV12) {
		t.Fatal("expected NV12 supported")
	}
	if x.SupportsDMABufFormat(FourccP010) {
		t.Fatal("did not expect P010 supported")
	}
	if !x.takesDMABuf(FourccNV12, 0x0100000000000002) {
		t.Fatal("expected exact modifier accepted")
	}
	if !x.takesDMABuf(FourccNV12, modifierInvalid) {
		t.Fatal("expected implicit modifier accepted")
	}
	if x.takesDMABuf(FourccNV12, 0xdeadbeef) {
		t.Fatal("did not expect unsupported modifier accepted")
	}
}

func TestX11CalcRectTopInset(t *testing.T) {
	x := &x11Surface{topInset: 40}
	cx, cy, cw, ch := x.calcRect(Native{AreaX: 0, AreaY: 0, AreaW: 1280, AreaH: 720, Scale: 2})
	if cx != 0 || cy != 80 || cw != 2560 || ch != 1360 {
		t.Fatalf("got (%d,%d %dx%d), want (0,80 2560x1360)", cx, cy, cw, ch)
	}
}
