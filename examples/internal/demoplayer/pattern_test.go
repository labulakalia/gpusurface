package demoplayer

import "testing"

func TestPatternMarkersAndAnimation(t *testing.T) {
	var prev []byte
	for phase := 0; phase < Frames; phase++ {
		p, err := Pattern(Width, Height, phase)
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != Width*Height*4 {
			t.Fatal("size")
		}
		pixel := func(x, y int) [4]byte { i := (y*Width + x) * 4; return [4]byte{p[i], p[i+1], p[i+2], p[i+3]} }
		if pixel(0, 0) != [4]byte{255, 0, 0, 255} {
			t.Fatal("top-left orientation")
		}
		if pixel(Width-1, Height-1) != [4]byte{0, 0, 255, 255} {
			t.Fatal("bottom-right orientation")
		}
		if pixel((phase*2+1)*Width/(Frames*2), Height*5/8) != [4]byte{255, 255, 255, 255} {
			t.Fatal("animation marker")
		}
		for i := 3; i < len(p); i += 4 {
			if p[i] != 255 {
				t.Fatal("nonopaque pixel")
			}
		}
		if prev != nil {
			same := true
			for i := range p {
				if p[i] != prev[i] {
					same = false
					break
				}
			}
			if same {
				t.Fatal("phases identical")
			}
		}
		prev = p
	}
}
func TestPatternInputBoundaries(t *testing.T) {
	for _, c := range [][3]int{{0, 180, 0}, {320, -1, 0}, {4097, 180, 0}, {320, 4097, 0}, {7, 8, 0}, {8, 7, 0}, {8, 8, -1}, {8, 8, Frames}} {
		if _, err := Pattern(c[0], c[1], c[2]); err == nil {
			t.Fatalf("accepted %v", c)
		}
	}
	if _, err := Pattern(8, 8, Frames-1); err != nil {
		t.Fatal(err)
	}
}
func TestBGRACopy(t *testing.T) {
	input := []byte{255, 17, 9, 255, 0, 2, 255, 255}
	output := bgra(input)
	if output[0] != 9 || output[2] != 255 || output[4] != 255 || output[6] != 0 || input[0] != 255 {
		t.Fatal("BGRA conversion or original mutated")
	}
}
func TestNV12ReferenceColorsAndOddEdges(t *testing.T) {
	for _, c := range []struct {
		rgb     [3]byte
		y, u, v byte
	}{
		{[3]byte{0, 0, 0}, 16, 128, 128}, {[3]byte{255, 255, 255}, 235, 128, 128},
		{[3]byte{255, 0, 0}, 63, 102, 240}, {[3]byte{0, 0, 255}, 32, 240, 118},
	} {
		w, h := 5, 3
		p := make([]byte, w*h*4)
		for i := 0; i < len(p); i += 4 {
			copy(p[i:i+3], c.rgb[:])
			p[i+3] = 255
		}
		out, err := NV12(p, w, h)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != 27 {
			t.Fatalf("odd chroma plane size: %d", len(out))
		}
		for _, v := range out[:w*h] {
			if v != c.y {
				t.Fatalf("luma: %d want %d", v, c.y)
			}
		}
		for i := w * h; i < len(out); i += 2 {
			if out[i] != c.u || out[i+1] != c.v {
				t.Fatalf("chroma %d,%d want %d,%d", out[i], out[i+1], c.u, c.v)
			}
		}
	}
	for _, c := range [][2]int{{0, 1}, {1, 0}, {4097, 1}, {1, 4097}} {
		if _, err := NV12(nil, c[0], c[1]); err == nil {
			t.Fatal("dimensions accepted")
		}
	}
	if _, err := NV12(make([]byte, 15), 2, 2); err == nil {
		t.Fatal("short buffer accepted")
	}
}
