//go:build windows

package desktop

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"gioui.org/app"
	"github.com/some-du6e/clack/internal/desktop/uiatest"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Launch on login's Run value (CLACK_WINDOWS_TRAY_TESTS: it writes the
// runner user's HKCU Run key, and puts back what was there): Clack starts
// with --startup (Slack's invokedOnStartup), an older Clack's bare value
// for this exe gets the flag, another copy's value is left alone, and off
// removes it.
func TestLaunchOnLoginRunValue(t *testing.T) {
	trayShellTests(t)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if old, _, err := k.GetStringValue("Clack"); err == nil {
		t.Cleanup(func() { _ = k.SetStringValue("Clack", old) })
	} else {
		t.Cleanup(func() { _ = k.DeleteValue("Clack") })
	}
	exe, err := autostartExe()
	if err != nil {
		t.Fatal(err)
	}
	value := func() string {
		v, _, err := k.GetStringValue("Clack")
		if err != nil {
			return "<none>"
		}
		return v
	}
	want := `"` + exe + `" --startup`
	if err := SetLaunchOnLogin(true); err != nil {
		t.Fatal(err)
	}
	if got := value(); got != want || !LaunchOnLogin() {
		t.Fatalf("on: %q (%v), want %q", got, LaunchOnLogin(), want)
	}
	if err := k.SetStringValue("Clack", `"`+exe+`"`); err != nil { // an older Clack's
		t.Fatal(err)
	}
	if err := RefreshLaunchOnLogin(); err != nil {
		t.Fatal(err)
	}
	if got := value(); got != want {
		t.Errorf("refreshed: %q, want %q", got, want)
	}
	other := `"C:\Other\Clack.exe"`
	if err := k.SetStringValue("Clack", other); err != nil {
		t.Fatal(err)
	}
	if err := RefreshLaunchOnLogin(); err != nil {
		t.Fatal(err)
	}
	if got := value(); got != other {
		t.Errorf("another copy's value became %q", got)
	}
	if err := SetLaunchOnLogin(false); err != nil {
		t.Fatal(err)
	}
	if got := value(); got != "<none>" || LaunchOnLogin() {
		t.Errorf("off: %q (%v)", got, LaunchOnLogin())
	}
}

// The taskbar calls on a real Windows desktop (CLACK_WINDOWS_TASKBAR_TESTS=1,
// ci's windows-applog job), on a plain overlapped window of the test's own
// on a locked thread, as Clack makes them on Gio's window thread.
//
// What it proves: ITaskbarList3::SetOverlayIcon takes Slack's badge for a
// count and the clear (S_OK once the window's taskbar button exists), the
// icon Windows gets holds BadgeOverlay's pixels, FlashWindowEx reaches the
// shell (its HSHELL_FLASH for the window), ShowInactive shows a hidden
// window without taking the foreground and Minimize iconifies it, and the
// idle time drops on input. What it doesn't: how Explorer draws the
// overlay (the screenshots in toast-shots show it), or the flash's
// colours.

var (
	ttGetIconInfo        = user32.NewProc("GetIconInfo")
	ttGetDIBits          = gdi32.NewProc("GetDIBits")
	ttGetDC              = user32.NewProc("GetDC")
	ttReleaseDC          = user32.NewProc("ReleaseDC")
	ttIsIconic           = user32.NewProc("IsIconic")
	ttGetForeground      = user32.NewProc("GetForegroundWindow")
	ttSetWindowPos       = user32.NewProc("SetWindowPos")
	ttPeekMessage        = user32.NewProc("PeekMessageW")
	ttSendInput          = user32.NewProc("SendInput")
	ttTaskbarButtonMsgID uintptr
	ttButtonCreated      bool
)

func taskbarTests(t *testing.T) {
	t.Helper()
	if os.Getenv("CLACK_WINDOWS_TASKBAR_TESTS") == "" {
		t.Skip("CLACK_WINDOWS_TASKBAR_TESTS not set")
	}
}

func ttWndProc(hwnd, m, wp, lp uintptr) uintptr {
	if ttTaskbarButtonMsgID != 0 && m == ttTaskbarButtonMsgID {
		ttButtonCreated = true
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

// testWindow is a visible overlapped window with a taskbar button.
func testWindow(t *testing.T) uintptr {
	t.Helper()
	ttTaskbarButtonMsgID, _, _ = procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("TaskbarButtonCreated"))))
	name := windows.StringToUTF16Ptr("ClackTaskbarTest")
	wc := wndClassEx{WndProc: syscall.NewCallback(ttWndProc), ClassName: name}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	title := windows.StringToUTF16Ptr("Clack taskbar test")
	const wsOverlappedWindow, wsVisible = 0x00CF0000, 0x10000000
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow|wsVisible, 100, 100, 480, 320, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatalf("CreateWindowEx: %v", err)
	}
	t.Cleanup(func() { procDestroyWindow.Call(hwnd) })
	return hwnd
}

// flashHeard pumps the test window's messages (the flash's on and off
// toggles run on its thread, as its timer) until the shell hears hwnd's
// HSHELL_FLASH, or d passes.
func flashHeard(hook *uiatest.ShellHook, hwnd uintptr, d time.Duration) bool {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		pump(50 * time.Millisecond)
		if hook.WaitFlash(hwnd, 10*time.Millisecond) {
			return true
		}
	}
	return false
}

// pump runs the thread's messages for d.
func pump(d time.Duration) {
	var m [48]byte
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		for {
			r, _, _ := ttPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1 /* PM_REMOVE */)
			if r == 0 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTaskbarOverlayIcon(t *testing.T) {
	taskbarTests(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := testWindow(t)
	for i := 0; i < 200 && !ttButtonCreated; i++ {
		pump(50 * time.Millisecond)
	}
	t.Logf("TaskbarButtonCreated: %v", ttButtonCreated)
	for _, n := range []int{1, 42, 150} {
		if err := SetTaskbarOverlay(hwnd, n, "You have unread messages"); err != nil {
			t.Fatalf("SetTaskbarOverlay(%d): %v", n, err)
		}
		pump(300 * time.Millisecond)
		if n == 42 {
			screenshot(t, "taskbar-overlay-42")
		}
	}
	if err := SetTaskbarOverlay(hwnd, 0, "ignored"); err != nil {
		t.Fatalf("SetTaskbarOverlay(0): %v", err)
	}
	pump(300 * time.Millisecond)
	screenshot(t, "taskbar-overlay-cleared")
}

// The HICON is the overlay's pixels: GetIconInfo's colour bitmap read back
// with GetDIBits as top-down 32-bit BGRA.
func TestTaskbarOverlayHICON(t *testing.T) {
	taskbarTests(t)
	img, err := BadgeOverlay(7)
	if err != nil {
		t.Fatal(err)
	}
	icon, err := hiconFromBitmap(img)
	if err != nil {
		t.Fatal(err)
	}
	defer procDestroyIcon.Call(icon)
	var ii iconInfo
	if r, _, err := ttGetIconInfo.Call(icon, uintptr(unsafe.Pointer(&ii))); r == 0 {
		t.Fatalf("GetIconInfo: %v", err)
	}
	defer procDeleteObject.Call(uintptr(ii.Color))
	defer procDeleteObject.Call(uintptr(ii.Mask))
	hdr := bitmapV5Header{Width: 16, Height: -16, Planes: 1, BitCount: 32}
	hdr.Size = 40 // a BITMAPINFOHEADER
	px := make([]byte, 16*16*4)
	dc, _, _ := ttGetDC.Call(0)
	defer ttReleaseDC.Call(0, dc)
	if r, _, err := ttGetDIBits.Call(dc, uintptr(ii.Color), 0, 16, uintptr(unsafe.Pointer(&px[0])), uintptr(unsafe.Pointer(&hdr)), 0); r != 16 {
		t.Fatalf("GetDIBits: %d %v", r, err)
	}
	for i := 0; i < 16*16; i++ {
		s := img.Pix[i*4:]
		d := px[i*4:]
		if d[0] != s[2] || d[1] != s[1] || d[2] != s[0] || d[3] != s[3] {
			t.Fatalf("pixel %d: icon BGRA %v, overlay RGBA %v", i, d[:4], s[:4])
		}
	}
}

// FlashFrame reaches the shell; ShowInactive and Minimize are the
// "idle" flash's revive of a window hidden to the tray.
func TestTaskbarFlashAndRevive(t *testing.T) {
	taskbarTests(t)
	hook, err := uiatest.StartShellHook()
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := testWindow(t)
	pump(time.Second)
	t.Logf("the test window %#x; shell hook messages so far: %v", hwnd, hook.Seen())

	Minimize(hwnd) // not the active window any more: the button flashes
	pump(300 * time.Millisecond)
	if r, _, _ := ttIsIconic.Call(hwnd); r == 0 {
		t.Fatal("Minimize didn't iconify the window")
	}
	hook.Drain()
	FlashFrame(hwnd, true)
	if !flashHeard(hook, hwnd, 5*time.Second) {
		t.Fatalf("no HSHELL_FLASH for the window after FlashFrame(true); the shell hook heard %v", hook.Seen())
	}
	FlashFrame(hwnd, false)
	pump(200 * time.Millisecond)
	screenshot(t, "taskbar-flash-stopped")

	// hidden the way Gio patch 13 hides (SWP_HIDEWINDOW | SWP_NOACTIVATE …)
	ttSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0080|0x0010|0x0002|0x0200|0x0001|0x0004)
	pump(200 * time.Millisecond)
	if WindowVisible(hwnd) {
		t.Fatal("WindowVisible after SWP_HIDEWINDOW")
	}
	fg, _, _ := ttGetForeground.Call()
	ShowInactive(hwnd)
	Minimize(hwnd)
	pump(300 * time.Millisecond)
	if !WindowVisible(hwnd) {
		t.Fatal("ShowInactive left the window hidden")
	}
	if r, _, _ := ttIsIconic.Call(hwnd); r == 0 {
		t.Fatal("the revived window isn't minimized")
	}
	if now, _, _ := ttGetForeground.Call(); now == hwnd && fg != hwnd {
		t.Fatal("ShowInactive took the foreground")
	}
	hook.Drain()
	FlashFrame(hwnd, true)
	if !flashHeard(hook, hwnd, 5*time.Second) {
		t.Fatalf("no HSHELL_FLASH for the revived window; the shell hook heard %v", hook.Seen())
	}
	pump(500 * time.Millisecond)
	screenshot(t, "taskbar-flash-revived")
	FlashFrame(hwnd, false)
}

type mouseInput struct {
	Type      uint32
	_         uint32
	Dx, Dy    int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	Extra     uintptr
}

// SystemIdleTime counts from the last input: a zero mouse move resets it.
func TestSystemIdleTime(t *testing.T) {
	taskbarTests(t)
	before := SystemIdleTime()
	in := mouseInput{Type: 0 /* INPUT_MOUSE */, Flags: 0x0001 /* MOUSEEVENTF_MOVE */}
	if r, _, err := ttSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in)); r != 1 {
		t.Skipf("SendInput: %v (idle %d s)", err, before)
	}
	time.Sleep(100 * time.Millisecond)
	if n := SystemIdleTime(); n > 1 {
		t.Fatalf("idle %d s right after input (before: %d)", n, before)
	}
	time.Sleep(2100 * time.Millisecond)
	if n := SystemIdleTime(); n < 2 {
		t.Fatalf("idle %d s after 2.1 s without input", n)
	}
	t.Logf("idle before the input: %d s", before)
}

// The notification-area icon's states, menu and clicks (tray_windows.go).
// TestTrayIconFromICO and TestTrayMenuItems need no shell; TestTrayShell
// (CLACK_WINDOWS_TRAY_TESTS, ci's windows-shell job) runs the icon on the
// runner's taskbar and drives it through UI Automation.

var (
	ttGetMenuItemCount = user32.NewProc("GetMenuItemCount")
	ttGetMenuItemInfoW = user32.NewProc("GetMenuItemInfoW")
	ttGetObjectW       = gdi32.NewProc("GetObjectW")
)

func trayShellTests(t *testing.T) {
	t.Helper()
	if os.Getenv("CLACK_WINDOWS_TRAY_TESTS") == "" {
		t.Skip("CLACK_WINDOWS_TRAY_TESTS not set")
	}
}

// trayICO is one of assets/icon's tray .ico files.
func trayICO(t *testing.T, state TrayState) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "assets", "icon", "clack-tray-"+string(state)+".ico"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// icoEntryBGRA is the .ico's n-px DIB entry as top-down BGRA.
func icoEntryBGRA(t *testing.T, ico []byte, n int) []byte {
	t.Helper()
	count := int(binary.LittleEndian.Uint16(ico[4:]))
	for i := 0; i < count; i++ {
		e := ico[6+16*i:]
		w := int(e[0])
		if w == 0 {
			w = 256
		}
		if w != n {
			continue
		}
		off := binary.LittleEndian.Uint32(e[12:])
		dib := ico[off:]
		hs := binary.LittleEndian.Uint32(dib)
		px := dib[hs : hs+uint32(n*n*4)]
		out := make([]byte, len(px))
		for y := 0; y < n; y++ { // bottom-up in the file
			copy(out[y*n*4:(y+1)*n*4], px[(n-1-y)*n*4:(n-y)*n*4])
		}
		return out
	}
	t.Fatalf("no %d px entry", n)
	return nil
}

type bitmapInfo struct {
	Type, Width, Height, WidthBytes int32
	Planes, BitsPixel               uint16
	Bits                            uintptr
}

// hiconBGRA reads an HICON's colour bitmap back as top-down BGRA.
func hiconBGRA(t *testing.T, icon windows.Handle) (int, []byte) {
	t.Helper()
	var ii iconInfo
	if r, _, err := ttGetIconInfo.Call(uintptr(icon), uintptr(unsafe.Pointer(&ii))); r == 0 {
		t.Fatalf("GetIconInfo: %v", err)
	}
	defer procDeleteObject.Call(uintptr(ii.Color))
	defer procDeleteObject.Call(uintptr(ii.Mask))
	var bm bitmapInfo
	ttGetObjectW.Call(uintptr(ii.Color), unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
	n := int(bm.Width)
	hdr := bitmapV5Header{Width: int32(n), Height: -int32(n), Planes: 1, BitCount: 32}
	hdr.Size = 40
	px := make([]byte, n*n*4)
	dc, _, _ := ttGetDC.Call(0)
	defer ttReleaseDC.Call(0, dc)
	if r, _, err := ttGetDIBits.Call(dc, uintptr(ii.Color), 0, uintptr(n), uintptr(unsafe.Pointer(&px[0])), uintptr(unsafe.Pointer(&hdr)), 0); int(r) != n {
		t.Fatalf("GetDIBits: %d %v", r, err)
	}
	return n, px
}

// iconFromICO is LoadImage from the .ico at a size: for each size Slack's
// tray icons carry (SM_CXSMICON at 100, 125, 150 and 200%) the entry of
// that size, pixel for pixel; a size without one is the nearest scaled.
func TestTrayIconFromICO(t *testing.T) {
	for _, s := range []TrayState{TrayRest, TrayUnread, TrayHighlight} {
		ico := trayICO(t, s)
		for _, n := range []int{16, 20, 24, 32} {
			h, err := iconFromICO(ico, n)
			if err != nil {
				t.Fatalf("%s %d: %v", s, n, err)
			}
			got, px := hiconBGRA(t, h)
			procDestroyIcon.Call(uintptr(h))
			if got != n {
				t.Fatalf("%s %d: the icon is %d px", s, n, got)
			}
			want := icoEntryBGRA(t, ico, n)
			for i := 0; i < len(want); i += 4 {
				if px[i] != want[i] || px[i+1] != want[i+1] || px[i+2] != want[i+2] || px[i+3] != want[i+3] {
					t.Fatalf("%s %d: pixel %d is %v, the .ico's %v", s, n, i/4, px[i:i+4], want[i:i+4])
				}
			}
		}
		h, err := iconFromICO(ico, 40)
		if err != nil {
			t.Fatalf("%s 40: %v", s, err)
		}
		if got, _ := hiconBGRA(t, h); got != 40 {
			t.Errorf("%s 40: %d px, want the 32 px entry scaled to 40", s, got)
		}
		procDestroyIcon.Call(uintptr(h))
	}
	if _, err := iconFromICO([]byte("not an icon"), 16); err == nil {
		t.Error("iconFromICO took bytes that aren't an .ico")
	}
}

// menuDump is buildMenu's menu read back with GetMenuItemInfoW: one line
// per item, "(o)" a checked radio item, "[x]"/"[ ]" a checked/unchecked
// plain item's check, "~" greyed, "-" a separator, "#n" the command.
func menuDump(t *testing.T, h uintptr, indent string) string {
	t.Helper()
	n, _, _ := ttGetMenuItemCount.Call(h)
	var b strings.Builder
	for i := 0; i < int(int32(n)); i++ {
		buf := make([]uint16, 256)
		mi := menuItemInfo{Mask: miimFType | miimState | miimID | miimString | miimSubmenu, TypeData: &buf[0], Cch: uint32(len(buf))}
		mi.Size = uint32(unsafe.Sizeof(mi))
		if r, _, err := ttGetMenuItemInfoW.Call(h, uintptr(i), 1, uintptr(unsafe.Pointer(&mi))); r == 0 {
			t.Fatalf("GetMenuItemInfoW(%d): %v", i, err)
		}
		if mi.Type&mftSeparator != 0 {
			b.WriteString(indent + "-\n")
			continue
		}
		mark := ""
		switch {
		case mi.Type&mftRadio != 0 && mi.State&mfsChecked != 0:
			mark = "(o) "
		case mi.Type&mftRadio != 0:
			mark = "( ) "
		case mi.State&mfsChecked != 0:
			mark = "[x] "
		}
		grey := ""
		if mi.State&mfsDisabled != 0 {
			grey = "~"
		}
		label := strings.ReplaceAll(windows.UTF16ToString(buf), "\t", " <tab> ")
		if mi.SubMenu != 0 {
			fmt.Fprintf(&b, "%s%s%s%s >\n%s", indent, grey, mark, label, menuDump(t, mi.SubMenu, indent+"  "))
			continue
		}
		fmt.Fprintf(&b, "%s%s%s%s #%d\n", indent, grey, mark, label, mi.ID)
	}
	return b.String()
}

// buildMenu makes Electron's item types as a native menu: labels with
// their mnemonics and accelerators, a checkbox, radio items checked and
// not, greyed plain items, separators and a submenu, and each command's
// number runs that item.
func TestTrayMenuItems(t *testing.T) {
	ran := map[string]int{}
	do := func(k string) func() { return func() { ran[k]++ } }
	items := []TrayMenuItem{
		{Label: "Fake Workspace", Do: do("team")},
		{Sep: true},
		{Label: "&Launch Control", Sub: []TrayMenuItem{
			{Label: "&Launch on Login", Check: true, Checked: true, Do: do("login")},
			{Sep: true},
			{Label: "Show Clack &Immediately", Radio: true, Checked: false, Do: do("show")},
			{Label: "Keep in &Background", Radio: true, Checked: true, Do: do("bg")},
		}},
		{Label: "&Launch Control", Sub: []TrayMenuItem{
			{Label: "&Launch on Login", Check: true, Do: do("login2")},
			{Label: "Keep in &Background", Checked: true, Disabled: true, Do: do("bg2")},
		}},
		{Label: "&Preferences", Accel: "Ctrl+,", Do: do("prefs")},
		{Label: "&Quit", Accel: "Ctrl+Q", Do: do("quit")},
	}
	var cmds []func()
	h, err := buildMenu(items, &cmds)
	if err != nil {
		t.Fatal(err)
	}
	defer procDestroyMenu.Call(h)
	got := menuDump(t, h, "")
	want := `Fake Workspace #1
-
&Launch Control >
  [x] &Launch on Login #2
  -
  ( ) Show Clack &Immediately #3
  (o) Keep in &Background #4
&Launch Control >
  &Launch on Login #5
  ~Keep in &Background #6
&Preferences <tab> Ctrl+, #7
&Quit <tab> Ctrl+Q #8
`
	if got != want {
		t.Fatalf("menu\n%s\nwant\n%s", got, want)
	}
	if len(cmds) != 8 {
		t.Fatalf("%d commands", len(cmds))
	}
	for i, k := range []string{"team", "login", "show", "bg", "login2", "bg2", "prefs", "quit"} {
		cmds[i]()
		if ran[k] != 1 {
			t.Errorf("command %d ran %v", i+1, ran)
		}
	}
}

// The icon on the runner's notification area: StartTray adds it, SetImage
// swaps the state icons (NIM_MODIFY with the .ico's HICON for
// SM_CXSMICON), the tooltip reaches the shell (UI Automation finds the
// icon by it, in the overflow if Windows put it there), a left button
// press is the click, and a right one opens the menu, whose item UI
// Automation invokes.
func TestTrayShell(t *testing.T) {
	trayShellTests(t)
	clicks := make(chan struct{}, 4)
	icons := TrayIcons{TrayRest: trayICO(t, TrayRest), TrayUnread: trayICO(t, TrayUnread), TrayHighlight: trayICO(t, TrayHighlight)}
	tr, err := StartTray("No unread messages", icons, func() { clicks <- struct{}{} })
	if err != nil {
		t.Fatalf("StartTray: %v", err)
	}
	defer tr.Close()
	cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	t.Logf("SM_CXSMICON %d", cx)
	shown := func() windows.Handle {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return tr.nid.Icon
	}
	for _, s := range []TrayState{TrayUnread, TrayHighlight, TrayRest} {
		tr.SetImage(s)
		deadline := time.Now().Add(5 * time.Second)
		for {
			tr.mu.Lock()
			h, ok := tr.hicons[s]
			tr.mu.Unlock()
			if ok && shown() == h {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the tray's icon is %#x", s, shown())
			}
			time.Sleep(20 * time.Millisecond)
		}
		tr.mu.Lock()
		h := tr.hicons[s]
		tr.mu.Unlock()
		n, px := hiconBGRA(t, h)
		want := icoEntryBGRA(t, icons[s], n)
		if string(px) != string(want) {
			t.Errorf("%s: the icon's %d px pixels aren't the .ico's", s, n)
		}
	}

	tip := "You have 3 notifications"
	tr.SetTooltip(tip)
	tr.SetImage(TrayHighlight)
	isIcon := func(e uiatest.Element) bool { return strings.Contains(e.Name, tip) }
	el, err := uiatest.Find(isIcon, 5*time.Second)
	if err != nil {
		// Windows 11 puts a new icon in the overflow: open it
		if o, err := uiatest.Act(func(e uiatest.Element) bool {
			n := strings.ToLower(e.Name)
			return strings.Contains(n, "show hidden icons") || strings.Contains(n, "notification chevron")
		}, 5*time.Second); err != nil {
			t.Logf("no overflow button: %v", err)
		} else {
			t.Logf("opened the overflow: %s", o)
		}
		el, err = uiatest.Find(isIcon, 10*time.Second)
	}
	if err != nil {
		t.Errorf("UI Automation found no icon named %q: %v\n%s", tip, err, trayDump())
	} else {
		t.Logf("the icon: %s", el)
	}
	screenshot(t, "tray-highlight")

	// a left button press is 'click'
	hwnd := uintptr(tr.hwnd)
	procPostMessageW.Call(hwnd, wmTrayCB, notifyIconUID, wmLButtonDown)
	select {
	case <-clicks:
	case <-time.After(5 * time.Second):
		t.Fatal("WM_LBUTTONDOWN: no click")
	}
	procPostMessageW.Call(hwnd, wmTrayCB, notifyIconUID, wmLButtonDbl)
	select {
	case <-clicks:
		t.Error("WM_LBUTTONDBLCLK clicked again (Electron's double-click, which Slack doesn't use)")
	case <-time.After(500 * time.Millisecond):
	}

	// a right button press opens the menu; invoking an item runs it
	var mu sync.Mutex
	var chose []string
	pick := func(k string) func() {
		return func() { mu.Lock(); chose = append(chose, k); mu.Unlock() }
	}
	tr.SetMenu([]TrayMenuItem{
		{Label: "Fake Workspace", Do: pick("team")},
		{Sep: true},
		{Label: "&Launch Control", Sub: []TrayMenuItem{{Label: "&Launch on Login", Check: true, Do: pick("login")}}},
		{Label: "&Preferences", Accel: "Ctrl+,", Do: pick("prefs")},
		{Sep: true},
		{Label: "&Quit", Accel: "Ctrl+Q", Do: pick("quit")},
	})
	procPostMessageW.Call(hwnd, wmTrayCB, notifyIconUID, wmRButtonDown)
	isItem := func(name string) func(uiatest.Element) bool {
		return func(e uiatest.Element) bool { return e.Control == 50011 && strings.HasPrefix(e.Name, name) } // UIA_MenuItemControlTypeId
	}
	if _, err := uiatest.Find(isItem("Fake Workspace"), 10*time.Second); err != nil {
		t.Fatalf("the menu didn't open: %v\n%s", err, trayDump())
	}
	screenshot(t, "tray-menu")
	if _, err := uiatest.Act(isItem("Preferences"), 5*time.Second); err != nil {
		t.Fatalf("invoking Preferences: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := strings.Join(chose, ",")
		mu.Unlock()
		if got == "prefs" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("items run: %q, want prefs", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// trayDump lists the taskbar's and the menus' elements, for a failure.
func trayDump() string {
	var b strings.Builder
	n := 0
	_, _ = uiatest.Find(func(e uiatest.Element) bool {
		w := strings.ToLower(e.Window + " " + e.Class)
		if (strings.Contains(w, "taskbar") || strings.Contains(w, "tray") || strings.Contains(w, "overflow") || e.Class == "#32768") && n < 200 {
			fmt.Fprintf(&b, "  %s\n", e)
			n++
		}
		return false
	}, 0)
	return b.String()
}

// NOTIFYICONDATAW's size for this architecture (shellapi.h with
// NTDDI_VERSION >= Vista: 976 bytes on 64-bit, 956 on 32-bit).
func TestNotifyIconDataSize(t *testing.T) {
	want := uintptr(976)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 956
	}
	if got := unsafe.Sizeof(notifyIconData{}); got != want {
		t.Errorf("notifyIconData is %d bytes, want %d", got, want)
	}
	n := notifyIconData{}
	if off := unsafe.Offsetof(n.BalloonIcon); off != want-unsafe.Sizeof(uintptr(0)) {
		t.Errorf("hBalloonIcon at %d", off)
	}
}

// The RunFromTray notice as Electron's Tray.displayBalloon sends it, on a
// real notification area (CLACK_WINDOWS_TRAY_TESTS, ci's windows-applog
// job): Shell_NotifyIcon(NIM_ADD) and then NIM_MODIFY with NIF_INFO
// succeed, with NIIF_USER | NIIF_LARGE_ICON, the app's large icon and
// uTimeout 0, and a later tooltip change doesn't send NIF_INFO again
// (the balloon would come back). It proves the shell took the call; it
// can't see the toast Windows 11 turns it into.
func TestTrayBalloon(t *testing.T) {
	if os.Getenv("CLACK_WINDOWS_TRAY_TESTS") == "" {
		t.Skip("CLACK_WINDOWS_TRAY_TESTS not set")
	}
	tr, err := StartTray("Clack test", nil, nil)
	if err != nil {
		t.Fatalf("StartTray: %v", err)
	}
	defer tr.Close()
	title := "Why didn’t Clack quit?"
	content := "Clack’s set to stay running in the notification area. To change this, visit Preferences > Advanced."
	if err := tr.Balloon(title, content); err != nil {
		t.Fatalf("Balloon: %v", err)
	}
	tr.mu.Lock()
	n := tr.balloon
	tip := tr.nid
	tr.mu.Unlock()
	if n.Flags != nifInfo {
		t.Errorf("uFlags %#x, want NIF_INFO", n.Flags)
	}
	if n.InfoFlags != niifUser|niifLargeIcon {
		t.Errorf("dwInfoFlags %#x, want NIIF_USER|NIIF_LARGE_ICON", n.InfoFlags)
	}
	if n.BalloonIcon == 0 || n.Version != 0 {
		t.Errorf("hBalloonIcon %#x, uTimeout %d", n.BalloonIcon, n.Version)
	}
	if got := windows.UTF16ToString(n.InfoTitle[:]); got != title {
		t.Errorf("szInfoTitle %q", got)
	}
	if got := windows.UTF16ToString(n.Info[:]); got != content {
		t.Errorf("szInfo %q", got)
	}
	if n.Wnd != tip.Wnd || n.ID != tip.ID {
		t.Errorf("the balloon names icon %v/%d, the tray is %v/%d", n.Wnd, n.ID, tip.Wnd, tip.ID)
	}
	if tip.Flags&nifInfo != 0 {
		t.Error("the icon's own data has NIF_INFO: every tooltip change would show the balloon again")
	}
	tr.SetTooltip("Clack test 2")
}

// putUTF16 cuts like wcslcpy: the NUL always fits.
func TestPutUTF16(t *testing.T) {
	var b [4]uint16
	putUTF16(b[:], "abcdef")
	if got := windows.UTF16ToString(b[:]); got != "abc" || b[3] != 0 {
		t.Errorf("got %q %v", got, b)
	}
}

// Windows ending the session sends every top-level window
// WM_QUERYENDSESSION, then WM_ENDSESSION, and ends the process once those
// return: the tray's hidden window answers yes and hands OnSessionEnd the
// reason, which Clack logs as its exit line before it goes. A cancelled
// end (WM_ENDSESSION with FALSE) says nothing.
func TestTraySessionEnd(t *testing.T) {
	if os.Getenv("CLACK_WINDOWS_TRAY_TESTS") == "" {
		t.Skip("CLACK_WINDOWS_TRAY_TESTS not set")
	}
	// an earlier test's Close posts WM_CLOSE: its tray thread lets go a
	// moment later
	var tr *Tray
	var err error
	for deadline := time.Now().Add(10 * time.Second); ; {
		if tr, err = StartTray("Clack test", nil, nil); err != errTrayAlreadyRunning || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("StartTray: %v", err)
	}
	defer tr.Close()
	got := make(chan string, 4)
	tr.OnSessionEnd(func(why string) { got <- why })
	tr.mu.Lock()
	hwnd := uintptr(tr.hwnd)
	tr.mu.Unlock()
	const closeApp, logoff = 0x1, 0x80000000
	if r, _, _ := procSendMessageW.Call(hwnd, wmQueryEndSess, 0, logoff); r != 1 {
		t.Errorf("WM_QUERYENDSESSION answered %d, want TRUE", r)
	}
	procSendMessageW.Call(hwnd, wmEndSession, 0, logoff) // cancelled
	for _, c := range []struct {
		lp   uintptr
		want string
	}{
		{logoff, "Windows is signing the user out (WM_ENDSESSION)"},
		{0, "Windows is shutting down or restarting (WM_ENDSESSION)"},
		{closeApp, "an installer or update is replacing Clack's files (Windows Restart Manager closed it) (WM_ENDSESSION)"},
	} {
		procSendMessageW.Call(hwnd, wmEndSession, 1, c.lp)
		select {
		case why := <-got:
			if why != c.want {
				t.Errorf("lParam %#x: %q, want %q", c.lp, why, c.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("lParam %#x: OnSessionEnd wasn't called", c.lp)
		}
	}
	select {
	case why := <-got:
		t.Errorf("an extra call: %q (the cancelled end?)", why)
	default:
	}
}

// The jump list on the runner (CLACK_WINDOWS_TRAY_TESTS, ci's
// windows-shell job), for a scratch app id: SetJumpList commits Slack's
// two custom categories, the shell saves them (its
// CustomDestinations\*.customDestinations-ms file holds the categories'
// names, the tasks' titles and arguments), an empty category is left out,
// nothing counts as removed, a description over 260 characters fails
// that task, and DeleteJumpList clears it.

const jumpListTestID = "io.github.some-du6e.clack.jumplist-test"

// utf16le is s as the shell's files store strings.
func utf16le(s string) []byte {
	u := windows.StringToUTF16(s)
	b := make([]byte, 0, 2*len(u))
	for _, c := range u[:len(u)-1] {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

// customDestinations is the newest .customDestinations-ms file changed
// since since that holds marker, or nil.
func customDestinations(t *testing.T, since time.Time, marker string) []byte {
	t.Helper()
	dir := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Recent", "CustomDestinations")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Logf("%s: %v", dir, err)
		return nil
	}
	m := utf16le(marker)
	var best []byte
	var bestAt time.Time
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil || fi.ModTime().Before(since) || !strings.HasSuffix(e.Name(), ".customDestinations-ms") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil || !bytes.Contains(b, m) {
			continue
		}
		if fi.ModTime().After(bestAt) {
			best, bestAt = b, fi.ModTime()
		}
	}
	return best
}

func TestJumpList(t *testing.T) {
	trayShellTests(t)
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, registry.QUERY_VALUE); err == nil {
		v, _, err := k.GetIntegerValue("Start_TrackDocs")
		t.Logf("Start_TrackDocs (recent items in Jump Lists): %d %v", v, err)
		k.Close()
	}
	t.Cleanup(func() { _ = DeleteJumpList(jumpListTestID) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	team := fmt.Sprintf("T0JL%d", time.Now().UnixNano()%1e9)
	open := "slack://open?team=" + team
	cats := func(withTeam bool) []JumpListCategory {
		var items []JumpListTask
		if withTeam {
			items = append(items, JumpListTask{Title: "Fake Workspace", Description: "Fake Workspace", Program: exe, Args: open, IconPath: exe})
		}
		return []JumpListCategory{
			{Name: "Workspaces", Items: items},
			{Name: "Tasks", Items: []JumpListTask{{Title: "Move Clack to Current Display", Description: "Move the Clack window to the current display",
				Program: exe, Args: "slack://app/?action=reset-window", IconPath: exe, IconIndex: -2}}},
		}
	}
	since := time.Now().Add(-2 * time.Second)
	if err := SetJumpList(jumpListTestID, cats(true)); err != nil {
		t.Fatalf("SetJumpList: %v", err)
	}
	var file []byte
	for i := 0; i < 50 && file == nil; i++ {
		file = customDestinations(t, since, open)
		if file == nil {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if file == nil {
		t.Fatalf("no CustomDestinations file holds %q", open)
	}
	for _, s := range []string{"Workspaces", "Fake Workspace", "Tasks", "Move Clack to Current Display", "slack://app/?action=reset-window", exe} {
		if !bytes.Contains(file, utf16le(s)) {
			t.Errorf("the saved list has no %q", s)
		}
	}
	removed, err := JumpListRemoved(jumpListTestID)
	if err != nil || len(removed) != 0 {
		t.Errorf("JumpListRemoved: %v %v, want none", removed, err)
	}

	// no workspace: only Tasks
	since = time.Now().Add(-time.Second)
	if err := SetJumpList(jumpListTestID, cats(false)); err != nil {
		t.Fatalf("SetJumpList without a workspace: %v", err)
	}
	var again []byte
	for i := 0; i < 50 && again == nil; i++ {
		again = customDestinations(t, since, "slack://app/?action=reset-window")
		if again == nil {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if again == nil {
		t.Fatal("the list without a workspace wasn't saved")
	}
	if bytes.Contains(again, utf16le(open)) || bytes.Contains(again, utf16le("Workspaces")) {
		t.Error("an empty Workspaces category is in the list")
	}

	// Electron refuses a description over 260 characters; the rest commits
	long := cats(true)
	long[0].Items[0].Description = strings.Repeat("x", 261)
	err = SetJumpList(jumpListTestID, long)
	if err == nil || !strings.Contains(err.Error(), "260") {
		t.Errorf("a 261-character description: %v", err)
	}

	if err := DeleteJumpList(jumpListTestID); err != nil {
		t.Errorf("DeleteJumpList: %v", err)
	}
}

var procPostThreadMessageW = user32.NewProc("PostThreadMessageW")

const wmGetIcon = 0x007F // wmApp is tray_windows.go's

// iconAlive reports whether h is an icon Windows still holds (one freed
// isn't), freeing the bitmaps GetIconInfo copies out (taskbar_windows.go's
// iconInfo, tray_shell_windows_test.go's ttGetIconInfo).
func iconAlive(h uintptr) bool {
	var ii iconInfo
	r, _, _ := ttGetIconInfo.Call(h, uintptr(unsafe.Pointer(&ii)))
	if ii.Mask != 0 {
		procDeleteObject.Call(uintptr(ii.Mask))
	}
	if ii.Color != 0 {
		procDeleteObject.Call(uintptr(ii.Color))
	}
	return r != 0
}

// testIconWindow is a top-level window of the test's own, its class with
// no icon (DefWindowProcW its window procedure), on a thread of its own
// pumping messages; done destroys it.
func testIconWindow(t *testing.T) (hwnd uintptr, done func()) {
	t.Helper()
	type made struct {
		hwnd, tid uintptr
		err       error
	}
	ch := make(chan made, 1)
	go func() {
		runtime.LockOSThread()
		cls, _ := windows.UTF16PtrFromString("ClackIconTest")
		inst, _, _ := procGetModuleHandleW.Call(0)
		wc := wndClassEx{WndProc: procDefWindowProcW.Addr(), Instance: windows.Handle(inst), ClassName: cls}
		wc.Size = uint32(unsafe.Sizeof(wc))
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))) // a second test run finds it registered
		h, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(cls)),
			wsOverlapped, 0, 0, 64, 64, 0, 0, inst, 0)
		ch <- made{h, uintptr(windows.GetCurrentThreadId()), err}
		if h == 0 {
			return
		}
		var m msg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			if m.Message == wmApp && m.Wnd == 0 { // done: the window goes on its own thread
				procDestroyWindow.Call(h)
				return
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	w := <-ch
	if w.hwnd == 0 {
		t.Fatalf("no test window: %v", w.err)
	}
	return w.hwnd, func() { procPostThreadMessageW.Call(w.tid, wmApp, 0, 0) }
}

func testWinIconPNG(t *testing.T, size int, c color.NRGBA) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, size, size))
	for i := 0; i < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestSetAppIconWindows: a plugin's app icon on Windows (Slick's window
// setIcon: CustomAppIcon) is the window's big and small icons
// (WM_SETICON), set from a goroutine of its own. Changes in a row free
// each icon only once WM_SETICON has handed it back as the one it
// replaced: the icons the window shows are alive, and they're the only
// ones left. nil puts the class's (the exe's) back and frees the last.
func TestSetAppIconWindows(t *testing.T) {
	hwnd, done := testIconWindow(t)
	defer done()
	get := func(kind uintptr) uintptr {
		r, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, kind, 0)
		return r
	}
	settled := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			winIcon.mu.Lock()
			idle := !winIcon.sending && !winIcon.dirty
			winIcon.mu.Unlock()
			if idle && cond() {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	SetWindowIcon(app.Win32ViewEvent{HWND: hwnd})
	if get(iconBig) != 0 || get(iconSmall) != 0 {
		t.Fatal("the test window has icons before any was set")
	}
	SetAppIcon(testWinIconPNG(t, 512, color.NRGBA{R: 0xff, A: 0xff}))
	settled("the plugin's icons", func() bool { return get(iconBig) != 0 && get(iconSmall) != 0 })

	for i, c := range []color.NRGBA{{G: 0xff, A: 0xff}, {B: 0xff, A: 0xff}, {R: 0xff, G: 0xff, A: 0xff}, {A: 0xff}} {
		SetAppIcon(testWinIconPNG(t, 64+16*i, c))
	}
	settled("the last of four changes in a row", func() bool { return get(iconBig) != 0 && get(iconSmall) != 0 })
	big, small := get(iconBig), get(iconSmall)
	if !iconAlive(big) || !iconAlive(small) {
		t.Errorf("an icon the window shows was freed (big %v, small %v)", iconAlive(big), iconAlive(small))
	}
	winIcon.mu.Lock()
	left := len(winIcon.ours)
	shown := winIcon.ours[big] && winIcon.ours[small]
	winIcon.mu.Unlock()
	if left != 2 || !shown {
		t.Errorf("%d icons left unfreed (the shown pair among them %v), want just the pair the window shows", left, shown)
	}

	SetAppIcon(nil)
	settled("the class's icon again", func() bool { return get(iconBig) == 0 && get(iconSmall) == 0 })
	winIcon.mu.Lock()
	left = len(winIcon.ours)
	winIcon.mu.Unlock()
	if left != 0 || iconAlive(big) {
		t.Errorf("after nil: %d icons unfreed, the last shown still alive %v", left, iconAlive(big))
	}
	SetWindowIcon(app.Win32ViewEvent{}) // the window going
}

// Focus Assist on the runner (CLACK_WINDOWS_TRAY_TESTS, ci's
// windows-shell job): the WNF state reads, and the whole check answers
// well inside Slack's 2 s. The WNF state and IQuietHoursSettings needn't
// agree: Windows 11's Do not disturb (on by default on the runner) sets
// the state to priority only while the settings' profile stays
// Unrestricted, and the state is what Windows applies (and Slack reads
// first). With
// CLACK_WINDOWS_FOCUS_ASSIST_TESTS (it changes the runner user's Do not
// disturb) each profile set through IQuietHoursSettings shows in the WNF
// state, FocusAssist and FocusAssistActive (a9), and Clack among the
// priority-only profile's apps counts as priority. All of it is put back.
//
// On Windows Server 2025 a Do not disturb switch can crash the service
// behind IQuietHoursSettings (WpnUserService, restarted after 1 to 8 s):
// the next call fails with an RPC error, and a switch or an allowed app
// made just before the crash can be lost without one (isPriority read 0
// after an AddAllowedApp that had succeeded, ci 2026-11-14). So every
// change is made again until the state reads back, the checks that ask
// the service wait for its answer, and the service staying gone (an RPC
// error past 30 s) skips the test as the runner's: Clack's reads are
// what's tested, not the service. TestFocusAssistActiveCachesLikeSlack
// covers the cache and a9 without the OS.

const quietHoursUnrestricted = "Microsoft.QuietHoursProfile.Unrestricted"

const (
	vtQHSettingsPutUserSelectedProfile = 4  // IQuietHoursSettings
	vtQHProfileAddAllowedApp           = 12 // IQuietHoursProfile
	vtQHProfileRemoveAllowedApp        = 13
)

func resetFocusAssistCache() {
	focusAssist.Lock()
	focusAssist.at = time.Time{}
	focusAssist.Unlock()
}

func TestFocusAssistRead(t *testing.T) {
	trayShellTests(t)
	start := time.Now()
	wnf, com := focusAssistWNF(), focusAssistCOM()
	mode, prio := FocusAssist(), FocusAssistPriority(AppUserModelID)
	resetFocusAssistCache()
	active := FocusAssistActive()
	took := time.Since(start)
	t.Logf("WNF %d, COM %d: FocusAssist %d, isPriority(%s) %d, active %v (%v)", wnf, com, mode, AppUserModelID, prio, active, took)
	if mode < FocusAssistNotSupported || mode > FocusAssistAlarmsOnly {
		t.Errorf("FocusAssist %d is no mode", mode)
	}
	if mode != wnf && wnf != FocusAssistFailed {
		t.Errorf("FocusAssist %d, the WNF state %d: the state comes first", mode, wnf)
	}
	if wnf == FocusAssistFailed {
		t.Errorf("NtQueryWnfStateData(WNF_SHEL_QUIETHOURS_ACTIVE_PROFILE_CHANGED) failed")
	}
	if took > 2*time.Second {
		t.Errorf("the check took %v", took)
	}
	if active != focusAssistOn(mode, mode == FocusAssistPriorityOnly && prio == 1) {
		t.Errorf("FocusAssistActive %v for mode %d, priority %d", active, mode, prio)
	}
}

// quietHours runs f with IQuietHoursSettings on a COM thread.
func quietHours(f func(s *rtObject) error) error {
	return comThread(func() error {
		s, err := newQuietHoursSettings()
		if err != nil {
			return err
		}
		defer s.release()
		return f(s)
	})
}

// rpcGone reports whether err is the COM server gone (crashed, or not
// back yet): RPC_S_CALL_FAILED, RPC_S_SERVER_UNAVAILABLE,
// RPC_E_DISCONNECTED, CO_E_SERVER_EXEC_FAILURE.
func rpcGone(err error) bool {
	var hr HResultError
	if !errors.As(err, &hr) {
		return false
	}
	switch uint32(hr) {
	case 0x800706BE, 0x800706BA, 0x80010108, 0x80080005:
		return true
	}
	return false
}

// untilServer retries f while the QuietHours server is gone, up to 30 s.
func untilServer(t *testing.T, what string, f func() error) error {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := f()
		if err == nil || !rpcGone(err) || time.Now().After(deadline) {
			return err
		}
		t.Logf("%s: %v; the service is restarting, again", what, err)
		time.Sleep(time.Second)
	}
}

// mustServer is untilServer for a change the test needs: an error fails
// it, the service still gone after 30 s skips it (the runner's crash).
func mustServer(t *testing.T, what string, f func() error) {
	t.Helper()
	err := untilServer(t, what, f)
	switch {
	case err == nil:
	case rpcGone(err):
		t.Skipf("%s: %v: the QuietHours service didn't come back in 30 s (the runner's, not Clack's)", what, err)
	default:
		t.Fatalf("%s: %v", what, err)
	}
}

// switchProfile sets the profile and waits for the WNF state to say
// mode, setting it again when a crash lost the switch.
func switchProfile(t *testing.T, id string, mode int) {
	t.Helper()
	for try := 0; try < 4; try++ {
		mustServer(t, "put_UserSelectedProfile("+id+")", func() error { return setQuietHoursProfile(id) })
		deadline := time.Now().Add(5 * time.Second)
		for focusAssistWNF() != mode && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if focusAssistWNF() == mode {
			return
		}
		t.Logf("%s: the WNF state is still %d (want %d); setting it again", id, focusAssistWNF(), mode)
	}
}

func setQuietHoursProfile(id string) error {
	return quietHours(func(s *rtObject) error {
		p, err := windows.UTF16PtrFromString(id)
		if err != nil {
			return err
		}
		if hr := s.call(vtQHSettingsPutUserSelectedProfile, uintptr(unsafe.Pointer(p))); failed(hr) {
			return HResultError(hr)
		}
		return nil
	})
}

func allowApp(aumid string, add bool) error {
	return quietHours(func(s *rtObject) error {
		name, _ := windows.UTF16PtrFromString(quietHoursPriorityOnly)
		var prof *rtObject
		if hr := s.call(vtQHSettingsGetProfile, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&prof))); failed(hr) || prof == nil {
			return HResultError(hr)
		}
		defer prof.release()
		id, _ := windows.UTF16PtrFromString(aumid)
		slot := vtQHProfileRemoveAllowedApp
		if add {
			slot = vtQHProfileAddAllowedApp
		}
		if hr := prof.call(slot, uintptr(unsafe.Pointer(id))); failed(hr) {
			return HResultError(hr)
		}
		return nil
	})
}

// allowClack adds Clack to the priority-only profile's apps (or removes
// it) and waits for isPriority to say so, making the change again when
// it reads back the old answer: a crash just after the call loses it.
func allowClack(t *testing.T, allow bool) {
	t.Helper()
	what, want := "RemoveAllowedApp", 0
	if allow {
		what, want = "AddAllowedApp", 1
	}
	got := FocusAssistFailed
	for try := 0; try < 4; try++ {
		mustServer(t, what, func() error { return allowApp(AppUserModelID, allow) })
		// FocusAssistFailed while the service restarts
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(250 * time.Millisecond) {
			if got = FocusAssistPriority(AppUserModelID); got == want || time.Now().After(deadline) {
				break
			}
		}
		if got == want {
			return
		}
		t.Logf("%s: isPriority is %d (want %d); again", what, got, want)
	}
	t.Errorf("%s: isPriority is %d, want %d", what, got, want)
}

// untilActive waits (30 s) for FocusAssistActive, uncached, to be want:
// its isPriority half reads false while the service restarts.
func untilActive(t *testing.T, what string, want bool) {
	t.Helper()
	var got bool
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		resetFocusAssistCache()
		if got = FocusAssistActive(); got == want || time.Now().After(deadline) {
			break
		}
	}
	if got != want {
		t.Errorf("%s: FocusAssistActive %v, want %v", what, got, want)
	}
}

func TestFocusAssistModes(t *testing.T) {
	trayShellTests(t)
	if os.Getenv("CLACK_WINDOWS_FOCUS_ASSIST_TESTS") == "" {
		t.Skip("CLACK_WINDOWS_FOCUS_ASSIST_TESTS not set (it changes Do not disturb)")
	}
	var orig string
	if err := quietHours(func(s *rtObject) error {
		var err error
		orig, err = userSelectedProfile(s)
		return err
	}); err != nil {
		t.Skipf("no IQuietHoursSettings here: %v", err)
	}
	t.Logf("the runner's profile: %s", orig)
	t.Cleanup(func() {
		switch err := untilServer(t, "putting "+orig+" back", func() error { return setQuietHoursProfile(orig) }); {
		case err == nil:
		case rpcGone(err): // the runner's service, still down: nothing after this step uses it
			t.Logf("putting %s back: %v (the service is still restarting)", orig, err)
		default:
			t.Errorf("putting %s back: %v", orig, err)
		}
		_ = untilServer(t, "RemoveAllowedApp", func() error { return allowApp(AppUserModelID, false) })
		resetFocusAssistCache()
	})
	allowClack(t, false) // as on a new runner
	for _, c := range []struct {
		profile string
		mode    int
	}{
		{quietHoursPriorityOnly, FocusAssistPriorityOnly},
		{quietHoursAlarmsOnly, FocusAssistAlarmsOnly},
		{quietHoursUnrestricted, FocusAssistOff},
	} {
		switchProfile(t, c.profile, c.mode)
		if got := focusAssistWNF(); got != c.mode {
			t.Errorf("%s: the WNF state is %d, want %d", c.profile, got, c.mode)
		}
		if got := FocusAssist(); got != c.mode {
			t.Errorf("%s: FocusAssist %d, want %d", c.profile, got, c.mode)
		}
		resetFocusAssistCache()
		if got, want := FocusAssistActive(), c.mode != FocusAssistOff; got != want {
			t.Errorf("%s: FocusAssistActive %v, want %v", c.profile, got, want)
		}
	}

	// priority only, with Clack among the profile's apps: not muted
	switchProfile(t, quietHoursPriorityOnly, FocusAssistPriorityOnly)
	allowClack(t, true)
	untilActive(t, "priority only with Clack allowed", false)
	// the cache: a change within 5 s isn't seen, whatever the last
	// answer was
	resetFocusAssistCache()
	last := FocusAssistActive()
	asked := time.Now()
	mustServer(t, "RemoveAllowedApp", func() error { return allowApp(AppUserModelID, false) })
	if time.Since(asked) < 4*time.Second && FocusAssistActive() != last {
		t.Error("the 5 s cache didn't hold the last answer")
	}
	allowClack(t, false)
	untilActive(t, "priority only without Clack allowed", true)
}

// a6's cache and a9 with the status swapped in (readFocusAssist): asked
// with Clack's app id and Slack's 2 s, at most every 5 s (an answer
// within them is the last one), and muting per a9: priority only unless
// Clack has priority, alarms only, never off, a failed read or no Focus
// Assist.
func TestFocusAssistActiveCachesLikeSlack(t *testing.T) {
	var mu sync.Mutex
	mode, priority, asked := FocusAssistPriorityOnly, false, 0
	real := readFocusAssist
	readFocusAssist = func(id string, timeout time.Duration) (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if id != AppUserModelID || timeout != 2*time.Second {
			t.Errorf("asked for %q within %v, want %q within 2s", id, timeout, AppUserModelID)
		}
		asked++
		return mode, priority
	}
	t.Cleanup(func() { readFocusAssist = real; resetFocusAssistCache() })
	set := func(m int, p bool) { mu.Lock(); mode, priority = m, p; mu.Unlock() }
	count := func() int { mu.Lock(); defer mu.Unlock(); return asked }
	expire := func() { // the last answer 5 s old
		focusAssist.Lock()
		focusAssist.at = time.Now().Add(-5*time.Second - time.Millisecond)
		focusAssist.Unlock()
	}

	resetFocusAssistCache()
	if !FocusAssistActive() {
		t.Error("priority only without priority: not muted")
	}
	set(FocusAssistOff, false)
	if !FocusAssistActive() || count() != 1 {
		t.Errorf("within 5 s: asked %d times; want the one answer, still muted", count())
	}
	expire()
	if FocusAssistActive() || count() != 2 {
		t.Errorf("5 s on, off: asked %d times; want 2, not muted", count())
	}
	for _, c := range []struct {
		mode     int
		priority bool
		want     bool
	}{
		{FocusAssistPriorityOnly, true, false},
		{FocusAssistPriorityOnly, false, true},
		{FocusAssistAlarmsOnly, false, true},
		{FocusAssistAlarmsOnly, true, true},
		{FocusAssistFailed, false, false},
		{FocusAssistNotSupported, false, false},
	} {
		set(c.mode, c.priority)
		expire()
		if got := FocusAssistActive(); got != c.want {
			t.Errorf("mode %d, priority %v: FocusAssistActive %v, want %v", c.mode, c.priority, got, c.want)
		}
	}
}
