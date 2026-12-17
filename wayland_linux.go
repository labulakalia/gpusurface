//go:build linux && !android && (amd64 || arm64)

package gpusurface

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/labulakalia/gpusurface/wl"
)

// Not a format failure: wait for release or choose another allocation.
var errImportBusy = errors.New("gpusurface: Wayland buffer still in use")
var errNoSubsurfaces = errors.New("gpusurface: the compositor has no wl_subcompositor or wp_viewporter")

// wl_shm's own codes for its two first formats; the others are fourccs.
const (
	shmARGB8888 = 0
	shmXRGB8888 = 1
)

// waySurface is the Wayland half of a Surface: two desynchronized sibling
// subsurfaces of the toplevel. The opaque backdrop is below the video, both
// are below the transparent toplevel's UI, and neither takes input. The
// surface commits the subsurfaces' positions; GTK commits the toplevel when
// queueParentCommit asks it to redraw.
type waySurface struct {
	s *Surface
	q *wl.Queue

	compositor, subcompositor, viewporter, shm, dmabuf, presentation wl.Proxy

	back, backSub, backView    wl.Proxy
	video, videoSub, videoView wl.Proxy
	black                      *shmBuffer

	formatsMu  sync.Mutex
	shmFormats map[uint32]bool
	modifiers  map[uint32][]uint64

	// fit is the video's place in the backdrop as last committed.
	fit                         [4]int
	visibleWidth, visibleHeight int

	// clock is the clock wp_presentation reports on.
	clock atomic.Int32

	imports      map[uint64]*importedBuffer
	owned        sync.Map      // wl_buffer to release callback for caller-owned DMA-BUFs
	ownedChanged chan struct{} // coalesced wake-up, never blocks event dispatch
	feedbacks    sync.Map      // in-flight wp_presentation_feedback proxies
	shmBufs      []*shmBuffer

	dispatch func(func())
}

// importedBuffer is a frame's wl_buffer, made of its DMA-BUFs or its
// memfd, kept for the frame's pool.
type importedBuffer struct {
	buf    wl.Proxy
	failed bool
	busy   atomic.Bool
}

// shmBuffer is one of the surface's own wl_shm buffers, which frames in
// memory are copied or converted into.
type shmBuffer struct {
	buf            wl.Proxy
	mem            []byte
	width, height  int
	stride, format uint32
	busy           atomic.Bool
}

func newWaySurface(s *Surface, opts Options) (*waySurface, error) {
	q, err := wl.NewQueue(s.native.WLDisplay)
	if err != nil {
		return nil, err
	}
	w := &waySurface{s: s, q: q, dispatch: opts.Dispatch, shmFormats: map[uint32]bool{}, modifiers: map[uint32][]uint64{}, imports: map[uint64]*importedBuffer{}}
	w.ownedChanged = make(chan struct{}, 1)
	w.compositor, _ = q.Bind(wl.Core("wl_compositor"), 4)
	w.subcompositor, _ = q.Bind(wl.Core("wl_subcompositor"), 1)
	w.viewporter, _ = q.Bind(wl.WpViewporter, 1)
	if w.compositor == 0 || w.subcompositor == 0 || w.viewporter == 0 {
		w.destroyGlobals()
		q.Close()
		return nil, errNoSubsurfaces
	}
	w.shm, _ = q.Bind(wl.Core("wl_shm"), 1)
	if w.shm != 0 {
		w.shm.Listen(func(op uint32, e wl.Event) {
			if op == 0 {
				w.formatsMu.Lock()
				w.shmFormats[e.Uint(0)] = true
				w.formatsMu.Unlock()
			}
		})
	}
	w.dmabuf, _ = q.Bind(wl.ZwpLinuxDmabufV1, 3)
	if w.dmabuf != 0 {
		w.dmabuf.Listen(func(op uint32, e wl.Event) {
			w.formatsMu.Lock()
			defer w.formatsMu.Unlock()
			switch op {
			case 0: // format, before version 3
				w.modifiers[e.Uint(0)] = append(w.modifiers[e.Uint(0)], modifierInvalid)
			case 1: // modifier
				w.modifiers[e.Uint(0)] = append(w.modifiers[e.Uint(0)], uint64(e.Uint(1))<<32|uint64(e.Uint(2)))
			}
		})
	}
	w.presentation, _ = q.Bind(wl.WpPresentation, 1)
	w.clock.Store(clockMonotonic)
	if w.presentation != 0 {
		w.presentation.Listen(func(op uint32, e wl.Event) {
			if op == 0 {
				w.clock.Store(int32(e.Uint(0)))
			}
		})
	}
	if err := q.Roundtrip(); err != nil {
		w.destroyGlobals()
		q.Close()
		return nil, err
	}
	if w.shm == 0 {
		w.destroyGlobals()
		q.Close()
		return nil, errNoSubsurfaces
	}
	if err := w.makeSurfaces(opts.AboveWindow); err != nil {
		w.close()
		return nil, err
	}
	go q.Run()
	w.applyLayout(s.native)
	return w, nil
}

func (w *waySurface) makeSurfaces(aboveWindow bool) error {
	var err error
	if w.back, w.backSub, w.backView, err = w.subsurface(wl.Proxy(w.s.native.WLSurface)); err != nil {
		return err
	}
	if w.video, w.videoSub, w.videoView, err = w.subsurface(wl.Proxy(w.s.native.WLSurface)); err != nil {
		return err
	}
	parent := w.s.native.WLSurface
	if aboveWindow {
		w.backSub.Marshal(wl.SubsurfacePlaceAbove, nil, 0, parent)
	} else {
		w.backSub.Marshal(wl.SubsurfacePlaceBelow, nil, 0, parent)
	}
	// Keep the fitted video above the black backdrop for either stacking order.
	w.videoSub.Marshal(wl.SubsurfacePlaceAbove, nil, 0, uintptr(w.back))
	black, err := w.newShmBuffer(1, 1, shmXRGB8888, 4)
	if err != nil {
		return err
	}
	w.black = black
	w.back.Marshal(wl.SurfaceAttach, nil, 0, uintptr(black.buf), 0, 0)
	w.back.Marshal(wl.SurfaceDamageBuffer, nil, 0, 0, 0, 1, 1)
	return nil
}

// subsurface makes a desync subsurface of parent, with a viewport and no
// input.
func (w *waySurface) subsurface(parent wl.Proxy) (surf, sub, view wl.Proxy, err error) {
	surf = w.compositor.Marshal(wl.CompositorCreateSurface, wl.Core("wl_surface"), w.compositor.Version(), 0)
	if surf == 0 {
		return 0, 0, 0, errors.New("gpusurface: wl_compositor.create_surface failed")
	}
	sub = w.subcompositor.Marshal(wl.SubcompositorGetSubsurface, wl.Core("wl_subsurface"), 1, 0, uintptr(surf), uintptr(parent))
	view = w.viewporter.Marshal(wl.ViewporterGetViewport, wl.WpViewport, 1, 0, uintptr(surf))
	if sub == 0 || view == 0 {
		return surf, sub, view, errors.New("gpusurface: no subsurface")
	}
	sub.Marshal(wl.SubsurfaceSetDesync, nil, 0)
	empty := w.compositor.Marshal(wl.CompositorCreateRegion, wl.Core("wl_region"), w.compositor.Version(), 0)
	surf.Marshal(wl.SurfaceSetInputRegion, nil, 0, uintptr(empty))
	empty.Destroy(0)
	return surf, sub, view, nil
}

// Subsurface positions take effect on a parent commit. Ask GDK to
// commit even when GTK's scene did not change and has no damage.
func (w *waySurface) queueParentCommit() {
	redraw := func() {
		if w.s.closed.Load() {
			return
		}
		if gtk.waylandForceNextCommit != 0 {
			call(gtk.waylandForceNextCommit, w.s.native.GdkSurface)
		}
		call(gtk.widgetQueueDraw, w.s.window)
		call(gtk.surfaceQueueRender, w.s.native.GdkSurface)
	}
	if w.dispatch != nil {
		w.dispatch(redraw)
	} else {
		redraw()
	}
}

// applyLayout places and sizes the backdrop on the content.
func (w *waySurface) applyLayout(n Native) {
	if !n.hasArea() {
		return
	}
	w.backSub.Marshal(wl.SubsurfaceSetPosition, nil, 0, wl.Int(n.AreaX), wl.Int(n.AreaY))
	w.backView.Marshal(wl.ViewportSetDest, nil, 0, wl.Int(n.AreaW), wl.Int(n.AreaH))
	w.setOpaque(w.back, n.AreaW, n.AreaH)
	w.back.Marshal(wl.SurfaceCommit, nil, 0)
	if w.visibleWidth > 0 && w.visibleHeight > 0 && w.fitVideo(n, w.visibleWidth, w.visibleHeight) {
		w.video.Marshal(wl.SurfaceCommit, nil, 0)
	}
	w.q.Flush()
	w.queueParentCommit()
}

func (w *waySurface) setOpaque(surf wl.Proxy, width, height int) {
	r := w.compositor.Marshal(wl.CompositorCreateRegion, wl.Core("wl_region"), w.compositor.Version(), 0)
	r.Marshal(wl.RegionAdd, nil, 0, 0, 0, wl.Int(width), wl.Int(height))
	surf.Marshal(wl.SurfaceSetOpaque, nil, 0, uintptr(r))
	r.Destroy(0)
}

func (w *waySurface) present(d *DMABuf, tag, submitted int64, rec int, forceRGB bool) error {
	n, moved := w.s.area()
	if !n.hasArea() {
		return nil
	}
	if moved {
		w.applyLayout(n)
	}
	buf, err := w.bufferFor(d, forceRGB)
	if err != nil {
		return err
	}
	w.videoView.Marshal(wl.ViewportSetSource, nil, 0, wl.Int(-256), wl.Int(-256), wl.Int(-256), wl.Int(-256))
	w.commitBuffer(n, buf, d.Width, d.Height, tag, submitted, rec)
	return nil
}

// presentOwned imports an uncached buffer, because its ownership ends at
// wl_buffer.release rather than at the end of a decoder surface pool.
func (w *waySurface) presentOwned(d *DMABuf, width, height int, tag int64, release func()) error {
	submitted := Now()
	n, moved := w.s.area()
	if !n.hasArea() {
		// An unattached frame has no compositor lease.
		release()
		return nil
	}
	if moved {
		w.applyLayout(n)
	}
	buf, err := w.importDMABuf(d)
	if err != nil {
		return err
	}
	w.owned.Store(buf, release)
	if err := buf.Listen(func(op uint32, _ wl.Event) {
		if op == 0 { // wl_buffer.release
			w.releaseOwned(buf)
		}
	}); err != nil {
		w.owned.Delete(buf)
		buf.Destroy(0)
		return err
	}
	rec := w.s.timings.start(submitted)
	w.videoView.Marshal(wl.ViewportSetSource, nil, 0, 0, 0, wl.Fixed(float64(width)), wl.Fixed(float64(height)))
	w.commitBuffer(n, buf, width, height, tag, submitted, rec)
	return nil
}

func (w *waySurface) releaseOwned(buf wl.Proxy) {
	if release, ok := w.owned.LoadAndDelete(buf); ok {
		buf.Destroy(0)
		release.(func())()
		select {
		case w.ownedChanged <- struct{}{}:
		default:
		}
	}
}

func (w *waySurface) fitVideo(n Native, width, height int) bool {
	fit := fittedVideoRect(n, width, height)
	if fit == w.fit {
		return false
	}
	w.fit = fit
	w.videoSub.Marshal(wl.SubsurfaceSetPosition, nil, 0, wl.Int(fit[0]), wl.Int(fit[1]))
	w.videoView.Marshal(wl.ViewportSetDest, nil, 0, wl.Int(fit[2]), wl.Int(fit[3]))
	w.setOpaque(w.video, fit[2], fit[3])
	return true
}

// fittedVideoRect uses GTK logical pixels. Wayland applies the buffer's
// pixel dimensions only to the source rectangle, never to the destination.
func fittedVideoRect(n Native, width, height int) [4]int {
	x, y, fw, fh := FitRect(width, height, n.AreaW, n.AreaH)
	return [4]int{n.AreaX + x, n.AreaY + y, max(fw, 1), max(fh, 1)}
}

func (w *waySurface) commitBuffer(n Native, buf wl.Proxy, width, height int, tag, submitted int64, rec int) {
	w.visibleWidth, w.visibleHeight = width, height
	moved := w.fitVideo(n, width, height)
	w.video.Marshal(wl.SurfaceAttach, nil, 0, uintptr(buf), 0, 0)
	w.video.Marshal(wl.SurfaceDamageBuffer, nil, 0, 0, 0, wl.Int(width), wl.Int(height))
	if w.presentation != 0 && (rec >= 0 || w.s.presented.Load() != nil) {
		w.feedback(tag, submitted, rec)
	}
	// Record Encoded before committing and flushing so the event goroutine
	// cannot race on timings.recs[rec] when wp_presentation resolves it.
	if rec >= 0 {
		w.s.timings.recs[rec].Encoded = Now()
	}
	w.video.Marshal(wl.SurfaceCommit, nil, 0)
	if moved {
		w.back.Marshal(wl.SurfaceCommit, nil, 0)
		w.queueParentCommit()
	}
	w.q.Flush()
}

// feedback asks when the commit that follows reaches the screen.
func (w *waySurface) feedback(tag, submitted int64, rec int) {
	fb := w.presentation.Marshal(wl.PresentationFeedback, wl.WpPresentationFeedback, 1, uintptr(w.video), 0)
	if fb == 0 {
		return
	}
	w.feedbacks.Store(fb, struct{}{})
	fb.Listen(func(op uint32, e wl.Event) {
		var at int64
		switch op {
		case 1: // presented: tv_sec_hi, tv_sec_lo, tv_nsec, refresh, seq_hi, seq_lo, flags
			at = (int64(e.Uint(0))<<32|int64(e.Uint(1)))*int64(time.Second) + int64(e.Uint(2))
			if c := w.clock.Load(); c != clockMonotonic {
				// Now's clock, by the offset between the two now.
				at += Now() - clockNow(c)
			}
		case 2: // discarded
		default:
			return
		}
		w.feedbacks.Delete(fb)
		fb.Free()
		w.s.timings.resolve(rec, at)
		if f := w.s.presented.Load(); f != nil {
			(*f)(tag, submitted, at)
		}
	})
}

// bufferFor is the wl_buffer showing d.
func (w *waySurface) bufferFor(d *DMABuf, forceRGB bool) (wl.Proxy, error) {
	if d.Width <= 0 || d.Height <= 0 || d.Planes <= 0 || d.Planes > len(d.FDs) {
		return 0, ErrFormat
	}
	if d.hasFDs() && w.takesDMABuf(d.Fourcc, d.Modifier) {
		if b, err := w.imported(d, w.importDMABuf); err == nil || errors.Is(err, errImportBusy) {
			return b, err
		}
	}
	if !forceRGB && d.Memory && d.FDs[0] > 0 && w.takesShm(d.Fourcc) && d.Planes <= 2 {
		if b, err := w.imported(d, w.importMemfd); err == nil || errors.Is(err, errImportBusy) {
			return b, err
		}
	}
	if !d.hasCPU() {
		return 0, fmt.Errorf("%w: %s frame the compositor cannot import, with no planes in memory", ErrFormat, fourccString(d.Fourcc))
	}
	return w.copyFrame(d, forceRGB)
}

func (w *waySurface) takesDMABuf(fourcc uint32, modifier uint64) bool {
	w.formatsMu.Lock()
	defer w.formatsMu.Unlock()
	for _, m := range w.modifiers[fourcc] {
		if m == modifier {
			return true
		}
	}
	return false
}

func (w *waySurface) takesShm(fourcc uint32) bool {
	w.formatsMu.Lock()
	defer w.formatsMu.Unlock()
	return w.shmFormats[shmCode(fourcc)]
}

func shmCode(fourcc uint32) uint32 {
	switch fourcc {
	case FourccARGB8888:
		return shmARGB8888
	case FourccXRGB8888:
		return shmXRGB8888
	}
	return fourcc
}

// imported returns d's cached buffer, making it with mk the first time
// d's serial is seen. A failed import is remembered, so frames of that
// pool go the copy's way at once.
func (w *waySurface) imported(d *DMABuf, mk func(*DMABuf) (wl.Proxy, error)) (wl.Proxy, error) {
	if b, ok := w.imports[d.Serial]; ok {
		if b.failed {
			return 0, ErrFormat
		}
		if !b.busy.CompareAndSwap(false, true) {
			return 0, errImportBusy
		}
		return b.buf, nil
	}
	if len(w.imports) >= 64 {
		evictIdleImports(w.imports, func(b wl.Proxy) { b.Destroy(0) })
		if len(w.imports) >= 64 {
			return 0, errImportBusy
		}
	}
	buf, err := mk(d)
	entry := &importedBuffer{buf: buf, failed: err != nil}
	if err == nil {
		entry.busy.Store(true)
		if err := w.listenRelease(buf, &entry.busy); err != nil {
			buf.Destroy(0)
			return 0, err
		}
	}
	w.imports[d.Serial] = entry
	return buf, err
}

func evictIdleImports(imports map[uint64]*importedBuffer, destroy func(wl.Proxy)) {
	for k, b := range imports {
		if b.failed || !b.busy.Load() {
			if b.buf != 0 {
				destroy(b.buf)
			}
			delete(imports, k)
		}
	}
}

// importDMABuf makes a wl_buffer of d's DMA-BUFs and waits for the
// compositor to take or refuse it (create, not create_immed: a refusal of
// create_immed may end the connection, GTK's too).
func (w *waySurface) importDMABuf(d *DMABuf) (wl.Proxy, error) {
	params := w.dmabuf.Marshal(wl.DmabufCreateParams, wl.ZwpLinuxBufferParamsV1, w.dmabuf.Version(), 0)
	if params == 0 {
		return 0, errors.New("gpusurface: create_params failed")
	}
	type result struct {
		buf wl.Proxy
		ok  bool
	}
	done := make(chan result, 1)
	var timedOut atomic.Bool
	params.Listen(func(op uint32, e wl.Event) {
		switch op {
		case 0:
			buf := e.Proxy(0)
			if timedOut.Load() {
				buf.Destroy(0)
				return
			}
			done <- result{buf, true}
		case 1:
			if !timedOut.Load() {
				done <- result{}
			}
		}
	})
	for i := range d.Planes {
		params.Marshal(wl.ParamsAdd, nil, 0, uintptr(d.FDs[i]), uintptr(i), uintptr(d.Offsets[i]), uintptr(d.Pitches[i]),
			uintptr(d.Modifier>>32), uintptr(uint32(d.Modifier)))
	}
	params.Marshal(wl.ParamsCreate, nil, 0, wl.Int(d.Width), wl.Int(d.Height), uintptr(d.Fourcc), 0)
	w.q.Flush()
	var r result
	select {
	case r = <-done:
	case <-time.After(time.Second):
		timedOut.Store(true)
		select {
		case late := <-done:
			if late.ok && late.buf != 0 {
				late.buf.Destroy(0)
			}
		default:
		}
	}
	params.Destroy(0)
	if !r.ok {
		return 0, fmt.Errorf("%w: the compositor refused a %s DMA-BUF", ErrFormat, fourccString(d.Fourcc))
	}
	return r.buf, nil
}

// importMemfd makes a wl_shm buffer of d's memfd, which holds its planes
// as wl_shm lays them: the chroma right after the luma, at its pitch.
func (w *waySurface) importMemfd(d *DMABuf) (wl.Proxy, error) {
	rows := d.Height
	if d.Planes > 1 {
		if d.Pitches[1] != d.Pitches[0] || d.Offsets[1] != d.Offsets[0]+d.Pitches[0]*uint32(d.Height) {
			return 0, ErrFormat
		}
		rows += (d.Height + 1) / 2
	}
	size := int(d.Offsets[0]) + int(d.Pitches[0])*rows
	pool := w.shm.Marshal(wl.ShmCreatePool, wl.Core("wl_shm_pool"), 1, 0, uintptr(d.FDs[0]), wl.Int(size))
	buf := pool.Marshal(wl.ShmPoolCreateBuf, wl.Core("wl_buffer"), 1, 0, uintptr(d.Offsets[0]), wl.Int(d.Width), wl.Int(d.Height), uintptr(d.Pitches[0]), uintptr(shmCode(d.Fourcc)))
	pool.Destroy(wl.ShmPoolDestroy)
	if buf == 0 {
		return 0, ErrFormat
	}
	// imported installs the one and only wl_buffer.release listener.
	return buf, nil
}

func (w *waySurface) listenRelease(buf wl.Proxy, busy *atomic.Bool) error {
	return buf.Listen(func(op uint32, e wl.Event) {
		if op == 0 {
			busy.Store(false)
		}
	})
}

// copyFrame copies d's planes into a free buffer of the surface's own: as
// they are where the compositor takes the format in wl_shm, else
// converted to XRGB8888.
func (w *waySurface) copyFrame(d *DMABuf, forceRGB bool) (wl.Proxy, error) {
	format, stride, err := frameCopyFormat(d, forceRGB, w.takesShm(d.Fourcc))
	if err != nil {
		return 0, err
	}
	b := w.freeShm(d.Width, d.Height, format, stride)
	if b == nil {
		return 0, errors.New("gpusurface: every buffer is still on screen")
	}
	h := d.Height
	switch {
	case format == FourccNV12 || format == FourccP010:
		rowBytes := int(stride)
		lp, cp := int(d.Pitches[0]), int(d.Pitches[1])
		luma, chroma := d.plane(0, h), d.plane(1, (h+1)/2)
		n := d.Width
		if format == FourccP010 {
			n *= 2
		}
		for r := range h {
			copy(b.mem[r*rowBytes:r*rowBytes+n], luma[r*lp:])
		}
		off := rowBytes * h
		for r := range (h + 1) / 2 {
			copy(b.mem[off+r*rowBytes:off+r*rowBytes+n], chroma[r*cp:])
		}
	case d.Fourcc == FourccXRGB8888 || d.Fourcc == FourccARGB8888:
		src := d.plane(0, h)
		for r := range h {
			copy(b.mem[r*int(stride):r*int(stride)+4*d.Width], src[r*int(d.Pitches[0]):])
		}
	default:
		yuvToXRGB(b.mem, int(stride), d)
	}
	b.busy.Store(true)
	return b.buf, nil
}

func frameCopyFormat(d *DMABuf, forceRGB, takesShm bool) (uint32, uint32, error) {
	format, stride := uint32(shmXRGB8888), uint32(d.Width*4)
	if !forceRGB && (d.Fourcc == FourccNV12 || d.Fourcc == FourccP010) && takesShm {
		format = d.Fourcc
		stride = uint32(d.Width)
		if d.Fourcc == FourccP010 {
			stride *= 2
		}
		stride = (stride + 3) &^ 3
	} else if d.Fourcc != FourccNV12 && d.Fourcc != FourccP010 && d.Fourcc != FourccXRGB8888 && d.Fourcc != FourccARGB8888 {
		return 0, 0, fmt.Errorf("%w: %s", ErrFormat, fourccString(d.Fourcc))
	}
	return format, stride, nil
}

// freeShm is a buffer of the size and format the compositor released,
// made if fewer than four are.
func (w *waySurface) freeShm(width, height int, format, stride uint32) *shmBuffer {
	kept := w.shmBufs[:0]
	var free *shmBuffer
	for _, b := range w.shmBufs {
		if b.width != width || b.height != height || b.format != format {
			if !b.busy.Load() {
				b.destroy()
				continue
			}
		} else if free == nil && !b.busy.Load() {
			free = b
		}
		kept = append(kept, b)
	}
	w.shmBufs = kept
	if free != nil || len(w.shmBufs) >= 4 {
		return free
	}
	b, err := w.newShmBuffer(width, height, format, stride)
	if err != nil {
		return nil
	}
	w.shmBufs = append(w.shmBufs, b)
	return b
}

func (w *waySurface) newShmBuffer(width, height int, format, stride uint32) (*shmBuffer, error) {
	rows := height
	if format == FourccNV12 || format == FourccP010 {
		rows += (height + 1) / 2
	}
	size := int(stride) * rows
	fd, err := memfd("planck-video")
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	if err := syscall.Ftruncate(fd, int64(size)); err != nil {
		return nil, err
	}
	mem, err := syscall.Mmap(fd, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	pool := w.shm.Marshal(wl.ShmCreatePool, wl.Core("wl_shm_pool"), 1, 0, uintptr(fd), wl.Int(size))
	buf := pool.Marshal(wl.ShmPoolCreateBuf, wl.Core("wl_buffer"), 1, 0, 0, wl.Int(width), wl.Int(height), uintptr(stride), uintptr(format))
	pool.Destroy(wl.ShmPoolDestroy)
	if buf == 0 {
		syscall.Munmap(mem)
		return nil, errors.New("gpusurface: wl_shm_pool.create_buffer failed")
	}
	b := &shmBuffer{buf: buf, mem: mem, width: width, height: height, stride: stride, format: format}
	if err := w.listenRelease(buf, &b.busy); err != nil {
		b.destroy()
		return nil, err
	}
	return b, nil
}

func (b *shmBuffer) destroy() {
	b.buf.Destroy(0)
	syscall.Munmap(b.mem)
}

func (w *waySurface) hasOwned() bool {
	found := false
	w.owned.Range(func(_, _ any) bool { found = true; return false })
	return found
}

// drainOwned gives the compositor a chance to release the last visible
// buffer. A display roundtrip alone does not establish wl_buffer.release.
// Present has stopped; only the event goroutine can shrink the set.
func (w *waySurface) drainOwned(detach func(), timeout time.Duration) {
	if !w.hasOwned() {
		return
	}
	detach()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for w.hasOwned() {
		select {
		case <-w.ownedChanged:
		case <-timer.C:
			// Keep Close bounded on a stalled display. Unconfirmed buffers
			// are retired, not safe to overwrite (see PresentDMABuf).
			return
		}
	}
}

func (w *waySurface) close() {
	w.drainOwned(func() {
		w.video.Marshal(wl.SurfaceAttach, nil, 0, 0, 0, 0)
		w.video.Marshal(wl.SurfaceCommit, nil, 0)
		w.q.Flush()
	}, 100*time.Millisecond)
	// Stop event dispatch before destroying proxies or unmapping shm buffers,
	// then destroy the Wayland event queue last.
	w.q.Stop()
	w.feedbacks.Range(func(key, _ any) bool {
		fb := key.(wl.Proxy)
		w.feedbacks.Delete(fb)
		fb.Free()
		return true
	})
	for _, p := range []wl.Proxy{w.videoView, w.videoSub, w.video, w.backView, w.backSub, w.back} {
		p.Destroy(0)
	}
	w.owned.Range(func(key, _ any) bool {
		w.releaseOwned(key.(wl.Proxy))
		return true
	})
	for _, b := range w.imports {
		b.buf.Destroy(0)
	}
	for _, b := range w.shmBufs {
		b.destroy()
	}
	if w.black != nil {
		w.black.destroy()
	}
	w.destroyGlobals()
	w.q.Close()
}

func (w *waySurface) destroyGlobals() {
	w.viewporter.Destroy(0)
	w.subcompositor.Destroy(0)
	w.dmabuf.Destroy(0)
	w.presentation.Destroy(0)
	// wl_compositor and wl_shm (before version 2) have no destructor.
	w.compositor.Free()
	w.shm.Free()
}

func memfd(name string) (int, error) {
	b := append([]byte(name), 0)
	fd, _, errno := syscall.Syscall(sysMemfdCreate, uintptr(unsafe.Pointer(&b[0])), 1 /* MFD_CLOEXEC */, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func fourccString(f uint32) string {
	return string([]byte{byte(f), byte(f >> 8), byte(f >> 16), byte(f >> 24)})
}
