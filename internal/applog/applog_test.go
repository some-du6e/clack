package applog

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLogging(t *testing.T) {
	t.Run("DirPerOS", testDirPerOS)
	t.Run("Rotation", testRotation)
	t.Run("AsyncNeverBlocksOnSlowDisk", testAsyncNeverBlocksOnSlowDisk)
	t.Run("RedactedInFile", testRedactedInFile)
	t.Run("StartUnwritableDir", testStartUnwritableDir)
	t.Run("CloseWaitsForOpenWarning", testCloseWaitsForOpenWarning)
	t.Run("StartStampsEveryLine", testStartStampsEveryLine)
	t.Run("TailAcrossRotation", testTailAcrossRotation)
	t.Run("HeaderRedactionOnlyInHeaderContext", testHeaderRedactionOnlyInHeaderContext)
	t.Run("LogCallsCarryNoMessageText", testLogCallsCarryNoMessageText)
	t.Run("LogTextScan", testLogTextScan)
	t.Run("ExitReasonNextStart", testExitReasonNextStart)
	t.Run("ExitKeepsLogging", testExitKeepsLogging)
	t.Run("RunRecordPerInstance", testRunRecordPerInstance)
	t.Run("ExitLeavesATakenRecord", testExitLeavesATakenRecord)
	t.Run("CrashRecordFor", testCrashRecordFor)
}

func testDirPerOS(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	none := env(nil)
	home := filepath.Join("/", "home", "k")
	cases := []struct {
		goos   string
		getenv func(string) string
		home   string
		want   string
	}{
		{"darwin", none, "/Users/k", filepath.Join("/Users/k", "Library", "Logs", "Clack")},
		{"linux", env(map[string]string{"XDG_STATE_HOME": "/xdg/state"}), home, filepath.Join("/xdg/state", "clack")},
		{"linux", none, home, filepath.Join(home, ".local", "state", "clack")},
		{"linux", env(map[string]string{"XDG_STATE_HOME": "relative/state"}), home, filepath.Join(home, ".local", "state", "clack")}, // invalid per XDG
		{"freebsd", none, home, filepath.Join(home, ".local", "state", "clack")},
		{"windows", env(map[string]string{"LOCALAPPDATA": `C:\Users\k\AppData\Local`}), `C:\Users\k`, filepath.Join(`C:\Users\k\AppData\Local`, "Clack", "logs")},
		{"windows", none, `C:\Users\k`, filepath.Join(`C:\Users\k`, "AppData", "Local", "Clack", "logs")},
	}
	for _, c := range cases {
		got, err := dirFor(c.goos, c.getenv, c.home)
		if err != nil || got != c.want {
			t.Errorf("%s: dir %q, %v; want %q", c.goos, got, err, c.want)
		}
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		if d, err := dirFor(goos, none, ""); err == nil {
			t.Errorf("%s with no home: %q, want an error", goos, d)
		}
	}
	t.Setenv("CLACK_LOG_DIR", "/tmp/clack-logs-override")
	if d, err := Dir(); err != nil || d != "/tmp/clack-logs-override" {
		t.Errorf("CLACK_LOG_DIR: %q, %v", d, err)
	}
}

func testRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	r, err := openRotating(path, 100, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := fmt.Fprintf(r, "line %02d %s\n", i, strings.Repeat("x", 30)); err != nil { // 39 bytes
			t.Fatal(err)
		}
	}
	r.Close()
	for _, name := range []string{FileName, FileName + ".1", FileName + ".2"} {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st.Size() > 100 {
			t.Errorf("%s is %d bytes, over the 100-byte limit", name, st.Size())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, FileName+".3")); err == nil {
		t.Error("a fourth file was kept")
	}
	live, _ := os.ReadFile(path)
	if !strings.Contains(string(live), "line 19") {
		t.Errorf("the newest line isn't in the live file:\n%s", live)
	}
	old, _ := os.ReadFile(path + ".2")
	if strings.Contains(string(old), "line 00") || !strings.Contains(string(old), "line 1") {
		t.Errorf("clack.log.2 should hold the oldest lines kept, not the first ones written:\n%s", old)
	}
	// reopening appends and keeps counting the existing size
	r, err = openRotating(path, 100, 3)
	if err != nil {
		t.Fatal(err)
	}
	if r.size != int64(len(live)) {
		t.Errorf("reopened at size %d, the file has %d", r.size, len(live))
	}
	r.Close()
}

// slowDisk is a sink whose writes wait for gate (a disk that stalls).
type slowDisk struct {
	gate chan struct{}
	mu   sync.Mutex
	buf  bytes.Buffer
}

func (d *slowDisk) Write(p []byte) (int, error) {
	<-d.gate
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buf.Write(p)
}
func (d *slowDisk) Close() error { return nil }
func (d *slowDisk) String() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buf.String()
}

func testAsyncNeverBlocksOnSlowDisk(t *testing.T) {
	disk := &slowDisk{gate: make(chan struct{})}
	a := NewAsync(func() (io.WriteCloser, error) { return disk, nil }, nil, 8)
	start := time.Now()
	for i := 0; i < 5000; i++ {
		a.Write([]byte(fmt.Sprintf("line %d\n", i)))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("5000 writes to a stalled disk took %v; Write must not wait for the disk", d)
	}
	if a.Dropped() == 0 {
		t.Fatal("a stalled disk with an 8-line buffer dropped nothing")
	}
	if a.Flush(50 * time.Millisecond) {
		t.Error("Flush reported done while the disk was stalled")
	}
	close(disk.gate) // the disk comes back
	if !a.Flush(5 * time.Second) {
		t.Fatal("Flush timed out after the disk came back")
	}
	a.Write([]byte("after\n"))
	a.Close(5 * time.Second)
	out := disk.String()
	if !strings.Contains(out, "line 0\n") {
		t.Errorf("the first line queued wasn't written:\n%.300s", out)
	}
	if !strings.Contains(out, "log lines dropped (the disk was too slow)") || !strings.Contains(out, "after\n") {
		t.Errorf("no dropped-lines note before the next line:\n%s", out[max(0, len(out)-300):])
	}
	a.Write([]byte("after close\n")) // dropped, doesn't block or panic
}

func testRedactedInFile(t *testing.T) {
	var sink syncBuf
	a := NewAsync(func() (io.WriteCloser, error) { return &sink, nil }, nil, 64)
	secrets := []string{
		"xoxc-1234567890-abcdefSECRET",
		"xoxd-COOKIEVALUE%2Fmore%3D",
		"xoxp-99-88-77-PERSONAL",
		"xoxe.xoxp-1-REFRESHSECRET",
		"dcookieSECRET",
		"dsSECRET",
		"lcSECRET",
		"querytokenSECRET",
		"bearerSECRET",
		"jsonSECRET",
		"jsoncookieSECRET",
		"encodedSECRET",
		"magicSECRET",
		"deeplinkquerySECRET",
	}
	lines := []string{
		"slack: auth.test token xoxc-1234567890-abcdefSECRET failed",
		"cookie jar: d=xoxd-COOKIEVALUE%2Fmore%3D; d-s=dsSECRET",
		"Cookie: d=dcookieSECRET; lc=lcSECRET",
		"Set-Cookie: d=dcookieSECRET; Path=/; Secure",
		"rtm: dial wss://wss-primary.slack.com/?token=querytokenSECRET&batch_presence_aware=1: refused",
		`Post "https://hackclub.slack.com/api/chat.postMessage?_x_id=1&token=querytokenSECRET": EOF`,
		"call with xoxp-99-88-77-PERSONAL and xoxe.xoxp-1-REFRESHSECRET",
		"Authorization: Bearer bearerSECRET",
		"header bearer bearerSECRET sent",
		`body {"ok":false,"token":"jsonSECRET","cookie":"jsoncookieSECRET"}`,
		"form t=xoxc%2DencodedSECRET",
		"link slack://T1/magic-login/magicSECRET",
		"ui: deep link not handled: slack://channel?team=T1&id=C1&q=deeplinkquerySECRET",
	}
	for _, l := range lines {
		a.Write([]byte(l + "\n"))
	}
	a.Close(5 * time.Second)
	out := sink.String()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("%q reached the log file:\n%s", s, out)
		}
	}
	for _, keep := range []string{"slack: auth.test token xox", "rtm: dial wss://wss-primary.slack.com/?token=REDACTED&batch_presence_aware=1: refused", "chat.postMessage", "slack://channel", "REDACTED"} {
		if !strings.Contains(out, keep) {
			t.Errorf("redaction removed too much: no %q in\n%s", keep, out)
		}
	}
	if n := strings.Count(out, "\n"); n != len(lines) {
		t.Errorf("%d lines written, want %d", n, len(lines))
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) Close() error { return nil }
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// An unwritable log directory: Clack starts, logs to stderr as before, and
// says once that there's no log file.
func testStartUnwritableDir(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		dir  string
		err  error
	}{
		{"dir under a file", filepath.Join(blocker, "logs"), nil},
		{"no log dir", "", errNoDir},
	} {
		t.Run(c.name, func(t *testing.T) {
			var stderr syncBuf
			l := start(c.dir, c.err, &stderr)
			out := log.New(l.Output(&stderr), "", 0)
			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := 0; i < 50; i++ {
					out.Printf("still running %d token=xoxc-SECRET", i)
				}
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("logging blocked with an unwritable log dir")
			}
			l.Close(2 * time.Second)
			got := stderr.String()
			if n := strings.Count(got, "can't write the log file"); n != 1 {
				t.Errorf("%d warnings, want 1:\n%s", n, got)
			}
			if !strings.Contains(got, "still running 49") || strings.Contains(got, "xoxc-SECRET") {
				t.Errorf("stderr lost lines or a token:\n%s", got)
			}
			if l.Writing() {
				t.Error("Writing() with no file")
			}
			if tail := l.Tail(5); len(tail) != 5 || !strings.Contains(tail[4], "still running 49") || strings.Contains(strings.Join(tail, "\n"), "SECRET") {
				t.Errorf("Tail without a file: %q", tail)
			}
		})
	}
}

// A sink that fails to open after lines and Close are already queued (a
// slow MkdirAll on Windows): Close returns only after the warning is out.
func testCloseWaitsForOpenWarning(t *testing.T) {
	release := make(chan struct{})
	var warned atomic.Bool
	a := NewAsync(func() (io.WriteCloser, error) {
		<-release
		return nil, errNoDir
	}, func(error) {
		time.Sleep(50 * time.Millisecond)
		warned.Store(true)
	}, 64)
	for i := 0; i < 10; i++ {
		a.Write([]byte(fmt.Sprintf("line %d\n", i)))
	}
	go func() {
		for len(a.ch) < 11 { // the lines and Close's marker
			time.Sleep(time.Millisecond)
		}
		close(release)
	}()
	a.Close(5 * time.Second)
	if !warned.Load() {
		t.Error("Close returned before the can't-open warning")
	}
	if got := a.Recent(20); len(got) != 10 || got[9] != "line 9" {
		t.Errorf("Recent: %q", got)
	}
}

// closeForCleanup closes l and waits for its writer to let go of the file
// before TempDir's cleanup removes the directory (it runs after this
// cleanup): Windows can't remove an open file, and a Close that timed out
// leaves the writer to close it later.
func closeForCleanup(t *testing.T, l *Logger) {
	t.Cleanup(func() {
		l.Close(30 * time.Second)
		select {
		case <-l.w.done:
		case <-time.After(30 * time.Second):
			t.Error("the log writer didn't close the file in 30 s")
		}
	})
}

func TestStartWritesFileAndTail(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLACK_LOG_DIR", dir)
	var stderr syncBuf
	prevOut, prevFlags := log.Writer(), log.Flags()
	l := Start(&stderr)
	closeForCleanup(t, l)
	defer func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) }()
	for i := 0; i < 300; i++ {
		log.Printf("tail line %d d=cookieSECRET", i)
	}
	// Tail waits a second at most for what's queued (TestTailWaitsForQueuedLines);
	// 300 single-line writes can take longer on ci's Windows runner (94
	// were in after a second, 2026-11-14), so they're waited for here
	if !l.w.Flush(30 * time.Second) {
		t.Fatal("the log writer didn't write 300 lines in 30 s")
	}
	tail := l.Tail(200)
	if len(tail) != 200 || !strings.HasSuffix(tail[199], "tail line 299 d=REDACTED") || !strings.HasSuffix(tail[0], "tail line 100 d=REDACTED") {
		t.Fatalf("Tail(200): %d lines, first %q last %q", len(tail), first(tail), last(tail))
	}
	if !l.Writing() || l.Path() != filepath.Join(dir, FileName) || l.Dir() != dir {
		t.Errorf("Writing %v, Path %q, Dir %q", l.Writing(), l.Path(), l.Dir())
	}
	l.Close(30 * time.Second)
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "SECRET") || strings.Count(string(b), "\n") != 300 {
		t.Errorf("the file has %d lines or a secret", strings.Count(string(b), "\n"))
	}
	if strings.Contains(stderr.String(), "SECRET") || !strings.Contains(stderr.String(), "tail line 299") {
		t.Error("stderr lost a line or got a secret")
	}
	if st, _ := os.Stat(filepath.Join(dir, FileName)); st != nil && st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("log file mode %v, want owner-only", st.Mode().Perm())
	}
}

// Karim's clack.log of 2026-11-20 had no times from its second run on:
// Gio's app package clears the standard logger's date and time flags in its
// init on Windows when the process has no stderr (log_windows.go), as a
// windowsgui Clack started from the Start menu has. Start puts them back,
// so every line in the file starts with its date and time.
func testStartStampsEveryLine(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLACK_LOG_DIR", dir)
	prevOut, prevFlags := log.Writer(), log.Flags()
	defer func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) }()
	log.SetFlags(log.Flags() &^ log.LstdFlags) // Gio's init with no stderr
	l := Start(io.Discard)
	closeForCleanup(t, l)
	log.Printf("the first line")
	log.Printf("the second line")
	l.Close(30 * time.Second)
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	stamped := regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d the (first|second) line$`)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("the file has %d lines, want 2:\n%s", len(lines), b)
	}
	for _, line := range lines {
		if !stamped.MatchString(line) {
			t.Errorf("line %q has no date and time", line)
		}
	}
}

// Tail waits for the lines queued before it, then reads the file: a bug
// report's tail ends with what was logged just before it. The disk stalls
// on the first line until Tail's flush is queued behind the others.
func TestTailWaitsForQueuedLines(t *testing.T) {
	dir := t.TempDir()
	r, err := openRotating(filepath.Join(dir, FileName), maxSize, keepFiles)
	if err != nil {
		t.Fatal(err)
	}
	g := &gatedFile{w: r, gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	a := NewAsync(func() (io.WriteCloser, error) { return g, nil }, nil, 64)
	l := &Logger{dir: dir, w: a}
	closeForCleanup(t, l)
	a.Write([]byte("queued 0\n"))
	select {
	case <-g.entered: // the writer holds line 0 at the stalled disk
	case <-time.After(10 * time.Second):
		t.Fatal("the writer never wrote")
	}
	for i := 1; i < 5; i++ {
		a.Write([]byte(fmt.Sprintf("queued %d\n", i)))
	}
	go func() {
		for len(a.ch) < 5 { // lines 1 to 4, and Tail's flush
			time.Sleep(time.Millisecond)
		}
		close(g.gate)
	}()
	if tail := l.Tail(5); len(tail) != 5 || first(tail) != "queued 0" || last(tail) != "queued 4" {
		t.Errorf("Tail(5) with five lines queued: %q", tail)
	}
}

// gatedFile is a log file whose writes wait for gate.
type gatedFile struct {
	w       io.WriteCloser
	gate    chan struct{}
	entered chan struct{}
}

func (g *gatedFile) Write(p []byte) (int, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return g.w.Write(p)
}
func (g *gatedFile) Close() error { return g.w.Close() }

func testTailAcrossRotation(t *testing.T) {
	dir := t.TempDir()
	r, err := openRotating(filepath.Join(dir, FileName), 200, 3)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAsync(func() (io.WriteCloser, error) { return r, nil }, nil, 64)
	l := &Logger{dir: dir, w: a}
	closeForCleanup(t, l)
	for i := 0; i < 12; i++ {
		a.Write([]byte(fmt.Sprintf("rotated %02d %s\n", i, strings.Repeat("y", 20))))
	}
	tail := l.Tail(8)
	if len(tail) != 8 || !strings.HasPrefix(first(tail), "rotated 04") || !strings.HasPrefix(last(tail), "rotated 11") {
		t.Errorf("Tail(8) across clack.log.1 and clack.log: %q", tail)
	}
	l.Close(time.Second)
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func last(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// Cookie:, Set-Cookie: and Authorization: values go wherever the name is a
// header, and nowhere else: the old rule matched the word anywhere, so
// "notify: macOS notification authorization: granted true" reached the
// log as "…authorization: REDACTED" (ten times on Karim's Mac, 11-14 to
// 11-15) and hid the permission result.
func testHeaderRedactionOnlyInHeaderContext(t *testing.T) {
	masked := []string{
		"Authorization: Basic hdrSECRET",
		"authorization: Basic hdrSECRET",
		"  Cookie: d=hdrSECRET; lc=hdrSECRET",
		"Set-Cookie: x=hdrSECRET; Path=/",
		"slack: request headers map[Authorization:[Basic hdrSECRET] Cookie:[x=hdrSECRET]]",
		"rtm: dial: Cookie: x=hdrSECRET",
		`taut: fetch {"headers":"Cookie: x=hdrSECRET"}`,
		"sent header Authorization: Basic hdrSECRET",
		"sent header Set-Cookie: x=hdrSECRET",
		"GET / HTTP/1.1\r\ncookie: x=hdrSECRET",
		"proxy, authorization: Basic hdrSECRET",
	}
	for _, l := range masked {
		got := Redact(l)
		if strings.Contains(got, "hdrSECRET") {
			t.Errorf("Redact(%q) = %q: header value kept", l, got)
		}
		if !strings.Contains(got, "REDACTED") {
			t.Errorf("Redact(%q) = %q: no REDACTED", l, got)
		}
	}
	kept := []string{
		"notify: macOS notification permission: granted=true",
		"notify: macOS notification permission error: UNErrorDomain 1 Notifications are not allowed",
		"notify: macOS notification authorization: granted true",
		"slack: Slack rejected the token and cookie: invalid_auth",
		"slack: Slack didn't accept that d cookie: invalid_auth",
	}
	for _, l := range kept {
		if got := Redact(l); got != l {
			t.Errorf("Redact(%q) = %q: prose redacted as a header", l, got)
		}
	}
	// A credential in a prose line is still caught by the other rules.
	for _, l := range []string{
		"slack: the token and cookie: xoxc-123-protoSECRET",
		"notify authorization: Bearer protoSECRET",
	} {
		if got := Redact(l); strings.Contains(got, "protoSECRET") {
			t.Errorf("Redact(%q) = %q", l, got)
		}
	}
}

// The log file keeps no message text: no log call in Clack passes a
// message's (or a draft's, a search's, a response body's) text. Redact
// catches tokens and cookies, not prose, so this is checked in the
// source: an argument to log.Print*/Fatal*/Panic* (or a .logf wrapper)
// that reads a field or variable named like text fails. Dev tools
// (probes, demos, the fake server) are skipped.
func testLogCallsCarryNoMessageText(t *testing.T) {
	root := filepath.Join("..", "..")
	skip := func(p string) bool {
		p = filepath.ToSlash(p)
		for _, s := range []string{"/probe/", "-demo/", "/fakeslack/", "/genpack/"} {
			if strings.Contains(p, s) {
				return true
			}
		}
		return strings.HasSuffix(p, "_test.go")
	}
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "node_modules" || n == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || skip(p) {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		n, bad := textInLogCalls(fset, f)
		checked += n
		for _, b := range bad {
			t.Error(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 50 {
		t.Fatalf("checked only %d log calls; the scan isn't finding Clack's source", checked)
	}
}

// The scan itself catches what it should.
func testLogTextScan(t *testing.T) {
	src := `package x
func f() {
	log.Printf("sent %s", m.Text)
	log.Print(text)
	t.logf("q %s", strings.ToLower(query))
	log.Printf("ok %s %d", m.Channel, len(items))
	fmt.Printf("%s", m.Text)
}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	n, bad := textInLogCalls(fset, f)
	if n != 4 || len(bad) != 3 {
		t.Errorf("%d log calls, flagged %q; want 4 calls, 3 flagged", n, bad)
	}
}

var (
	textNames = map[string]bool{"Text": true, "text": true, "Query": true, "query": true, "Draft": true, "draft": true,
		"Body": true, "body": true, "Content": true, "content": true, "Plain": true, "Markdown": true, "Mrkdwn": true}
	logFuncs = map[string]bool{"Print": true, "Printf": true, "Println": true, "Fatal": true, "Fatalf": true, "Fatalln": true,
		"Panic": true, "Panicf": true, "Panicln": true}
)

// textInLogCalls counts f's log calls and describes the ones that pass
// something named like text.
func textInLogCalls(fset *token.FileSet, f *ast.File) (calls int, bad []string) {
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, _ := sel.X.(*ast.Ident)
		isLog := x != nil && x.Name == "log" && logFuncs[sel.Sel.Name]
		if !isLog && sel.Sel.Name != "logf" { // taut's t.logf wraps log.Printf
			return true
		}
		calls++
		for _, arg := range call.Args {
			ast.Inspect(arg, func(n ast.Node) bool {
				name := ""
				switch e := n.(type) {
				case *ast.SelectorExpr:
					name = e.Sel.Name
				case *ast.Ident:
					name = e.Name
				}
				if textNames[name] {
					bad = append(bad, fset.Position(n.Pos()).String()+": a log call passes "+name+" (message text must not reach the log file)")
					return false
				}
				return true
			})
		}
		return true
	})
	return calls, bad
}

// startLogged is Start for a test: the standard logger writes to l's file
// (Exit's line goes through it), put back when the test ends.
func startLogged(t *testing.T, dir string) *Logger {
	t.Helper()
	l := start(dir, nil, io.Discard)
	log.SetOutput(l.Output(io.Discard))
	t.Cleanup(func() { log.SetOutput(os.Stderr); l.Close(time.Second) })
	return l
}

// startOpen is start for a test, closed when the test ends (Exit leaves
// the log open; Windows can't remove a temporary directory with an open
// file in it).
func startOpen(t *testing.T, dir string) *Logger {
	t.Helper()
	l := start(dir, nil, io.Discard)
	t.Cleanup(func() { l.Close(time.Second) })
	return l
}

// A run that says why it ended leaves "exit: <why>" in clack.log and the
// reason in its run record, which the next start logs; a run ended from
// outside (killed: no Exit) is "previous run ended without saying why" at
// the next start. A second launch that hands over keeps its exit line out
// of the running instance's record, and only a run's first Exit counts.
func testExitReasonNextStart(t *testing.T) {
	dir := t.TempDir()
	logged := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, FileName))
		return string(b)
	}

	// a first start: nothing before it
	one := startLogged(t, dir)
	if prev := startRun(one, "inst", "clack v1 pid 1, started then"); prev != "" {
		t.Errorf("first start: %q", prev)
	}
	// a second launch handing over: its exit line, not the record's
	hand := startOpen(t, dir)
	hand.Exit("handed this launch to the Clack already running", 2*time.Second)
	one.Exit("Quit in the tray menu", 2*time.Second)
	one.Exit("the window closed", 2*time.Second) // the close the Quit caused
	if s := logged(); !strings.Contains(s, "exit: Quit in the tray menu\n") || strings.Contains(s, "exit: the window closed") {
		t.Errorf("clack.log after the first run:\n%s", s)
	}

	// the next start names the reason
	two := startLogged(t, dir)
	prev := startRun(two, "inst", "clack v2 pid 2, started now")
	if !strings.HasPrefix(prev, "applog: previous run (clack v1 pid 1, started then) ended ") || !strings.HasSuffix(prev, ": Quit in the tray menu") {
		t.Errorf("after a Quit: %q", prev)
	}

	// two is killed: no Exit. The start after it says so.
	three := startLogged(t, dir)
	prev = startRun(three, "inst", "clack v3 pid 3, started later")
	if !strings.HasPrefix(prev, "applog: previous run ended without saying why (clack v2 pid 2, started now)") {
		t.Errorf("after a kill: %q", prev)
	}
	rec, _ := os.ReadFile(runFile(dir, "inst"))
	if string(rec) != runStartedPrefix+"clack v3 pid 3, started later\n" {
		t.Errorf("the run record of a run going on: %q", rec)
	}
}

// The kill is a real one: a process that started its run record and is
// killed (Task Manager's End task, TerminateProcess on Windows) leaves
// the record as it was, and the next start logs that it ended without
// saying why.
func TestExitReasonAfterKill(t *testing.T) {
	if dir := os.Getenv("CLACK_EXIT_HELPER_DIR"); dir != "" {
		l := start(dir, nil, io.Discard)
		startRun(l, "inst", "helper run")
		os.Stdout.WriteString("running\n")
		time.Sleep(time.Minute) // until killed
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestExitReasonAfterKill$", "-test.count=1")
	cmd.Env = append(os.Environ(), "CLACK_EXIT_HELPER_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	if n, _ := io.ReadAtLeast(out, buf, len("running\n")); !strings.Contains(string(buf[:n]), "running") {
		t.Fatalf("the helper said %q", buf[:n])
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	next := startLogged(t, dir)
	if prev := startRun(next, "inst", "next run"); !strings.HasPrefix(prev, "applog: previous run ended without saying why (helper run)") {
		t.Errorf("after the kill: %q", prev)
	}
}

// After a signal's or a session end's early Exit, the shutdown it starts
// still reaches clack.log, and the later Exit (exitWith's) flushes it
// without a second exit line. Review of karim-1118: the early Exit closed
// the file, so the window's close, the plugins' stop and a fallback after
// a hang were never logged.
func testExitKeepsLogging(t *testing.T) {
	dir := t.TempDir()
	l := startLogged(t, dir)
	startRun(l, "inst", "clack v1 pid 1, started then")
	l.Exit("signal: terminated", 2*time.Second)
	log.Print("ui: the window closed after the signal")
	l.Exit("the window closed", 2*time.Second)
	b, _ := os.ReadFile(filepath.Join(dir, FileName))
	s := string(b)
	if !strings.Contains(s, "exit: signal: terminated\n") || !strings.Contains(s, "ui: the window closed after the signal\n") {
		t.Errorf("clack.log doesn't have the exit line and the shutdown after it:\n%s", s)
	}
	if strings.Contains(s, "exit: the window closed") {
		t.Errorf("a second exit line:\n%s", s)
	}
}

// Two instances (separate CLACK_HOME directories) sharing a log directory
// keep their own run records: the second's start doesn't call the first,
// still running, killed, and the first's end doesn't land in the second's
// record. Review of karim-1118: one record per log directory, while
// single-instance is per config directory.
func testRunRecordPerInstance(t *testing.T) {
	dir := t.TempDir()
	a := startLogged(t, dir)
	if prev := startRun(a, "aaaa", "clack A pid 1, started then"); prev != "" {
		t.Errorf("the first instance's start: %q", prev)
	}
	b := startOpen(t, dir)
	if prev := startRun(b, "bbbb", "clack B pid 2, started now"); prev != "" {
		t.Errorf("the second instance's start: %q, want nothing about the first, which is still running", prev)
	}
	a.Exit("Quit in the menu", 2*time.Second)
	ra, _ := os.ReadFile(runFile(dir, "aaaa"))
	rb, _ := os.ReadFile(runFile(dir, "bbbb"))
	if !strings.Contains(string(ra), ": Quit in the menu") {
		t.Errorf("A's record %q has no reason", ra)
	}
	if string(rb) != runStartedPrefix+"clack B pid 2, started now\n" {
		t.Errorf("B's record %q, want B's start alone", rb)
	}
}

// A run that let go of the instance socket before its end was recorded (a
// quick relaunch took the record over) doesn't write its reason into the
// new run's record. Review of karim-1118 (inst.Close before the exit).
func testExitLeavesATakenRecord(t *testing.T) {
	dir := t.TempDir()
	old := startLogged(t, dir)
	startRun(old, "inst", "clack v1 pid 1, started then")
	next := startOpen(t, dir)
	startRun(next, "inst", "clack v1 pid 2, started now") // the relaunch
	old.Exit("Quit in the menu", 2*time.Second)
	if rec, _ := os.ReadFile(runFile(dir, "inst")); string(rec) != runStartedPrefix+"clack v1 pid 2, started now\n" {
		t.Errorf("the new run's record: %q", rec)
	}
}

// The exit tests' reads of the run record (a red run replaces this file
// with the old API's: one record per log directory).

func startRun(l *Logger, instance, header string) string { return l.StartRun(instance, header) }

func runFile(dir, instance string) string { return filepath.Join(dir, RunFile(instance)) }

// fileTime is t as ProcessCreationTime carries it (hex FILETIME).
func fileTime(t time.Time) string {
	return fmt.Sprintf("0x%x", uint64(t.UnixNano()/100)+116444736000000000)
}

// A run that ended without saying why: the next start finds its
// Application Error event (named data, Windows 10 and later, or in the
// template's order) and logs the exception and module Windows recorded,
// but only Clack's own process: its executable's name, its pid, and its
// creation time the run record's start. Not another program's event, nor
// one of a later process given the same pid, and one event that doesn't
// decode hides no other.
func testCrashRecordFor(t *testing.T) {
	started := time.Date(2026, 11, 21, 17, 30, 0, 0, time.UTC)
	dir := t.TempDir()
	rec := filepath.Join(dir, RunFileName)
	header := fmt.Sprintf("clack v0.1.0 windows/amd64 pid %d, started %s", 9736, started.Format(time.RFC3339))
	if err := os.WriteFile(rec, []byte(runStartedPrefix+header+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := previousRun(rec)
	pid, at, ok := endedUnsaid(prev)
	if !ok || pid != 9736 || !at.Equal(started) {
		t.Fatalf("from %q: pid %d, started %v, %v", prev, pid, at, ok)
	}
	if _, _, ok := endedUnsaid("applog: previous run (" + header + ") ended quit from the tray"); ok {
		t.Error("a run that said why it ended read as one that didn't")
	}
	named := func(app string, pid int, created time.Time, code string) string {
		when := created.Add(3 * time.Minute)
		return fmt.Sprintf(`<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System><Provider Name="Application Error"/><EventID>1000</EventID><TimeCreated SystemTime="%s"/></System><EventData>`+
			`<Data Name="AppName">%s</Data><Data Name="AppVersion">0.1.0.0</Data><Data Name="AppTimeStamp">0</Data><Data Name="ModuleName">ntdll.dll</Data><Data Name="ModuleVersion">10.0.26100.1</Data><Data Name="ModuleTimeStamp">0</Data>`+
			`<Data Name="ExceptionCode">%s</Data><Data Name="FaultingOffset">00000000000ff1a9</Data><Data Name="ProcessId">0x%x</Data><Data Name="ProcessCreationTime">%s</Data><Data Name="AppPath">C:\%s</Data><Data Name="ModulePath">C:\Windows\ntdll.dll</Data></EventData></Event>`,
			when.Format(time.RFC3339Nano), app, code, pid, fileTime(created), app)
	}
	unnamed := strings.NewReplacer(` Name="AppName"`, "", ` Name="AppVersion"`, "", ` Name="AppTimeStamp"`, "", ` Name="ModuleName"`, "", ` Name="ModuleVersion"`, "",
		` Name="ModuleTimeStamp"`, "", ` Name="ExceptionCode"`, "", ` Name="FaultingOffset"`, "", ` Name="ProcessId"`, "", ` Name="ProcessCreationTime"`, "",
		` Name="AppPath"`, "", ` Name="ModulePath"`, "")
	created := started.Add(-300 * time.Millisecond)
	for _, c := range []struct {
		name, xml, want string
	}{
		{"its event", named("clack.exe", 4242, created, "c0000005") + named("clack.exe", 9736, created, "c0000374"), "exception 0xc0000374 (STATUS_HEAP_CORRUPTION) in ntdll.dll at offset 0xff1a9"},
		{"its event, data in order", unnamed.Replace(named("Clack.exe", 9736, created, "c0000409")), "exception 0xc0000409 (STATUS_STACK_BUFFER_OVERRUN, a fail-fast) in ntdll.dll"},
		{"a bad event before its own", "<Event><EventData><Data>&bogus;</Data></EventData></Event>" + named("clack.exe", 9736, created, "c0000374"), "STATUS_HEAP_CORRUPTION"},
		{"another program, its pid", named("notepad.exe", 9736, created, "c0000374"), ""},
		{"its pid, a later process (reused)", named("clack.exe", 9736, started.Add(2*time.Hour), "c0000374"), ""},
		{"another pid's only", named("clack.exe", 4242, created, "c0000374"), ""},
		{"no events", "", ""},
		{"not XML", "<Event><<<", ""},
	} {
		got := crashRecordIn([]byte(c.xml), "clack.exe", pid, started)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got, ok := fileTimeHex(fileTime(started)); !ok || !got.Equal(started) {
		t.Errorf("FILETIME round trip: %v %v", got, ok)
	}
}
