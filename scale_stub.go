//go:build (android && !(arm64 || amd64)) || (ios && !arm64) || (!android && !ios && !darwin && !(linux && !android && (amd64 || arm64)))

package gpusurface

// Scale returns 1 on platforms without a native scale implementation.
func (s *Surface) Scale() float64 { return 1 }
