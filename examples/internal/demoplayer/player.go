package demoplayer

import (
	"fmt"
	gs "github.com/labulakalia/gpusurface"
	"runtime"
	"time"
)

type source interface {
	present(int) error
	close()
}

// Player owns a surface and three immutable native reference frames. All
// methods run on the host UI thread (required on Apple platforms).
type Player struct {
	Surface   *gs.Surface
	source    source
	Frames    uint64
	LastError error
	start     time.Time
	phase     int
}

func New(window uintptr) (*Player, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	s, err := gs.New(options(window))
	if err != nil {
		return nil, err
	}
	p := &Player{Surface: s, start: time.Now()}
	p.source, err = newSource(s)
	if err != nil {
		s.Close()
		return nil, err
	}
	return p, nil
}
func (p *Player) Tick(paused bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !paused {
		p.phase = int(time.Since(p.start)/(time.Second/3)) % Frames
	}
	err := p.source.present(p.phase)
	if err != nil {
		p.LastError = err
		return err
	}
	p.Frames++
	p.LastError = nil
	return nil
}
func (p *Player) Close() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if p.Surface == nil {
		return
	}
	p.Surface.Close()
	p.source.close()
	p.Surface = nil
}
func (p *Player) Status() string {
	if p.LastError != nil {
		return p.LastError.Error()
	}
	return fmt.Sprintf("%s | %dx%d | submitted %d", backend(), Width, Height, p.Frames)
}
