package ui

import (
	"encoding/json"
	"image"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/messages"
)

// Karim (2027-01-01): clicking a shared message's card in a thread, for a
// reply further up that same thread, didn't jump to it. The click comes in
// the middle of the list's layout, after the frame's jumps were placed
// (placeThreadJump); for a reply the pane already held, the end of that
// layout dropped the jump as one the slice doesn't have, so nothing
// scrolled. A reply it didn't hold got away with it: its slice had to load
// first.
func TestSharedMessageJumpsWithinItsThread(t *testing.T) {
	fs := shipFake(t)
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	ch := readChannel(t, e.a.data.core, fs)
	const n = 120
	root, reply := shipThread(fs, ch, n, nil)
	author := fs.UserIDs()[2]
	cases := []struct {
		name         string
		target, card string
		held         bool
	}{{name: "a reply the pane holds", target: reply(n - 20), held: true}, {name: "a reply it has to load", target: reply(5)}}
	for i := range cases { // in the thread before the pane first reads it
		c := &cases[i]
		link := "https://fakeclub.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(c.target, ".", "") + "?thread_ts=" + root + "&cid=" + ch
		c.card = fs.PostReplyAttachmentsQuiet(ch, root, author, "synthetic: look <"+link+">", []slack.Attachment{{ID: 1, IsMsgUnfurl: true,
			ChannelID: ch, TS: json.RawMessage(strconv.Quote(c.target)), AuthorID: author, Text: "synthetic", Fallback: "synthetic", FromURL: link, OriginalURL: link}})
	}
	e.openChannel(ch)
	for i, c := range cases {
		e.a.CloseSecondary()
		e.frame()
		e.a.OpenThreadAt(ch, root, c.card)
		var p image.Point
		e.until(c.name+": the card in the pane", 20*time.Second, func() bool {
			var at []image.Rectangle
			for _, lr := range e.mcLinks(ch, root) {
				if lr.TS == c.card && strings.Contains(lr.URL, "/p"+strings.ReplaceAll(c.target, ".", "")) {
					at = append(at, lr.R) // the text's link, then the card's own
				}
			}
			if len(at) < 2 {
				return false
			}
			r := at[len(at)-1] // the card's last link: its message is under it
			p = image.Pt(r.Min.X+4, r.Max.Y+12)
			return true
		})
		e.settle(500 * time.Millisecond)
		tv := e.threadView(ch, root)
		if paneHas(tv, c.target) {
			t.Fatalf("%s: it is on screen before the click", c.name)
		}
		if first, _, _, _ := tv.SliceRange(); (first <= c.target) != c.held {
			t.Fatalf("%s: the slice starts at %s, the reply is %s", c.name, first, c.target)
		}
		e.clickAt(p, time.Duration(i+1)*5*time.Second)
		e.waitDrawn(t, c.name+" on screen and highlighted", 10*time.Second, "", ch, root,
			func(rows []messages.SenderView) bool { return paneHas(tv, c.target) && lit(rows, c.target) })
		if lit(e.paneRows("", ch, ""), root) {
			t.Errorf("%s: the thread's root is highlighted in the conversation", c.name)
		}
	}
}
