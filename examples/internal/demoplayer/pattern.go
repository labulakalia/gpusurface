// Package demoplayer supplies immutable reference images to gpusurface.
// CPU-generated test images deliberately exercise upload/import/display;
// they are not evidence of hardware decoding or zero CPU upload.
package demoplayer

import "fmt"

const Width, Height, Frames = 320, 180, 3

// Pattern returns RGBA color bars, a red top-left marker, a blue bottom-right
// marker and a white moving block. Every cached native frame is immutable.
func Pattern(w, h, phase int) ([]byte, error) {
	if w < 8 || h < 8 || w > 4096 || h > 4096 || phase < 0 || phase >= Frames {
		return nil, fmt.Errorf("invalid demo pattern %dx%d phase %d", w, h, phase)
	}
	colors := [8][3]byte{{255, 255, 255}, {255, 255, 0}, {0, 255, 255}, {0, 255, 0}, {255, 0, 255}, {255, 0, 0}, {0, 0, 255}, {0, 0, 0}}
	p := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := colors[x*8/w]
			if x < w/8 && y < h/4 {
				c = [3]byte{255, 0, 0}
			}
			if x >= w*7/8 && y >= h*3/4 {
				c = [3]byte{0, 0, 255}
			}
			if y >= h/2 && y < h*3/4 && x >= phase*w/Frames && x < (phase+1)*w/Frames {
				c = [3]byte{255, 255, 255}
			}
			i := (y*w + x) * 4
			p[i], p[i+1], p[i+2], p[i+3] = c[0], c[1], c[2], 255
		}
	}
	return p, nil
}
func bgra(rgba []byte) []byte {
	p := append([]byte(nil), rgba...)
	for i := 0; i < len(p); i += 4 {
		p[i], p[i+2] = p[i+2], p[i]
	}
	return p
}

// NV12 returns BT.709 limited-range reference data; used only by the Linux
// CPU picture-mode demo, whose backend requires an NV12 memory input.
func NV12(rgba []byte, w, h int) ([]byte, error) {
	if w < 1 || h < 1 || w > 4096 || h > 4096 || len(rgba) != w*h*4 {
		return nil, fmt.Errorf("invalid RGBA dimensions")
	}
	stride := (w + 1) / 2 * 2
	p := make([]byte, w*h+stride*((h+1)/2))
	clamp := func(v float64) byte { return byte(min(255, max(0, int(v+0.5)))) }
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			r, g, b := float64(rgba[i]), float64(rgba[i+1]), float64(rgba[i+2])
			p[y*w+x] = clamp(16 + 0.182586*r + 0.614231*g + 0.062007*b)
		}
	}
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x += 2 {
			var r, g, b, n float64
			for dy := 0; dy < 2 && y+dy < h; dy++ {
				for dx := 0; dx < 2 && x+dx < w; dx++ {
					i := ((y+dy)*w + x + dx) * 4
					r += float64(rgba[i])
					g += float64(rgba[i+1])
					b += float64(rgba[i+2])
					n++
				}
			}
			i := w*h + y/2*stride + x
			p[i] = clamp(128 + (-0.100644*r-0.338572*g+0.439216*b)/n)
			p[i+1] = clamp(128 + (0.439216*r-0.398942*g-0.040274*b)/n)
		}
	}
	return p, nil
}
