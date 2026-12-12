//go:build linux && !android && (amd64 || arm64)

package gpusurface

import "testing"

// Picture must be usable in headless tests and GTK 3 hosts without opening a
// GTK 4 library or interpreting an incompatible GtkWindow pointer.
func TestExplicitPictureDoesNotLoadGTK(t *testing.T) {
	s, err := New(Options{Picture: true, Timings: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Bitmap() == nil || s.Wayland() || s.Scale() != 1 {
		t.Fatal("explicit picture setup")
	}
	s.Layout()
	if err := s.Resize(640, 480); err != nil {
		t.Fatal(err)
	}
	if w, h := s.Size(); w != 640 || h != 480 {
		t.Fatalf("size %dx%d", w, h)
	}
	if err := s.Resize(0, 480); err == nil {
		t.Fatal("zero size accepted")
	}
	if s.Refresh() {
		t.Fatal("fresh image without submission")
	}
}
func TestExplicitPictureRejectsNegativeTimings(t *testing.T) {
	if _, err := New(Options{Picture: true, Timings: -1}); err == nil {
		t.Fatal("negative timing capacity accepted")
	}
}
