package composer

import (
	"image"
	"net/url"
	"runtime"
	"testing"
	"time"
	"weak"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// What a closed composer leaves behind. Synthetic data only.
func TestClosedComposer(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	old := draftSyncDelay
	draftSyncDelay = 20 * time.Millisecond
	t.Cleanup(func() { draftSyncDelay = old })
	slackc.SetStyle("test:closed", `.c-wysiwyg_container__button { color: #ff0000 }`)
	t.Cleanup(func() { slackc.RemoveStyle("test:closed") })
	app := core.New(slack.New(fs.Creds()), store.New(""))
	app.ServeOffline()
	t.Cleanup(func() { ForgetCore(app) })
	h := &slickHost{app: app, th: theme.New(false)}
	frame := func(c *Composer) {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(900, 600)}, Now: time.Now()}
		slackc.Frame(gtx)
		c.Layout(gtx)
	}
	chans := fs.ChannelIDs()

	// Its conversation's attachments are kept for good. They kept the
	// composer, and through it the message list with every row it had drawn,
	// long after the conversation view was let go.
	t.Run("IsLetGo", func(t *testing.T) {
		open := func() weak.Pointer[Composer] {
			c := New(h, chans[0], "")
			frame(c)
			frame(c)
			c.Close()
			return weak.Make(c)
		}
		w := open()
		other := New(h, chans[1], "") // and another conversation's is drawn
		for dl := time.Now().Add(5 * time.Second); w.Value() != nil && time.Now().Before(dl); {
			frame(other)
			runtime.GC()
			time.Sleep(10 * time.Millisecond)
		}
		if w.Value() != nil {
			t.Error("a closed composer with nothing in it is still held")
		}
		other.Close()
	})

	// The footer button drawn last is styled by the plugin tree around it.
	t.Run("HoldsNoButtonStyle", func(t *testing.T) {
		c := New(h, chans[0], "")
		frame(c)
		if c.ui.f.btn != (slackc.Styled{}) {
			t.Error("the composer keeps the last footer button's element after the frame")
		}
		c.Close()
	})

	// A file still uploading goes into the draft after the composer closed.
	t.Run("UploadStillJoinsTheDraft", func(t *testing.T) {
		landed := make(chan struct{})
		fs.SetHook(func(method string, _ url.Values) (any, bool) {
			if method == "files.completeUpload" {
				<-landed
			}
			return nil, false
		})
		t.Cleanup(func() { fs.SetHook(nil) })
		func() {
			c := New(h, chans[2], "")
			frame(c)
			c.att.Add("synthetic-notes.txt", []byte("synthetic"))
			frame(c)
			c.Close()
		}()
		runtime.GC()
		close(landed)
		other := New(h, chans[1], "")
		defer other.Close()
		for dl := time.Now().Add(10 * time.Second); ; {
			for _, d := range fs.LiveDrafts() {
				if len(d.FileIDs) == 1 {
					return
				}
			}
			if time.Now().After(dl) {
				t.Fatalf("no draft carries the file: %+v", fs.LiveDrafts())
			}
			frame(other)
			time.Sleep(10 * time.Millisecond)
		}
	})

	// Of two composers for one conversation, the one left open still saves.
	t.Run("TheOneLeftTakesTheFiles", func(t *testing.T) {
		left, closed := New(h, chans[3], ""), New(h, chans[3], "")
		frame(left)
		frame(closed)
		closed.Close()
		frame(left)
		v := left.attVer
		left.att.notify()
		frame(left)
		if left.attVer == v {
			t.Error("a change of the files doesn't reach the composer still open")
		}
		left.Close()
	})
}
