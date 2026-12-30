package media

import (
	"context"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gioui.org/op/paint"
)

// The chain (review of c38b91b8): every video went through a chainPlayer,
// which isn't a FrameCopier, so the 15 s idle release never armed on
// Windows and macOS, and whose Close waited for the backend's events to
// end, which Media Foundation's do only after its engine's shutdown: the
// controller called it holding its lock, on the UI goroutine. A source
// one backend takes is that backend's own player; a chain's Close returns
// at once.
// takes is a backend that takes the sources ok says, playing them with
// play.
type takes struct {
	Backend
	ok func(Source) bool
}

func (b takes) Takes(src Source) bool { return b.ok(src) }

// slowClose is a backend whose players end their events late after
// Close (as Media Foundation's after its engine's shutdown).
type slowClose struct{ after time.Duration }

func (slowClose) Name() string     { return "slow close" }
func (slowClose) Available() error { return nil }
func (b slowClose) New(src Source, frameReady func()) (Player, error) {
	p := &slowPlayer{after: b.after}
	p.Init()
	return p, nil
}

type slowPlayer struct {
	Base
	after time.Duration
}

func (p *slowPlayer) Play()                   {}
func (p *slowPlayer) Pause()                  {}
func (p *slowPlayer) Seek(time.Duration)      {}
func (p *slowPlayer) SetVolume(float64)       {}
func (p *slowPlayer) SetMuted(bool)           {}
func (p *slowPlayer) SetLoop(bool)            {}
func (p *slowPlayer) SetDrawSize(image.Point) {}
func (p *slowPlayer) Op(still paint.ImageOp, _ image.Point) paint.ImageOp {
	return still
}
func (p *slowPlayer) Stats() Stats { return Stats{} }
func (p *slowPlayer) Close() {
	go func() {
		time.Sleep(p.after)
		p.CloseEvents()
	}()
}

// A video, which only the OS backend takes when the other plays audio
// alone, is the backend's own player: the fake's, a FrameCopier (the idle
// release reads its frame).
func TestChainOneBackendIsItsOwnPlayer(t *testing.T) {
	fake := NewFake(FakeOptions{Log: func(string, ...any) {}})
	audio := takes{Backend: fake, ok: func(s Source) bool { return strings.HasPrefix(s.Mime, "audio/") }}
	c := NewChain(nil, fake, audio)
	p, err := c.New(Source{FileID: "F1", Mime: "video/mp4", Ext: "mp4", Open: func(ctx context.Context, off int64) (io.ReadCloser, Info, error) {
		return nil, Info{Total: -1}, errors.New("no file (the test's)")
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, ok := p.(FrameCopier); !ok {
		t.Errorf("a video one backend takes plays through %T, which isn't a FrameCopier: the idle release never arms", p)
	}
}

// A chain's Close returns at once, though the current player's events
// end a second later.
func TestChainCloseDoesNotWait(t *testing.T) {
	c := NewChain(nil, slowClose{after: time.Second}, slowClose{after: time.Second})
	p, err := c.New(Source{FileID: "F1", Mime: "audio/mp4", Ext: "m4a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	p.Close()
	if took := time.Since(t0); took > 200*time.Millisecond {
		t.Errorf("Close took %v: it waited for the backend's events to end (the controller holds its lock)", took)
	}
	select {
	case _, ok := <-p.Events():
		for ok {
			_, ok = <-p.Events()
		}
	case <-time.After(5 * time.Second):
		t.Error("the chain's events never closed")
	}
}

// nativeFetches are what a backend may never call: a native media stack
// given a URL fetches it itself, with its own TLS (Grid ends the session
// everywhere when the cookie comes over a foreign ClientHello: SECURITY.md
// C-19), around Download's guards; and message content never touches the
// disk.
var nativeFetches = []string{
	// Media Foundation's URL sources and URL readers
	"SetSource(", "_SetSource(", "SetSourceElements(", "AddElement(", "CreateObjectFromURL",
	"MFCreateSourceReaderFromURL", "MFCreateSinkWriterFromURL", "MFCreateFile", "MFCreateTempFile",
	// Apple's fetches, and the cookie handed to them
	`URLWithString:@"http`, "AVURLAssetHTTPCookiesKey", "AVURLAssetHTTPHeaderFieldsKey", "NSURLSession",
	"AVAssetDownloadURLSession", "NSURLConnection", "dataWithContentsOfURL:", "playerWithURL:", "playerItemWithURL:",
	// GStreamer's
	"souphttpsrc", "GST_PLAY_FLAG_DOWNLOAD",
	// Windows' own HTTP
	"WinHttpOpen", "InternetOpenUrl", "URLDownloadToFile",
	// files: message content never touches the disk
	"os.Create", "os.WriteFile", "os.OpenFile", "os.MkdirTemp", "ioutil.TempFile", "ioutil.WriteFile",
	"fopen(", "CreateFileW", "CreateFile2", "SHCreateStreamOnFile", "writeToFile:", "writeToURL:",
	"NSFileManager", "NSTemporaryDirectory",
}

// guarded are calls allowed only in a file that checks, at run time, that
// the URL it hands the native stack is a made-up clack-media one.
var guarded = map[string]string{
	"URLAssetWithURL:": `isEqualToString:@"clack-media"`,
}

// vtableAllow is every COM method the media packages' C may call through
// a vtable: a URL source under another name (a renamed slot) fails.
var vtableAllow = map[string]bool{
	"QueryInterface": true, "AddRef": true, "Release": true,
	"Play": true, "Pause": true, "SetCurrentTime": true, "SetVolume": true, "SetMuted": true, "SetLoop": true,
	"SetDefaultPlaybackRate": true, "SetPlaybackRate": true, "CurTime": true, "GetDuration": true, "IsPaused": true,
	"IsEnded": true, "IsSeeking": true, "GetReadyState": true, "GetError": true, "GetErrorCode": true,
	"GetExtendedErrorCode": true, "GetNativeVideoSize": true, "HasVideo": true, "HasAudio": true,
	"GetNumberOfStreams": true, "GetStreamAttribute": true, "Shutdown": true, "TransferVideoFrame": true,
	"OnVideoStreamTick": true, "SetSourceFromByteStream": true, "CreateInstance": true, "SetMultithreadProtected": true,
}

var vtableCall = regexp.MustCompile(`lpVtbl->([A-Za-z0-9_]+)\(`)

// scanNative is what src calls that it may not: each of nativeFetches it
// holds, a guarded call without its check, a vtable method off the
// allowlist.
func scanNative(src string) []string {
	var hits []string
	for _, p := range nativeFetches {
		if strings.Contains(src, p) {
			hits = append(hits, p)
		}
	}
	for call, check := range guarded {
		if strings.Contains(src, call) && !strings.Contains(src, check) {
			hits = append(hits, call+" without the clack-media check")
		}
	}
	for _, m := range vtableCall.FindAllStringSubmatch(src, -1) {
		if !vtableAllow[m[1]] {
			hits = append(hits, "lpVtbl->"+m[1])
		}
	}
	return hits
}

// The media packages (this one and its backends: mf, avf, …) never hand a
// native media stack a URL and never write a file: TestOnlyTLSFPDials sees
// only Go code, so this reads their Go, C and Objective-C.
func TestNativeNeverFetches(t *testing.T) {
	files := 0
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".go", ".c", ".m", ".h", ".cc", ".cpp", ".cxx", ".mm", ".hpp", ".swift":
		default:
			return nil
		}
		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		for _, h := range scanNative(string(b)) {
			t.Errorf("%s: %s (a native media stack reads only what Go hands it, from memory)", path, h)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 5 {
		t.Fatalf("scanned only %d files", files)
	}
	for _, src := range []string{
		`hr = IMFMediaEngine_SetSource(engine, url);`,
		`[NSURL URLWithString:@"https://files.slack.com/x.mp4"]`,
		`@{AVURLAssetHTTPCookiesKey: cookies}`,
		`f, _ := os.CreateTemp("", "v")`,
		`g_object_set(src, "location", u, NULL); /* souphttpsrc */`,
		`hr = e->lpVtbl->SetSrcURL(e, url);`,
		`IMFMediaEngine_SetSourceElements(engine, elems);`,
		`_asset = [AVURLAsset URLAssetWithURL:[NSURL URLWithString:s] options:nil];`,
		`FILE *f = fopen(path, "wb");`,
		`[data writeToFile:path atomically:YES];`,
	} {
		if len(scanNative(src)) == 0 {
			t.Errorf("the scan misses %q", src)
		}
	}
	if h := scanNative(`IMFMediaEngineEx_SetSourceFromByteStream(ex, stream, url);`); len(h) != 0 {
		t.Errorf("a byte stream source counted as a URL source: %v", h)
	}
}

// SetPaceWake makes f run each time Pace waits (paceWake), until the undo
// it returns.
func SetPaceWake(f func()) func() {
	prev := paceWake
	paceWake = f
	return func() { paceWake = prev }
}
