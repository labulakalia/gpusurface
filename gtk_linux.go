//go:build linux && !android && (amd64 || arm64)

package gpusurface

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// MyGo's Linux backend is GTK 4, loaded with purego; the surface opens the
// same library (already loaded, GDK is part of it) for the handles under a
// GtkWindow*: its GdkSurface, the wl_display and wl_surface on Wayland, the
// XID on X11, and the MyGoWidget MyGo draws the window's content in. It
// must never load GTK 3: both in one process clash in the GType system.
var gtk struct {
	once sync.Once
	err  error

	widgetIsRealized, widgetGetNative, nativeGetSurface, nativeSurfaceTransform uintptr
	widgetComputePoint, widgetWidth, widgetHeight, widgetScale                  uintptr
	widgetFirstChild, widgetNextSibling, surfaceGetDisplay                      uintptr
	widgetQueueDraw, surfaceQueueRender, waylandForceNextCommit                 uintptr
	typeName, checkInstanceIsA                                                  uintptr
	waylandDisplayType, waylandWLDisplay, waylandWLSurface, waylandSeat         uintptr
	displayGetDefaultSeat, x11Window, x11Display                                uintptr
}

func loadGTK() error {
	gtk.once.Do(func() {
		g, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			gtk.err = err
			return
		}
		o, err := purego.Dlopen("libgobject-2.0.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			gtk.err = err
			return
		}
		for _, f := range []struct {
			lib  uintptr
			p    *uintptr
			name string
			opt  bool
		}{
			{g, &gtk.widgetIsRealized, "gtk_widget_get_realized", false},
			{g, &gtk.widgetGetNative, "gtk_widget_get_native", false},
			{g, &gtk.nativeGetSurface, "gtk_native_get_surface", false},
			{g, &gtk.nativeSurfaceTransform, "gtk_native_get_surface_transform", false},
			{g, &gtk.widgetComputePoint, "gtk_widget_compute_point", false},
			{g, &gtk.widgetWidth, "gtk_widget_get_width", false},
			{g, &gtk.widgetHeight, "gtk_widget_get_height", false},
			{g, &gtk.widgetScale, "gtk_widget_get_scale_factor", false},
			{g, &gtk.widgetFirstChild, "gtk_widget_get_first_child", false},
			{g, &gtk.widgetNextSibling, "gtk_widget_get_next_sibling", false},
			{g, &gtk.surfaceGetDisplay, "gdk_surface_get_display", false},
			{g, &gtk.widgetQueueDraw, "gtk_widget_queue_draw", false},
			{g, &gtk.surfaceQueueRender, "gdk_surface_queue_render", false},
			{g, &gtk.waylandForceNextCommit, "gdk_wayland_surface_force_next_commit", true},
			{g, &gtk.displayGetDefaultSeat, "gdk_display_get_default_seat", false},
			{g, &gtk.waylandDisplayType, "gdk_wayland_display_get_type", true},
			{g, &gtk.waylandWLDisplay, "gdk_wayland_display_get_wl_display", true},
			{g, &gtk.waylandWLSurface, "gdk_wayland_surface_get_wl_surface", true},
			{g, &gtk.waylandSeat, "gdk_wayland_seat_get_wl_seat", true},
			{g, &gtk.x11Window, "gdk_x11_surface_get_xid", true},
			{g, &gtk.x11Display, "gdk_x11_display_get_xdisplay", true},
			{o, &gtk.typeName, "g_type_name_from_instance", false},
			{o, &gtk.checkInstanceIsA, "g_type_check_instance_is_a", false},
		} {
			sym, err := purego.Dlsym(f.lib, f.name)
			if err != nil && !f.opt {
				gtk.err = err
				return
			}
			*f.p = sym
		}
	})
	return gtk.err
}

// call calls C. go:uintptrescapes keeps an argument made of a pointer
// valid if the goroutine's stack moves before the call.
//
//go:uintptrescapes
func call(fn uintptr, args ...uintptr) uintptr {
	r, _, _ := purego.SyscallN(fn, args...)
	return r
}

// Native is what the surface found under a MyGo window. Area's position
// and size are in the window's DIPs, relative to the toplevel GdkSurface,
// which on Wayland is the toplevel wl_surface's origin, shadow included.
type Native struct {
	// Wayland is set when GDK runs on Wayland; otherwise it runs on X11.
	Wayland bool
	// WLDisplay, WLSurface and WLSeat are GTK's wl_display, the
	// toplevel's wl_surface and the default seat's wl_seat, on Wayland.
	WLDisplay, WLSurface, WLSeat uintptr
	// XDisplay and XID are GTK's Display* and the toplevel's window, on
	// X11.
	XDisplay, XID uintptr
	// GdkSurface is the toplevel's. Area is the MyGoWidget MyGo draws the
	// content in: GTK 4 sets cursors on widgets (gtk_widget_set_cursor),
	// and one set on Area wins over MyGo's, on the widget around it.
	GdkSurface, Area uintptr
	AreaX, AreaY     int
	AreaW, AreaH     int
	Scale            int
}

func (n Native) hasArea() bool { return n.AreaW > 0 && n.AreaH > 0 }

// NativeOf finds the handles under window, a GtkWindow* as
// mygo.Window.NativeHandle returns it. Call it on the main thread, once
// the window is realized.
func NativeOf(window uintptr) (Native, error) {
	if err := loadGTK(); err != nil {
		return Native{}, err
	}
	if window == 0 || call(gtk.widgetIsRealized, window)&1 == 0 {
		return Native{}, errors.New("gpusurface: the window is not realized")
	}
	var n Native
	if native := call(gtk.widgetGetNative, window); native != 0 {
		n.GdkSurface = call(gtk.nativeGetSurface, native)
	}
	if n.GdkSurface == 0 {
		return Native{}, errors.New("gpusurface: the window has no GdkSurface")
	}
	display := call(gtk.surfaceGetDisplay, n.GdkSurface)
	if gtk.waylandDisplayType != 0 && call(gtk.checkInstanceIsA, display, call(gtk.waylandDisplayType))&1 != 0 {
		n.Wayland = true
		n.WLDisplay = call(gtk.waylandWLDisplay, display)
		n.WLSurface = call(gtk.waylandWLSurface, n.GdkSurface)
		if seat := call(gtk.displayGetDefaultSeat, display); seat != 0 && gtk.waylandSeat != 0 {
			n.WLSeat = call(gtk.waylandSeat, seat)
		}
		if n.WLDisplay == 0 || n.WLSurface == 0 {
			return Native{}, errors.New("gpusurface: GTK gave no Wayland surface")
		}
	} else if gtk.x11Window != 0 && gtk.x11Display != 0 {
		n.XID = call(gtk.x11Window, n.GdkSurface)
		n.XDisplay = call(gtk.x11Display, display)
		if n.XID == 0 || n.XDisplay == 0 {
			return Native{}, errors.New("gpusurface: GTK gave no X11 surface")
		}
	}
	n.Area = findArea(window)
	if n.Area == 0 {
		n.Area = window
	}
	n.layout(window)
	return n, nil
}

// graphenePoint is graphene_point_t.
type graphenePoint struct{ X, Y float32 }

// layout reads the area's place in the toplevel's surface: its place in
// the window's native, moved by where the native's widget is in its
// surface (the shadow of a window GTK decorates itself). Main thread.
func (n *Native) layout(window uintptr) {
	var tx, ty float64
	if native := call(gtk.widgetGetNative, window); native != 0 {
		call(gtk.nativeSurfaceTransform, native, uintptr(unsafe.Pointer(&tx)), uintptr(unsafe.Pointer(&ty)))
		var in, out graphenePoint
		if call(gtk.widgetComputePoint, n.Area, native, uintptr(unsafe.Pointer(&in)), uintptr(unsafe.Pointer(&out)))&1 != 0 {
			tx += float64(out.X)
			ty += float64(out.Y)
		}
	}
	n.AreaX, n.AreaY = int(tx), int(ty)
	n.AreaW, n.AreaH = int(int32(call(gtk.widgetWidth, n.Area))), int(int32(call(gtk.widgetHeight, n.Area)))
	n.Scale = max(int(int32(call(gtk.widgetScale, n.Area))), 1)
}

// findArea is the first MyGoWidget under w, depth first.
func findArea(w uintptr) uintptr {
	if typeName(w) == "MyGoWidget" {
		return w
	}
	for c := call(gtk.widgetFirstChild, w); c != 0; c = call(gtk.widgetNextSibling, c) {
		if a := findArea(c); a != 0 {
			return a
		}
	}
	return 0
}

func typeName(w uintptr) string {
	p := call(gtk.typeName, w)
	if p == 0 {
		return ""
	}
	var b []byte
	for ; *(*byte)(ptr(p)) != 0; p++ {
		b = append(b, *(*byte)(ptr(p)))
	}
	return string(b)
}

func ptr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }
