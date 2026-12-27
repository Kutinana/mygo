//go:build linux && !android && (amd64 || arm64 || loong64)

package linux

import (
	"slices"
	"testing"
	"unsafe"

	"github.com/egoist/mygo/internal/platform"
)

func TestWithoutAtom(t *testing.T) {
	for _, tc := range []struct {
		name    string
		atoms   []uint64
		drop    uint64
		want    []uint64
		changed bool
	}{
		{
			name:    "removes WM_TAKE_FOCUS preserving order",
			atoms:   []uint64{10, 20, 30, 40},
			drop:    20,
			want:    []uint64{10, 30, 40},
			changed: true,
		},
		{
			name:    "removes duplicate entries",
			atoms:   []uint64{20, 10, 20, 30},
			drop:    20,
			want:    []uint64{10, 30},
			changed: true,
		},
		{
			name:    "absent atom is a no-op",
			atoms:   []uint64{10, 30, 40},
			drop:    20,
			want:    []uint64{10, 30, 40},
			changed: false,
		},
		{
			name:    "zero atom is a no-op",
			atoms:   []uint64{10, 20},
			drop:    0,
			want:    []uint64{10, 20},
			changed: false,
		},
		{
			name:    "empty list",
			atoms:   nil,
			drop:    20,
			want:    nil,
			changed: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := append([]uint64(nil), tc.atoms...)
			got, changed := withoutAtom(in, tc.drop)
			if changed != tc.changed || !slices.Equal(got, tc.want) {
				t.Fatalf("withoutAtom(%v, %d) = (%v, %v), want (%v, %v)", tc.atoms, tc.drop, got, changed, tc.want, tc.changed)
			}
			if !slices.Equal(in, tc.atoms) {
				t.Fatalf("withoutAtom mutated input slice: got %v, want %v", in, tc.atoms)
			}
		})
	}
}

func TestXEventTakeFocusAndProtocols(t *testing.T) {
	savedBackend := theBackend
	savedXlib := xlib
	savedAtoms := xatoms
	savedGetNative, savedGetSurface := gtkWidgetGetNative, gtkNativeGetSurface
	t.Cleanup(func() {
		theBackend = savedBackend
		xlib = savedXlib
		xatoms = savedAtoms
		gtkWidgetGetNative, gtkNativeGetSurface = savedGetNative, savedGetSurface
	})

	const (
		atomProtocols   = 100
		atomTakeFocus   = 101
		atomDelete      = 102
		atomPing        = 103
		atomFrameExtent = 104
		atomNormalHints = 105
		atomWMHints     = 106
		atomTypeAtom    = 107
	)
	xatoms = map[string]uint64{
		"WM_PROTOCOLS":       atomProtocols,
		"WM_TAKE_FOCUS":      atomTakeFocus,
		"WM_DELETE_WINDOW":   atomDelete,
		"_NET_WM_PING":       atomPing,
		"_NET_FRAME_EXTENTS": atomFrameExtent,
		"WM_NORMAL_HINTS":    atomNormalHints,
		"WM_HINTS":           atomWMHints,
		"ATOM":               atomTypeAtom,
	}

	var replaced []uint64
	var changeCalls int
	currentProtocols := []uint64{atomDelete, atomTakeFocus, atomPing}

	xlib.ok = true
	xlib.errorTrapPush = func(ptr) {}
	xlib.errorTrapPop = func(ptr) int32 { return 0 }
	xlib.free = func(ptr) int32 { return 0 }
	xlib.getWindowProperty = func(_ ptr, _, prop uint64, _, _ int64, _ bool, _ uint64, _ *uint64, actualFormat *int32, nitems, _ *uint64, data *ptr) int32 {
		if prop != atomProtocols || len(currentProtocols) == 0 {
			return 1
		}
		*actualFormat = 32
		*nitems = uint64(len(currentProtocols))
		*data = ptr(unsafe.Pointer(&currentProtocols[0]))
		return 0
	}
	xlib.changeProperty = func(_ ptr, _, prop, _ uint64, _, _ int32, data unsafe.Pointer, n int32) int32 {
		if prop == atomProtocols {
			changeCalls++
			replaced = append([]uint64(nil), unsafe.Slice((*uint64)(data), n)...)
		}
		return 1
	}

	gtkWidgetGetNative = func(w ptr) ptr { return w }
	gtkNativeGetSurface = func(w ptr) ptr { return w }

	b := &Backend{
		onX11:   true,
		windows: map[int]*window{},
		x11ID:   func(s ptr) ptr { return s },
	}
	theBackend = b

	focusable := &window{b: b, id: 1, win: 1001, opts: &platform.WindowOptions{Focusable: true}}
	noFocus := &window{b: b, id: 2, win: 1002, opts: &platform.WindowOptions{Focusable: false, Panel: true}}
	noFocusTray := &window{
		b: b, id: 3, win: 1003,
		opts: &platform.WindowOptions{Focusable: true, Flyout: &platform.Flyout{Tray: &tray{}, Focusable: false}},
	}
	b.windows[1] = focusable
	b.windows[2] = noFocus
	b.windows[3] = noFocusTray

	sendClientMessage := func(xid, msgType, protocol uint64) bool {
		var ev [24]uint64
		p := unsafe.Pointer(&ev[0])
		*(*int32)(p) = xClientMessageEvent
		*(*uint64)(unsafe.Add(p, xeWindow)) = xid
		*(*uint64)(unsafe.Add(p, 40)) = msgType
		*(*int32)(unsafe.Add(p, 48)) = 32
		*(*uint64)(unsafe.Add(p, 56)) = protocol
		return xevent(0, ptr(p), 0)
	}

	if sendClientMessage(1001, atomProtocols, atomTakeFocus) {
		t.Error("WM_TAKE_FOCUS was dropped for focusable window")
	}
	if !sendClientMessage(1002, atomProtocols, atomTakeFocus) {
		t.Error("WM_TAKE_FOCUS was not dropped for DisableFocus window")
	}
	if !sendClientMessage(1003, atomProtocols, atomTakeFocus) {
		t.Error("WM_TAKE_FOCUS was not dropped for non-focusable tray flyout")
	}
	if sendClientMessage(1002, atomProtocols, atomDelete) {
		t.Error("WM_DELETE_WINDOW was dropped for DisableFocus window")
	}

	sendPropNotify := func(xid, atom uint64) {
		var ev [24]uint64
		p := unsafe.Pointer(&ev[0])
		*(*int32)(p) = xPropertyNotify
		*(*uint64)(unsafe.Add(p, xeWindow)) = xid
		*(*uint64)(unsafe.Add(p, 40)) = atom
		xevent(0, ptr(p), 0)
	}

	// Focusable window keeps WM_TAKE_FOCUS on WM_PROTOCOLS rewrite.
	sendPropNotify(1001, atomProtocols)
	if changeCalls != 0 {
		t.Fatalf("WM_PROTOCOLS modified for focusable window (%d calls)", changeCalls)
	}

	// Non-focusable window strips WM_TAKE_FOCUS and preserves the rest.
	sendPropNotify(1002, atomProtocols)
	if changeCalls != 1 || !slices.Equal(replaced, []uint64{atomDelete, atomPing}) {
		t.Fatalf("after WM_PROTOCOLS notify: calls=%d replaced=%v, want 1 / [%d %d]", changeCalls, replaced, atomDelete, atomPing)
	}

	// Once WM_TAKE_FOCUS is gone, another PropertyNotify does not rewrite.
	currentProtocols = replaced
	sendPropNotify(1002, atomProtocols)
	if changeCalls != 1 {
		t.Fatalf("WM_PROTOCOLS rewritten again when WM_TAKE_FOCUS was already absent: calls=%d", changeCalls)
	}
}
