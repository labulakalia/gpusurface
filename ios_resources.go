package gpusurface

import (
	"sync"
	"sync/atomic"
)

// A cache reference and each GPU submission own separate references. Eviction
// and Close drop only the cache reference; completion owns the final release.
type iosResource struct {
	refs    atomic.Int32
	dispose func()
}

func newIOSResource(dispose func()) *iosResource {
	r := &iosResource{dispose: dispose}
	r.refs.Store(1)
	return r
}
func (r *iosResource) retain() { r.refs.Add(1) }
func (r *iosResource) release() {
	if r.refs.Add(-1) == 0 {
		r.dispose()
	}
}

// Reservation happens before importing a frame or asking for a drawable. A
// failed submission and a completed submission both return exactly one slot.
type iosFlights struct {
	count  atomic.Int32
	failed atomic.Bool
}

func (f *iosFlights) reserve() (func(bool), error) {
	if f.failed.Load() {
		return nil, errIOSGPU
	}
	for {
		n := f.count.Load()
		if n >= 3 {
			return nil, errIOSBusy
		}
		if f.count.CompareAndSwap(n, n+1) {
			break
		}
	}
	var once sync.Once
	return func(failed bool) {
		once.Do(func() {
			if failed {
				f.failed.Store(true)
			}
			f.count.Add(-1)
		})
	}, nil
}
