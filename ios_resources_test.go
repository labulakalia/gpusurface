package gpusurface

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestIOSResourceEvictionDuringGPURead(t *testing.T) {
	var released atomic.Int32
	r := newIOSResource(func() { released.Add(1) })
	// Cache plus two GPU reads of the same IOSurface.
	r.retain()
	r.retain()
	r.release() // eviction/Close
	if released.Load() != 0 {
		t.Fatal("eviction released a GPU resource")
	}
	r.release()
	if released.Load() != 0 {
		t.Fatal("first completion released another read's resource")
	}
	r.release()
	if released.Load() != 1 {
		t.Fatal("last completion did not release exactly once")
	}
}
func TestIOSResourceFailedImport(t *testing.T) {
	released := 0
	r := newIOSResource(func() { released++ })
	r.release() // no cache insertion or GPU retain on failed import
	if released != 1 {
		t.Fatalf("release count = %d", released)
	}
}
func TestIOSResourceConcurrentCloseAndCompletion(t *testing.T) {
	var released atomic.Int32
	r := newIOSResource(func() { released.Add(1) })
	const readers = 32
	for range readers {
		r.retain()
	}
	var wg sync.WaitGroup
	for range readers + 1 {
		wg.Go(r.release)
	}
	wg.Wait()
	if released.Load() != 1 {
		t.Fatalf("release count = %d", released.Load())
	}
}
func TestIOSFlightsLimitFailureAndReuse(t *testing.T) {
	var f iosFlights
	var slots []func(bool)
	for range 3 {
		done, err := f.reserve()
		if err != nil {
			t.Fatal(err)
		}
		slots = append(slots, done)
	}
	if _, err := f.reserve(); !errors.Is(err, errIOSBusy) {
		t.Fatalf("fourth frame: %v", err)
	}
	slots[0](false)
	slots[0](false) // repeated cleanup is harmless
	done, err := f.reserve()
	if err != nil {
		t.Fatal(err)
	}
	done(false) // a submission rejected after reservation returns its slot
	slots[1](false)
	slots[2](true)
	if f.count.Load() != 0 {
		t.Fatal("in-flight slots leaked")
	}
	if _, err := f.reserve(); !errors.Is(err, errIOSGPU) {
		t.Fatalf("GPU error not latched: %v", err)
	}
}
func TestIOSFlightsConcurrentReservation(t *testing.T) {
	var f iosFlights
	var accepted atomic.Int32
	var wg sync.WaitGroup
	slots := make(chan func(bool), 64)
	for range 64 {
		wg.Go(func() {
			done, err := f.reserve()
			if err == nil {
				accepted.Add(1)
				slots <- done
			} else if !errors.Is(err, errIOSBusy) {
				t.Errorf("reserve: %v", err)
			}
		})
	}
	wg.Wait()
	close(slots)
	if accepted.Load() != 3 {
		t.Fatalf("accepted = %d", accepted.Load())
	}
	for done := range slots {
		var finish sync.WaitGroup
		for range 8 {
			finish.Go(func() { done(false) })
		}
		finish.Wait()
	}
	if f.count.Load() != 0 {
		t.Fatal("slots leaked after concurrent completion")
	}
}

func TestLRUPromotionAndEviction(t *testing.T) {
	items := []int{1, 2, 3, 4}
	promoteLRU(items, 0) // 1 becomes MRU -> [2, 3, 4, 1]
	want := []int{2, 3, 4, 1}
	for i := range want {
		if items[i] != want[i] {
			t.Fatalf("after promoteLRU(0): %v, want %v", items, want)
		}
	}
	// Boundary indices must not panic or alter order.
	promoteLRU(items, -1)
	promoteLRU(items, len(items)-1)
	promoteLRU(items, len(items))

	var evicted []int
	items = evictLRU(items, 3, func(v int) { evicted = append(evicted, v) })
	// Keeps length < 3 (so 2 items left: [4, 1]), evicting 2 and 3.
	if len(evicted) != 2 || evicted[0] != 2 || evicted[1] != 3 {
		t.Fatalf("evicted = %v, want [2 3]", evicted)
	}
	if len(items) != 2 || items[0] != 4 || items[1] != 1 {
		t.Fatalf("remaining = %v, want [4 1]", items)
	}
}
