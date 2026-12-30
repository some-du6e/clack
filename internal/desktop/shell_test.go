package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestShell(t *testing.T) {
	t.Run("ForwardToRunningInstance", testForwardToRunningInstance)
	t.Run("URLArg", testURLArg)
	t.Run("SocketPathPerConfigDir", testSocketPathPerConfigDir)
}

func testForwardToRunningInstance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("AF_UNIX path length on CI temp dirs")
	}
	dir, err := os.MkdirTemp("", "ci")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	if forward(path, Request{}) {
		t.Fatal("forwarded with nobody listening")
	}
	got := make(chan Request, 2)
	in, err := listen(path, func(r Request) { got <- r })
	if err != nil {
		t.Fatal(err)
	}
	if !forward(path, Request{URL: "slack://channel?team=T1&id=C1"}) {
		t.Fatal("not forwarded")
	}
	select {
	case r := <-got:
		if r.URL != "slack://channel?team=T1&id=C1" {
			t.Fatalf("got %q", r.URL)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler not called")
	}
	if _, err := listen(path, func(Request) {}); err == nil {
		t.Fatal("second listener on a live socket")
	}
	in.Close()

	// A socket file left behind by a crash is replaced.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	in2, err := listen(path, func(r Request) { got <- r })
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	defer in2.Close()
	if !forward(path, Request{}) {
		t.Fatal("not forwarded after replacing a stale socket")
	}
}

func testURLArg(t *testing.T) {
	if u := URLArg([]string{"-dark", "slack://open?team=T1"}); u != "slack://open?team=T1" {
		t.Fatalf("got %q", u)
	}
	if u := URLArg([]string{"login"}); u != "" {
		t.Fatalf("got %q", u)
	}
}

func testSocketPathPerConfigDir(t *testing.T) {
	if SocketPath("/a") == SocketPath("/b") {
		t.Fatal("same socket for different config dirs")
	}
	if p := SocketPath("/a"); len(p) > 100 {
		t.Fatalf("socket path too long for sun_path: %s", p)
	}
}

// A URL handler's launch is the program and the link: whatever a quote in
// the link split off after it never reaches the flags, --update or demo.
// Other launches pass untouched.
func TestURLLaunchArgs(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{[]string{"clack"}, []string{"clack"}},
		{[]string{"clack", "-dark"}, []string{"clack", "-dark"}},
		{[]string{"clack", "--update", "--yes"}, []string{"clack", "--update", "--yes"}},
		{[]string{"clack", "demo", "slack://x"}, []string{"clack", "demo", "slack://x"}},
		{[]string{"Clack.exe", "slack://T08PSQ7BQ/magic-login/abc"}, []string{"Clack.exe", "slack://T08PSQ7BQ/magic-login/abc"}},
		{[]string{"Clack.exe", "slack://x/", "--update", "--yes"}, []string{"Clack.exe", "slack://x/"}},
		{[]string{"Clack.exe", "SLACK:open", "-creds", `\\host\share\creds.json`}, []string{"Clack.exe", "SLACK:open"}},
		{[]string{"clack", "slack://x", "demo"}, []string{"clack", "slack://x"}},
	} {
		if got := URLLaunchArgs(c.in); !slices.Equal(got, c.want) {
			t.Errorf("URLLaunchArgs(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// the result can't grow into what the caller's slice still holds
	in := []string{"Clack.exe", "slack://x", "--update"}
	_ = append(URLLaunchArgs(in), "-dark")
	if in[2] != "--update" {
		t.Errorf("appending to the result overwrote the input: %q", in)
	}
	if IsURLLaunch([]string{"clack"}) || !IsURLLaunch([]string{"clack", "Slack://open"}) {
		t.Error("IsURLLaunch")
	}
}

// MOVE_WINDOW_TO_PRIMARY_SCREEN's fit and centring are Slack's rH and rG:
// the expected values are those functions' own answers, run in node from
// main.bundle.cjs 4.53.276 (win32 @806941, @807329), including JavaScript's
// Math.round on a negative half (-1456.5 is -1456).
func TestFitCenteredLikeSlack(t *testing.T) {
	for _, c := range []struct {
		w, h         float64
		work         winRect // x, y, width, height as a RECT
		x, y, fw, fh int32
	}{
		{1440, 900, rectXYWH(0, 0, 1920, 1040), 240, 70, 1440, 900},
		{2560, 1440, rectXYWH(0, 0, 1920, 1040), 36, 0, 1849, 1040},
		{3000, 1000, rectXYWH(0, 0, 1920, 1040), 0, 200, 1920, 640},
		{1440, 900, rectXYWH(-1280, 0, 1280, 984), -1280, 92, 1280, 800},
		{1001, 703, rectXYWH(-1915, -37, 1918, 1003), -1456, 113, 1001, 703},
		{800, 2000, rectXYWH(1920, 0, 2560, 1392), 2922, 0, 557, 1392},
		{668, 400, rectXYWH(100, 50, 667, 401), 100, 51, 667, 399},
	} {
		x, y, fw, fh := fitCentered(c.w, c.h, c.work)
		if x != c.x || y != c.y || fw != c.fw || fh != c.fh {
			t.Errorf("%vx%v in %+v: (%d, %d) %dx%d, want (%d, %d) %dx%d", c.w, c.h, c.work, x, y, fw, fh, c.x, c.y, c.fw, c.fh)
		}
	}
}

func rectXYWH(x, y, w, h int32) winRect { return winRect{x, y, x + w, y + h} }

// a9: priority-only mutes unless the app has priority, alarms-only always,
// off, failed and unsupported never.
func TestFocusAssistOnLikeSlack(t *testing.T) {
	for _, c := range []struct {
		mode     int
		priority bool
		want     bool
	}{
		{FocusAssistNotSupported, false, false},
		{FocusAssistFailed, false, false},
		{FocusAssistOff, false, false},
		{FocusAssistOff, true, false},
		{FocusAssistPriorityOnly, false, true},
		{FocusAssistPriorityOnly, true, false},
		{FocusAssistAlarmsOnly, false, true},
		{FocusAssistAlarmsOnly, true, true},
		{7, false, false},
	} {
		if got := focusAssistOn(c.mode, c.priority); got != c.want {
			t.Errorf("mode %d, priority %v: %v, want %v", c.mode, c.priority, got, c.want)
		}
	}
}
