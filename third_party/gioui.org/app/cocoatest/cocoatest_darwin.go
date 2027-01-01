// SPDX-License-Identifier: Unlicense OR MIT

//go:build darwin && !ios

package cocoatest

/*
#cgo CFLAGS: -Werror -Wno-deprecated-declarations -fobjc-arc -x objective-c
#cgo LDFLAGS: -framework AppKit -framework Carbon -framework QuartzCore -framework Metal

#include <stdint.h>
#include <stdlib.h>
#include <CoreGraphics/CoreGraphics.h>

typedef struct {
	CGFloat x, y, w, h;
} cocoatest_rect;

typedef struct {
	int fullSizeContent, titlebarTransparent, titleHidden, tabbingDisallowed;
	int buttonsHidden[3];
	cocoatest_rect buttons[3];
	cocoatest_rect container;
	cocoatest_rect frame;
	cocoatest_rect content;
	cocoatest_rect opaqueForMove;
	int hasOpaqueForMove;
	int visible, zoomed, miniaturized, fullScreen, key, appActive;
	char title[256];
	cocoatest_rect screenFrame;
	int occlusionVisible;
} cocoatest_window;

void cocoatest_state(uintptr_t view, cocoatest_window *s);
int cocoatest_hit(uintptr_t view, CGFloat x, CGFloat y, char *cls, int n);
void cocoatest_post_mouse(uintptr_t view, int down, CGFloat x, CGFloat y, int clicks);
void cocoatest_post_button(uintptr_t view, int button, int down, CGFloat x, CGFloat y, int clicks);
void cocoatest_post_moved(uintptr_t view, CGFloat x, CGFloat y);
int cocoatest_scroll_target(uintptr_t view, CGFloat x, CGFloat y, CGFloat *sx, CGFloat *sy, CGFloat *wy);
int cocoatest_post_scroll(int window, CGFloat sx, CGFloat sy, CGFloat wx, CGFloat wy, int dy, int phase, int momentum);
void cocoatest_press(uintptr_t view, int button);
void cocoatest_order_front(uintptr_t view);
void cocoatest_set_double_click(const char *v);
int cocoatest_reopen(int visible, int *handled);
void cocoatest_post_did_become_active(void);
void cocoatest_terminate(void);
int cocoatest_key_equivalent(const char *key, int mods);
void cocoatest_on_main(uintptr_t h);
void cocoatest_track(uintptr_t view);
void cocoatest_alive(int *view, int *window);
void cocoatest_toggle_full_screen(uintptr_t view);
int cocoatest_screens(cocoatest_rect *frames, cocoatest_rect *visible, int limit);
void cocoatest_set_top_left(uintptr_t view, CGFloat x, CGFloat y);
void cocoatest_zoom(uintptr_t view);
void cocoatest_post_key(uintptr_t view, int code, int mods, int direct, char *chars, char *ign, int n);
void cocoatest_trace_keys(uintptr_t view);
char *cocoatest_key_trace(void);
void cocoatest_keyboard_layout(char *out, int n);
void cocoatest_cover(void);
void cocoatest_uncover(void);
void cocoatest_post_workspace(int note);
int cocoatest_drawable_timeout(uintptr_t view);
int cocoatest_drawable_count(uintptr_t view);
void cocoatest_hold_drawables(void);
void cocoatest_release_drawables(void);
int cocoatest_held_calls(void);
void cocoatest_trace_presents(void);
void cocoatest_trace_scrolls(uintptr_t view);
char *cocoatest_scroll_trace(int *seen, int *got);
int cocoatest_take_presents(double *out, int n);
double cocoatest_now(void);
*/
import "C"

import (
	"runtime/cgo"
	"unsafe"
)

// Rect is a frame in window points, its origin at the window's top left.
type Rect struct{ X, Y, W, H float64 }

// Button is one of the window's standard buttons.
type Button int

const (
	Close Button = iota
	Minimize
	Zoom
)

// Window is what AppKit holds for a window, from its content view.
type Window struct {
	FullSizeContent     bool // NSWindowStyleMaskFullSizeContentView
	TitlebarTransparent bool
	TitleHidden         bool
	TabbingDisallowed   bool
	ButtonsHidden       [3]bool // Close, Minimize, Zoom
	Buttons             [3]Rect
	// TitlebarContainer is the buttons' title bar container (their
	// superview's superview, as Electron's WindowButtonsProxy finds it).
	TitlebarContainer Rect
	Frame             Rect // the window's size (X, Y zero)
	Content           Rect // the content view's frame in the window
	// OpaqueForMove is the view's _opaqueRectForWindowMoveWhenInTitlebar
	// (in the view, its origin at the top left) when AppKit has the hook.
	OpaqueForMove    Rect
	HasOpaqueForMove bool
	Visible          bool
	Zoomed           bool
	Miniaturized     bool
	FullScreen       bool
	Key              bool // the key window
	AppActive        bool // NSApp is the active app
	Title            string
	// ScreenFrame is the window's frame on the screen in Electron's
	// coordinates: points from the primary screen's top left, y down
	// (Clack patch, CLACK_PATCHES.md §25).
	ScreenFrame Rect
	// OcclusionVisible: the window's occlusionState has
	// NSWindowOcclusionStateVisible, some of it on a screen (Clack patch,
	// CLACK_PATCHES.md §32).
	OcclusionVisible bool
}

func rect(r C.cocoatest_rect) Rect {
	return Rect{float64(r.x), float64(r.y), float64(r.w), float64(r.h)}
}

// State reads the window of view (an NSView, Gio's AppKitViewEvent.View).
// Main thread.
func State(view uintptr) Window {
	var s C.cocoatest_window
	C.cocoatest_state(C.uintptr_t(view), &s)
	w := Window{
		FullSizeContent:     s.fullSizeContent != 0,
		TitlebarTransparent: s.titlebarTransparent != 0,
		TitleHidden:         s.titleHidden != 0,
		TabbingDisallowed:   s.tabbingDisallowed != 0,
		TitlebarContainer:   rect(s.container),
		Frame:               rect(s.frame),
		Content:             rect(s.content),
		OpaqueForMove:       rect(s.opaqueForMove),
		HasOpaqueForMove:    s.hasOpaqueForMove != 0,
		Visible:             s.visible != 0,
		Zoomed:              s.zoomed != 0,
		Miniaturized:        s.miniaturized != 0,
		FullScreen:          s.fullScreen != 0,
		Key:                 s.key != 0,
		AppActive:           s.appActive != 0,
		Title:               C.GoString(&s.title[0]),
		ScreenFrame:         rect(s.screenFrame),
		OcclusionVisible:    s.occlusionVisible != 0,
	}
	for i := range w.Buttons {
		w.ButtonsHidden[i] = s.buttonsHidden[i] != 0
		w.Buttons[i] = rect(s.buttons[i])
	}
	return w
}

// Hit is what a click at a window point lands on.
type Hit int

const (
	HitNone    Hit = iota // nothing in the window (nil)
	HitContent            // the window's content view
	HitButton             // one of the window's standard buttons
	HitOther              // another view (the title bar's own)
)

// HitTest is the view a click at (x, y) (window points from the top
// left) goes to: the window's frame view's hitTest:, as NSWindow's
// sendEvent: finds a mouse-down's target, and that view's class. Main
// thread.
func HitTest(view uintptr, x, y float64) (Hit, string) {
	var cls [128]C.char
	h := C.cocoatest_hit(C.uintptr_t(view), C.CGFloat(x), C.CGFloat(y), &cls[0], C.int(len(cls)))
	return Hit(h), C.GoString(&cls[0])
}

// PostMouse queues a left button press (down) or release at (x, y)
// (window points from the top left) with the click count, for the run
// loop to deliver through NSApp sendEvent:. Main thread.
func PostMouse(view uintptr, down bool, x, y float64, clicks int) {
	C.cocoatest_post_mouse(C.uintptr_t(view), cint(down), C.CGFloat(x), C.CGFloat(y), C.int(clicks))
}

// MouseButton is a mouse button for PostButton.
type MouseButton int

const (
	LeftButton MouseButton = iota
	RightButton
	OtherButton
)

// PostButton queues a press (down) or release of mouse button b at (x,
// y), window points from the top left, with the click count, for the run
// loop to deliver through NSApp sendEvent: (rightMouseDown: and the
// others). Posted events change no button's state in [NSEvent
// pressedMouseButtons]. Main thread.
func PostButton(view uintptr, b MouseButton, down bool, x, y float64, clicks int) {
	C.cocoatest_post_button(C.uintptr_t(view), C.int(b), cint(down), C.CGFloat(x), C.CGFloat(y), C.int(clicks))
}

// PostMoved queues a mouseMoved: at (x, y), window points from the top
// left: the pointer moving with no button down. Main thread.
func PostMoved(view uintptr, x, y float64) {
	C.cocoatest_post_moved(C.uintptr_t(view), C.CGFloat(x), C.CGFloat(y))
}

// ScrollTarget is a point of a window that a trackpad scrolls at.
type ScrollTarget struct {
	window C.int
	x, y   C.CGFloat // on the screen
	wx, wy C.CGFloat // in the window, from its top left
}

// ScrollAt is the point (x, y) of view's window, window points from the top
// left, for Post. Main thread.
func ScrollAt(view uintptr, x, y float64) ScrollTarget {
	var t ScrollTarget
	t.window = C.cocoatest_scroll_target(C.uintptr_t(view), C.CGFloat(x), C.CGFloat(y), &t.x, &t.y, &t.wy)
	t.wx = C.CGFloat(x)
	return t
}

// Post queues a trackpad's scroll step of dy pixels (AppKit's sign: positive
// shows what is above) with its CGScrollPhase and CGMomentumScrollPhase, for
// the run loop to deliver through NSApp sendEvent:. It reports whether
// AppKit took it as the window's. Any thread.
func (t ScrollTarget) Post(dy, phase, momentum int) bool {
	return C.cocoatest_post_scroll(t.window, t.x, t.y, t.wx, t.wy, C.int(dy), C.int(phase), C.int(momentum)) != 0
}

// Press clicks one of the window's standard buttons (performClick:), as
// a click on it does. Main thread.
func Press(view uintptr, b Button) { C.cocoatest_press(C.uintptr_t(view), C.int(b)) }

// OrderFront activates the app and makes the window key and front without
// going through Gio (what Clack's Dock reopen does). Main thread.
func OrderFront(view uintptr) { C.cocoatest_order_front(C.uintptr_t(view)) }

// SetDoubleClickAction sets AppleActionOnDoubleClick in the app's own
// defaults (over the global one), or removes it when set is false. Main
// thread.
func SetDoubleClickAction(v string, set bool) {
	if !set {
		C.cocoatest_set_double_click(nil)
		return
	}
	cs := C.CString(v)
	defer C.free(unsafe.Pointer(cs))
	C.cocoatest_set_double_click(cs)
}

// Reopen calls the app delegate's
// applicationShouldHandleReopen:hasVisibleWindows:, as a click on the
// Dock icon does. handled is false when the delegate has no such method.
// Main thread.
func Reopen(hasVisibleWindows bool) (ret, handled bool) {
	var h C.int
	r := C.cocoatest_reopen(cint(hasVisibleWindows), &h)
	return r != 0, h != 0
}

// Terminate sends NSApp terminate:, as the Dock's Quit, log out, restart
// and a quit Apple Event do, from the main run loop (a perform the main
// queue schedules, so the main queue stays free while terminate: waits),
// and returns at once: while the app delegate answers NSTerminateLater
// (Gio patch 58) AppKit's terminate: doesn't return until the app
// replies. Any goroutine.
func Terminate() { C.cocoatest_terminate() }

// PostDidBecomeActive posts NSApplicationDidBecomeActiveNotification, as
// AppKit does when the app comes to the front (⌘Tab, the Dock). Main
// thread.
func PostDidBecomeActive() { C.cocoatest_post_did_become_active() }

// Modifier flags for KeyEquivalent.
const (
	Cmd   = 1
	Shift = 2
	Opt   = 4
	Ctrl  = 8
)

// KeyEquivalent offers the main menu a key down for key with mods, as
// NSApp does for a key press with ⌘, and reports whether a menu item took
// it. Main thread.
func KeyEquivalent(key string, mods int) bool {
	cs := C.CString(key)
	defer C.free(unsafe.Pointer(cs))
	return C.cocoatest_key_equivalent(cs, C.int(mods)) != 0
}

// Key codes (Carbon's kVK_ANSI_* and kVK_*: where the key is, not what it
// types) for PostKey.
const (
	KeyA      = 0x00
	KeyD      = 0x02
	KeyF      = 0x03
	KeyX      = 0x07
	KeyC      = 0x08
	KeyB      = 0x0B
	KeyEscape = 0x35
	KeyLeft   = 0x7B
	KeyRight  = 0x7C
	KeyDown   = 0x7D
	KeyUp     = 0x7E
)

// PostKey queues one press of the key at code (KeyA, …) with mods (Cmd,
// Shift, Opt, Ctrl) held, as a keyboard makes it: a flagsChanged for
// each modifier going down (⌃, ⌥, ⇧, then ⌘), the key's down and up, then
// the modifiers going up. The key's characters are what the current
// keyboard layout types for it (UCKeyTranslate, as the window server
// fills them in: ⌥⇧D is "Î", ⌃D is U+0004), and its characters ignoring
// modifiers what it types with Shift alone; the arrows are AppKit's
// function-key characters, with the function and numeric-pad flags a
// real arrow key sets. The run loop delivers the events through NSApp
// sendEvent:: the key window's and the main menu's performKeyEquivalent:
// first when ⌘ is down, then the key window's first responder. It
// returns the key's characters and characters ignoring modifiers. Main
// thread.
func PostKey(view uintptr, code, mods int) (chars, ignoring string) {
	return postKey(view, code, mods, false)
}

// SendKey is PostKey without NSApp: the events go straight to the view's
// flagsChanged:, keyDown: and keyUp:, so no menu key equivalent can take
// them. Main thread.
func SendKey(view uintptr, code, mods int) (chars, ignoring string) {
	return postKey(view, code, mods, true)
}

func postKey(view uintptr, code, mods int, direct bool) (string, string) {
	var chars, ign [64]C.char
	C.cocoatest_post_key(C.uintptr_t(view), C.int(code), C.int(mods), cint(direct), &chars[0], &ign[0], C.int(len(chars)))
	return C.GoString(&chars[0]), C.GoString(&ign[0])
}

// KeyboardLayout is the current keyboard layout's input source id
// ("com.apple.keylayout.US"), which PostKey types with. Main thread.
func KeyboardLayout() string {
	var b [256]C.char
	C.cocoatest_keyboard_layout(&b[0], C.int(len(b)))
	return C.GoString(&b[0])
}

// TraceKeys records what the view's class gets of the key events from
// now on (keyDown:, keyUp:, flagsChanged:, and what its
// interpretKeyEvents: makes of them: doCommandBySelector:, insertText:),
// for KeyTrace. Once per view class. Main thread.
func TraceKeys(view uintptr) { C.cocoatest_trace_keys(C.uintptr_t(view)) }

// KeyTrace returns the calls TraceKeys recorded since the last KeyTrace,
// one per line, and forgets them. Main thread.
func KeyTrace() string {
	s := C.cocoatest_key_trace()
	if s == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(s))
	return C.GoString(s)
}

// Screen is a screen's frame and visible frame (its work area), in
// Window.ScreenFrame's coordinates (Clack patch, CLACK_PATCHES.md §25).
type Screen struct{ Frame, Visible Rect }

// Screens lists NSScreen.screens, the primary first. Main thread.
func Screens() []Screen {
	var f, v [32]C.cocoatest_rect
	n := int(C.cocoatest_screens(&f[0], &v[0], C.int(len(f))))
	ss := make([]Screen, n)
	for i := range ss {
		ss[i] = Screen{Frame: rect(f[i]), Visible: rect(v[i])}
	}
	return ss
}

// SetTopLeft moves the window's top left corner to (x, y), in
// Window.ScreenFrame's coordinates (setFrameTopLeftPoint:, as a drag of
// the window would). Main thread.
func SetTopLeft(view uintptr, x, y float64) {
	C.cocoatest_set_top_left(C.uintptr_t(view), C.CGFloat(x), C.CGFloat(y))
}

// ZoomWindow sends the window zoom:, as Window > Zoom (and an
// Option-click on the green button) does; a plain click on that button
// (Press Zoom) goes full screen. Main thread.
func ZoomWindow(view uintptr) { C.cocoatest_zoom(C.uintptr_t(view)) }

// ToggleFullScreen sends the window toggleFullScreen:, as the green
// button and View > Toggle Full Screen do. Main thread.
func ToggleFullScreen(view uintptr) { C.cocoatest_toggle_full_screen(C.uintptr_t(view)) }

// Cover puts an opaque window over every screen, above normal windows,
// so AppKit reports the windows under it occluded (Clack patch,
// CLACK_PATCHES.md §32). Uncover takes it away. Main thread.
func Cover()   { C.cocoatest_cover() }
func Uncover() { C.cocoatest_uncover() }

// WorkspaceNote is one of NSWorkspace's sleep and wake notifications.
type WorkspaceNote int

const (
	WillSleep       WorkspaceNote = iota // NSWorkspaceWillSleepNotification
	DidWake                              // NSWorkspaceDidWakeNotification
	ScreensDidSleep                      // NSWorkspaceScreensDidSleepNotification
	ScreensDidWake                       // NSWorkspaceScreensDidWakeNotification
)

// PostWorkspace posts n on NSWorkspace's notification center, as macOS
// does when the computer or its screens sleep and wake. Main thread.
func PostWorkspace(n WorkspaceNote) { C.cocoatest_post_workspace(C.int(n)) }

// DrawableTimeout is the view's CAMetalLayer's allowsNextDrawableTimeout
// (metal false: the layer isn't a CAMetalLayer). Main thread.
func DrawableTimeout(view uintptr) (timeout, metal bool) {
	r := C.cocoatest_drawable_timeout(C.uintptr_t(view))
	return r == 1, r >= 0
}

// DrawableCount is the view's CAMetalLayer's maximumDrawableCount (-1: the
// layer isn't a CAMetalLayer). Main thread.
func DrawableCount(view uintptr) int {
	return int(C.cocoatest_drawable_count(C.uintptr_t(view)))
}

// HoldDrawables makes every CAMetalLayer answer nextDrawable as it does
// when the compositor keeps all its drawables (a sleeping display keeps
// them; a waking one hands them back late): with allowsNextDrawableTimeout
// the call waits a second and gives nil, without it the call waits until
// ReleaseDrawables, and then gets a drawable. A layer's own drawables don't
// run out on a desktop that shows them: on the macOS 26 runner one gave 8
// unpresented drawables, their textures taken, without waiting. Main
// thread.
func HoldDrawables() { C.cocoatest_hold_drawables() }

// ReleaseDrawables ends HoldDrawables, waiting calls included. Any thread.
func ReleaseDrawables() { C.cocoatest_release_drawables() }

// HeldCalls is how many nextDrawable calls HoldDrawables has answered
// since it began. Any thread.
func HeldCalls() int { return int(C.cocoatest_held_calls()) }

// Present is one Metal drawable: when a frame took it and when it reached
// the screen (MTLDrawable's presentedTime, 0 when Metal gives none: never
// shown, or a virtual display), and when Metal said so, in Now's seconds.
type Present struct{ Taken, Shown, Told float64 }

// TracePresents records every drawable from here on, for TakePresents; not
// together with HoldDrawables. Main thread.
func TracePresents() { C.cocoatest_trace_presents() }

// TakePresents returns the drawables presented since the last call. Any
// thread.
func TakePresents() []Present {
	buf := make([]C.double, 3<<13)
	n := int(C.cocoatest_take_presents(&buf[0], C.int(len(buf))))
	out := make([]Present, 0, n/3)
	for i := 0; i+2 < n; i += 3 {
		out = append(out, Present{float64(buf[i]), float64(buf[i+1]), float64(buf[i+2])})
	}
	return out
}

// TraceScrolls records the scroll events the app dequeues and those view's
// class gets, for ScrollTrace. Main thread.
func TraceScrolls(view uintptr) { C.cocoatest_trace_scrolls(C.uintptr_t(view)) }

// ScrollTrace is the first events since the last call, a line each, and how
// many the app (seen) and the view (got) had. Main thread.
func ScrollTrace() (trace string, seen, got int) {
	var s, g C.int
	c := C.cocoatest_scroll_trace(&s, &g)
	defer C.free(unsafe.Pointer(c))
	return C.GoString(c), int(s), int(g)
}

// Now is CACurrentMediaTime: presentedTime's clock. Any thread.
func Now() float64 { return float64(C.cocoatest_now()) }

// Track keeps weak references to view and its window, for Alive. Main
// thread.
func Track(view uintptr) { C.cocoatest_track(C.uintptr_t(view)) }

// Alive reports whether the view and the window Track last saw still
// exist (their weak references aren't nil). Main thread.
func Alive() (view, window bool) {
	var v, w C.int
	C.cocoatest_alive(&v, &w)
	return v != 0, w != 0
}

// OnMain runs f on the main thread from the main dispatch queue (the run
// loop app.Main runs) and waits for it. Not from the main thread.
func OnMain(f func()) {
	done := make(chan struct{})
	h := cgo.NewHandle(func() {
		defer close(done)
		f()
	})
	C.cocoatest_on_main(C.uintptr_t(h))
	<-done
}

//export cocoatestRun
func cocoatestRun(h C.uintptr_t) {
	hd := cgo.Handle(h)
	f := hd.Value().(func())
	hd.Delete()
	f()
}

func cint(b bool) C.int {
	if b {
		return 1
	}
	return 0
}
