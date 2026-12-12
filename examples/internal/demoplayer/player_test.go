package demoplayer

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeSource struct {
	phase   int
	failure error
}

func (f *fakeSource) present(phase int) error { f.phase = phase; return f.failure }
func (f *fakeSource) close()                  {}
func TestPlayerPauseFailureAndCounters(t *testing.T) {
	f := &fakeSource{}
	p := &Player{source: f, start: time.Now().Add(-time.Second), phase: 2}
	if err := p.Tick(true); err != nil || f.phase != 2 || p.Frames != 1 {
		t.Fatal("pause changed retained frame")
	}
	failure := errors.New("injected import failure")
	f.failure = failure
	if err := p.Tick(true); !errors.Is(err, failure) || p.Frames != 1 || !errors.Is(p.LastError, failure) {
		t.Fatal("failed frame counted")
	}
	if !strings.Contains(p.Status(), failure.Error()) {
		t.Fatal("failure hidden")
	}
	f.failure = nil
	if err := p.Tick(false); err != nil || f.phase < 0 || f.phase >= Frames || p.Frames != 2 || p.LastError != nil {
		t.Fatal("resume or failure recovery")
	}
	p.Close()
	p.Close() // no open native surface
}
