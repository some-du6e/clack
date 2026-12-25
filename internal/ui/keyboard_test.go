package ui

import (
	"context"
	"image"
	"io"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/inputidle"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/shortcut"
)

// Keyboard focus as Slack's client moves it, through the real panes on
// fakeslack:
//   - typing with nothing focused goes into the channel's message input,
//     as MessagePaneInput's document keydown does (shouldInputStealKeyEvent:
//     not Space; Mod+V too), and a key typed with a message selected in a
//     channel's or a thread's list goes into that conversation's input,
//     the selected message's own keys excepted;
//   - Escape in the thread pane: from its list's keyboard focus it marks
//     the thread read, then closes the pane (ThreadsFlexpane onEsc, the
//     view's close), and an open autocomplete or an inline edit keep it
//     (closed, cancelled), the edit's end giving the list the focus at its
//     message in keyboard mode (stopEditingMessage);
//   - a wheel that scrolls the selected message away drops the list's
//     keyboard focus (BaseKeyboardNavigableList onScroll after onWheel);
//   - a thread opened in keyboard mode gives its list the focus (the
//     navigation's THREAD_MESSAGE_LIST), and one opened after a click its
//     reply box. Keyboard mode comes on as Slack's does: an arrow (↑ in an
//     empty input) moving the focus to the list.

// kfBoxFocused reports whether c's composer has the key focus.
func (e *perfEnv) kfBoxFocused(c *convo) bool {
	if c == nil || c.comp == nil {
		return false
	}
	cb, ok := c.comp.(composerBox)
	return ok && e.r.Source().Focused(cb.FocusTag())
}

// kfNothingFocused takes the key focus off everything (a browser's focus
// on the page body) and fails unless it stays off.
func (e *perfEnv) kfNothingFocused(t *testing.T) {
	t.Helper()
	e.r.Source().Execute(key.FocusCmd{})
	e.settle(200 * time.Millisecond)
	if !e.r.Source().Focused(nil) {
		t.Fatal("the key focus came back to something")
	}
}

// kfClearDraft empties c's composer (composer drafts are process-wide).
func (e *perfEnv) kfClearDraft(c *convo) {
	if c == nil || c.comp == nil {
		return
	}
	c.comp.Focus()
	e.settle(100 * time.Millisecond)
	e.key("A", shortcut.Mod())
	e.key(key.NameDeleteBackward, 0)
	e.settle(150 * time.Millisecond)
}

// kfListFocused reports whether a thread's list has the key focus.
func (e *perfEnv) kfListFocused(tv *messages.ThreadView) bool {
	return tv != nil && tv.ListKeyFocus(layout.Context{Source: e.r.Source()})
}

// TestThreadsAuditTypingGoesToTheInput: with nothing focused, Space stays
// nobody's, a letter goes into the channel's message input with the focus,
// and Mod+V pastes there.
func TestThreadsAuditTypingGoesToTheInput(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	box := x.box(x.ch, "")
	t.Cleanup(func() { x.kfClearDraft(c) })
	x.kfNothingFocused(t)
	before := box.DocText()
	x.typeText(" ")
	x.settle(200 * time.Millisecond)
	if got := box.DocText(); got != before || !x.r.Source().Focused(nil) {
		t.Fatalf("Space with nothing focused: the input went from %q to %q, nothing focused %v; Slack's input takes no Space", before, got, x.r.Source().Focused(nil))
	}
	x.typeText("h")
	x.until("the input focused by the typing", 2*time.Second, func() bool { return x.kfBoxFocused(c) })
	if got, want := strings.TrimSpace(box.DocText()), strings.TrimSpace(before)+"h"; got != want {
		t.Fatalf("typed h with nothing focused: the channel's input holds %q, want %q", got, want)
	}

	x.kfClearDraft(c)
	x.kfNothingFocused(t)
	x.key("V", key.ModShortcut)
	x.until("Mod+V asking for the clipboard", 2*time.Second, x.r.ClipboardRequested)
	x.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("synthetic pasted words")) }})
	x.until("the paste in the channel's input", 2*time.Second, func() bool {
		return strings.Contains(box.DocText(), "synthetic pasted words") && x.kfBoxFocused(c)
	})
}

// TestThreadsAuditTypingFromTheList: a message selected in the channel's
// list keeps its own keys (l: copy link, which any ordinary message binds;
// messages/kbnav.go) but hands a letter to the channel's input; one
// selected in a thread's list hands it to the reply box.
func TestThreadsAuditTypingFromTheList(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	box := x.box(x.ch, "")
	t.Cleanup(func() { x.kfClearDraft(c) })
	x.a.kbRelated = kbRelNav // as ↑ from the input moves there: keyboard mode, which the message keys need
	x.a.focusList(c)
	x.until("the channel's list selecting its newest message", 5*time.Second, func() bool { return x.cv().KeyboardSelected() != "" })
	x.until("keyboard mode", 2*time.Second, func() bool { return x.a.KeyboardMode() })
	before := box.DocText()
	x.typeText("l")
	x.settle(200 * time.Millisecond)
	if got := box.DocText(); got != before || x.cv().KeyboardSelected() == "" {
		t.Fatalf("l on a selected message (its own key): the input went from %q to %q, the list selects %q", before, got, x.cv().KeyboardSelected())
	}
	x.typeText("k")
	x.until("the channel's input focused by the typing", 2*time.Second, func() bool { return x.kfBoxFocused(c) })
	if got, want := strings.TrimSpace(box.DocText()), strings.TrimSpace(before)+"k"; got != want {
		t.Fatalf("typed k with a message selected: the channel's input holds %q, want %q", got, want)
	}

	x.root = fakeslack.ThreadOpenRead
	x.wheelTo(x.root)
	x.click(x.replyBar())
	x.until("the thread drawn", 20*time.Second, func() bool {
		tv := x.threadView(x.ch, x.root)
		return tv != nil && tv.HasMessages() && x.threadFocused()
	})
	tc := x.a.convos[x.ch+"/"+x.root]
	t.Cleanup(func() { x.kfClearDraft(tc) })
	tv := x.threadView(x.ch, x.root)
	x.a.focusList(tc)
	x.until("the thread's list selecting a reply", 5*time.Second, func() bool { return x.kfListFocused(tv) })
	tbefore := x.box(x.ch, x.root).DocText()
	x.typeText("q")
	x.until("the reply box focused by the typing", 2*time.Second, func() bool { return x.kfBoxFocused(tc) })
	if got, want := strings.TrimSpace(x.box(x.ch, x.root).DocText()), strings.TrimSpace(tbefore)+"q"; got != want {
		t.Fatalf("typed q with a reply selected: the reply box holds %q, want %q", got, want)
	}
}

func TestThreadsAuditCases(t *testing.T) {
	t.Run("EscapeInThePane", testThreadsAuditEscapeInThePane)
	t.Run("WheelDropsTheListFocus", testThreadsAuditWheelDropsTheListFocus)
	t.Run("KeyboardModeOpensToTheList", testThreadsAuditKeyboardModeOpensToTheList)
	t.Run("EditKeyOpensTheEditClean", testThreadsAuditEditKeyOpensTheEditClean)
	t.Run("TypingOnAChannelTab", testThreadsAuditTypingOnAChannelTab)
	t.Run("ActivityKeysStayInTheInbox", testThreadsAuditActivityKeysStayInTheInbox)
	t.Run("KeyboardModeOnlyFromNavigation", testThreadsAuditKeyboardModeOnlyFromNavigation)
	t.Run("TwoKeysInOneFrame", testThreadsAuditTwoKeysInOneFrame)
	t.Run("ReplyBarCountsNoneForTheFocusedPane", testThreadsAuditReplyBarCountsNoneForTheFocusedPane)
	t.Run("FindInTheSplitViewsThread", testThreadsAuditFindInTheSplitViewsThread)
	t.Run("FindAfterTheSplitView", testThreadsAuditFindAfterTheSplitView)
	t.Run("FindInTheActivityPanesThread", testThreadsAuditFindInTheActivityPanesThread)
}

// testThreadsAuditEscapeInThePane: Escape with the thread list's keyboard
// focus marks the thread read (the pane stays), the next closes the pane;
// with the reply box's autocomplete open it closes the list only; in an
// inline edit it cancels the edit, and in keyboard mode the list takes the
// focus at the message. Neither of the last two marks anything read.
func testThreadsAuditEscapeInThePane(t *testing.T) {
	e := threadsAuditEnv(t, false)
	ch := fakeslack.ThreadsAuditChannel
	e.openChannel(ch)
	open := func(root string) (*convo, *messages.ThreadView) {
		t.Helper()
		e.a.OpenThread(ch, root)
		e.until("the thread", 15*time.Second, func() bool {
			tv := e.threadView(ch, root)
			return tv != nil && tv.ContentHeight() > 0
		})
		e.settle(300 * time.Millisecond)
		return e.a.convos[ch+"/"+root], e.threadView(ch, root)
	}

	// the list's keyboard focus: the view's Escape
	root := fakeslack.ThreadsAuditAllUnread
	c, tv := open(root)
	e.a.focusList(c)
	e.until("the thread's list focused", 5*time.Second, func() bool { return e.kfListFocused(tv) })
	marks, channelMarks := len(e.fs.ThreadsAuditMarks()), e.fs.CallCount("conversations.mark")
	e.key(key.NameEscape, 0)
	e.until("Escape from the list marks the thread read", 10*time.Second, func() bool { return len(e.fs.ThreadsAuditMarks()) == marks+1 })
	if e.a.secondary.kind != secThread {
		t.Fatal("the first Escape from the list closed the pane; Slack marks the thread read first")
	}
	if n := e.fs.CallCount("conversations.mark"); n != channelMarks {
		t.Errorf("Escape from the thread's list marked the channel read (%d conversations.mark)", n-channelMarks)
	}
	e.settle(500 * time.Millisecond)
	e.key(key.NameEscape, 0)
	e.until("the second Escape closes the pane", 5*time.Second, func() bool { return e.a.secondary.kind == secNone })

	// the reply box's autocomplete: closes, nothing else
	root = fakeslack.ThreadsAuditRead
	c, _ = open(root)
	e.a.FocusThreadComposer(ch, root)
	e.settle(300 * time.Millisecond)
	cb, _ := c.comp.(composerBox)
	t.Cleanup(func() { e.kfClearDraft(c) })
	e.typeText(":sm")
	e.until("the emoji autocomplete open", 5*time.Second, cb.PopupOpen)
	marks, channelMarks = len(e.fs.ThreadsAuditMarks()), e.fs.CallCount("conversations.mark")
	e.key(key.NameEscape, 0)
	e.settle(400 * time.Millisecond)
	if cb.PopupOpen() {
		t.Error("Escape left the reply box's autocomplete open")
	}
	if e.a.secondary.kind != secThread {
		t.Error("Escape with the autocomplete open closed the pane")
	}
	if n, m := len(e.fs.ThreadsAuditMarks()), e.fs.CallCount("conversations.mark"); n != marks || m != channelMarks {
		t.Errorf("Escape with the autocomplete open marked %d threads and %d channels read", n-marks, m-channelMarks)
	}
	e.kfClearDraft(c)

	// an inline edit of the viewer's reply: cancelled; in keyboard mode
	// the list then has the focus at it
	root = fakeslack.ThreadsAuditOwnFirst
	mine := fakeslack.ThreadsAuditReply(root, 0)
	c, tv = open(root)
	e.a.FocusThreadComposer(ch, root)
	e.settle(300 * time.Millisecond)
	e.kfUpToList(t, func() bool { return e.kfListFocused(tv) }) // keyboard mode: ↑ moves the focus to the list
	tv.Edit(mine)
	e.until("the inline edit open", 5*time.Second, func() bool { return tv.EditComposer() != nil })
	e.settle(300 * time.Millisecond)
	marks, channelMarks = len(e.fs.ThreadsAuditMarks()), e.fs.CallCount("conversations.mark")
	e.key(key.NameEscape, 0)
	e.until("Escape cancels the inline edit", 3*time.Second, func() bool { return tv.EditComposer() == nil })
	if e.a.secondary.kind != secThread {
		t.Error("Escape in the inline edit closed the pane")
	}
	if n, m := len(e.fs.ThreadsAuditMarks()), e.fs.CallCount("conversations.mark"); n != marks || m != channelMarks {
		t.Errorf("Escape in the inline edit marked %d threads and %d channels read", n-marks, m-channelMarks)
	}
	e.until("the list focused at the edited reply (keyboard mode)", 3*time.Second, func() bool { return tv.KeyboardSelected() == mine && e.kfListFocused(tv) })
}

// testThreadsAuditWheelDropsTheListFocus: the wheel scrolling the
// selected message out of the channel's list drops the list's keyboard
// focus, and a letter typed then goes to the channel's input.
func testThreadsAuditWheelDropsTheListFocus(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	t.Cleanup(func() { x.kfClearDraft(c) })
	x.a.focusList(c)
	x.until("the channel's list selecting its newest message", 5*time.Second, func() bool { return x.cv().KeyboardSelected() != "" })
	sel := x.cv().KeyboardSelected()
	r := x.cv().ListRect()
	at := image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
	x.until("the wheel took the selected message out of view", 20*time.Second, func() bool {
		if _, ok := x.row(sel); !ok {
			return true
		}
		x.scroll(at, -400)
		x.settle(300 * time.Millisecond)
		return false
	})
	x.settle(400 * time.Millisecond)
	if s := x.cv().KeyboardSelected(); s != "" {
		t.Fatalf("the wheel scrolled the selected message away and the list keeps the keyboard focus on %s; Slack's blurs it", s)
	}
	before := strings.TrimSpace(x.box(x.ch, "").DocText())
	x.typeText("w")
	x.until("the letter in the channel's input", 2*time.Second, func() bool {
		return strings.TrimSpace(x.box(x.ch, "").DocText()) == before+"w" && x.kfBoxFocused(c)
	})
}

// testThreadsAuditKeyboardModeOpensToTheList: a thread opened in keyboard
// mode (an arrow pressed, no click since) gives its list the focus with a
// message selected, not its reply box; one opened after a click focuses
// its box (focusInputOnMount).
func testThreadsAuditKeyboardModeOpensToTheList(t *testing.T) {
	x := openTopEnv(t)
	// a click first: the reply bar's open focuses the box
	x.root = fakeslack.ThreadOpenRead
	x.wheelTo(x.root)
	x.click(x.replyBar())
	x.until("the thread with its reply box focused", 20*time.Second, x.threadFocused)
	x.a.CloseSecondary()
	x.settle(300 * time.Millisecond)

	// keyboard mode (↑ moving the focus from the empty input to the list):
	// the menu's Reply in thread (setFocusInput, then the thread opens)
	// focuses the thread's list
	x.kfUpToList(t, func() bool { return x.cv().KeyboardSelected() != "" })
	x.a.SetThreadFocusInput(x.ch, x.root)
	x.a.OpenThread(x.ch, x.root)
	var tv *messages.ThreadView
	x.until("the thread drawn", 20*time.Second, func() bool {
		tv = x.threadView(x.ch, x.root)
		return tv != nil && tv.HasMessages()
	})
	x.settle(500 * time.Millisecond)
	if !x.kfListFocused(tv) || x.threadFocused() {
		t.Fatalf("opened in keyboard mode, the thread's list has the focus %v and its reply box %v; Slack's navigation focuses the list (THREAD_MESSAGE_LIST)", x.kfListFocused(tv), x.threadFocused())
	}
	if tv.KeyboardSelected() == "" {
		t.Error("the thread's list has the focus with no message selected")
	}
}

// The keyboard focus round's review (keyboard-focus-fixes): each through
// the real panes on fakeslack, synthetic content only.
//   - E on the viewer's own selected message opens its edit with the
//     message's text alone, in each OS's order of the key and its text;
//   - typing on a channel's Files tab goes nowhere, not into the hidden
//     Messages input;
//   - Activity's option+down keeps the focus in the inbox, and a thread
//     opened with Enter hands it back when it closes;
//   - keyboard mode comes from a Tab, F6 or arrow moving the focus to
//     something that isn't a text field, not a caret arrow;
//   - two keys in one frame land in order at the caret of a draft.

// kfKeyOrder is the order a platform sends a printable key's events in.
type kfKeyOrder string

const (
	kfWindows kfKeyOrder = "Windows" // WM_KEYDOWN, then WM_CHAR, then WM_KEYUP, in one frame
	kfX11     kfKeyOrder = "X11"     // xkb's key, then its text; the release in the next frame
	kfMacOS   kfKeyOrder = "macOS"   // interpretKeyEvents' text, then the key
)

// kfPressTyped sends key name with its character text in order o, at the
// router's selection as the window's input method does.
func (e *perfEnv) kfPressTyped(name key.Name, text string, o kfKeyOrder) {
	press := key.Event{Name: name, State: key.Press}
	release := key.Event{Name: name, State: key.Release}
	edit := key.EditEvent{Range: e.r.EditorState().Selection.Range, Text: text}
	switch o {
	case kfWindows:
		e.r.Queue(press, edit, release)
	case kfX11:
		e.r.Queue(press, edit)
		e.frame()
		e.r.Queue(release)
	case kfMacOS:
		e.r.Queue(edit, press, release)
	}
}

// kfUpToList gives the focused empty input's list the focus with ↑, as
// Accessibility's "Move focus to the message list, only if the message
// field is empty" does: an arrow moving the focus to the list, which is
// keyboard mode's way on. listFocused says when the list has it.
func (e *perfEnv) kfUpToList(t *testing.T, listFocused func() bool) {
	t.Helper()
	was := e.a.prefs.ComposerUpArrow
	e.a.prefs.ComposerUpArrow = 2
	t.Cleanup(func() { e.a.prefs.ComposerUpArrow = was })
	e.key(key.NameUpArrow, 0)
	e.until("↑ in the empty input focusing the list", 5*time.Second, listFocused)
	e.settle(200 * time.Millisecond)
	if !e.a.KeyboardMode() {
		t.Fatal("↑ moved the focus from the input to the list and keyboard mode stayed off; Slack's FocusEventManager turns it on")
	}
}

// kfSelectReply gives thread root's list the keyboard focus at reply ts:
// ↑ from its empty reply box (kfUpToList), then ↑ to the reply.
func (e *perfEnv) kfSelectReply(t *testing.T, ch, root, ts string, tv *messages.ThreadView) {
	t.Helper()
	e.a.FocusThreadComposer(ch, root)
	e.settle(300 * time.Millisecond)
	e.kfUpToList(t, func() bool { return e.kfListFocused(tv) })
	for i := 0; i < 40 && tv.KeyboardSelected() != ts; i++ {
		e.key(key.NameUpArrow, 0)
		e.settle(50 * time.Millisecond)
	}
	if tv.KeyboardSelected() != ts {
		t.Fatalf("↑ never selected the reply (at %q)", tv.KeyboardSelected())
	}
}

// testThreadsAuditEditKeyOpensTheEditClean: E on the viewer's own reply
// selected in a thread's list opens its inline edit holding the reply's
// text alone, in Windows' order of the key and its character, X11's and
// macOS'. On Windows and X11 the key came first: the list took it and
// dropped the focus to open the edit, the character was handed to the
// window's typing redirect on the drop's replay, and the edit opening in
// that frame took it ("e" + the text, which Enter then saved to Slack).
func testThreadsAuditEditKeyOpensTheEditClean(t *testing.T) {
	e := threadsAuditEnv(t, false)
	ch := fakeslack.ThreadsAuditChannel
	root := fakeslack.ThreadsAuditOwnFirst
	mine := fakeslack.ThreadsAuditReply(root, 0)
	e.openChannel(ch)
	e.a.OpenThread(ch, root)
	e.until("the thread", 15*time.Second, func() bool {
		tv := e.threadView(ch, root)
		return tv != nil && tv.ContentHeight() > 0
	})
	c, tv := e.a.convos[ch+"/"+root], e.threadView(ch, root)
	t.Cleanup(func() { e.kfClearDraft(c) })
	// the edit's text as a click's Edit opens it
	tv.Edit(mine)
	e.until("the edit opened by Edit", 5*time.Second, func() bool { return tv.EditComposer() != nil })
	e.settle(300 * time.Millisecond)
	want := strings.TrimSpace(tv.EditComposer().DocText())
	e.key(key.NameEscape, 0)
	e.until("the edit cancelled", 5*time.Second, func() bool { return tv.EditComposer() == nil })
	if want == "" {
		t.Fatal("the viewer's reply opened an empty edit")
	}
	for _, o := range []kfKeyOrder{kfWindows, kfX11, kfMacOS} {
		e.kfSelectReply(t, ch, root, mine, tv)
		e.kfPressTyped("E", "e", o)
		e.until(string(o)+": the inline edit open", 5*time.Second, func() bool { return tv.EditComposer() != nil })
		e.settle(300 * time.Millisecond)
		if got := strings.TrimSpace(tv.EditComposer().DocText()); got != want {
			t.Fatalf("%s order: E opened the edit holding %q, want the reply's text %q alone", o, got, want)
		}
		e.key(key.NameEscape, 0)
		e.until(string(o)+": the edit cancelled", 5*time.Second, func() bool { return tv.EditComposer() == nil })
		e.settle(200 * time.Millisecond)
	}
}

// testThreadsAuditTypingOnAChannelTab: on a channel's Files & links tab,
// where Slack draws no message input, typing with nothing focused goes
// nowhere, and Mod+V pastes nothing into the Messages input later. The
// letters went into the hidden input's draft, and the shortcut waited in
// it for the next focus, pasting whatever the clipboard held then.
func testThreadsAuditTypingOnAChannelTab(t *testing.T) {
	sz := fakeslack.Small
	sz.Files = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	ch := fakeslack.FilesChannelID
	e.openChannel(ch)
	e.until("the channel's tabs and input", 10*time.Second, func() bool {
		c := e.a.convos[ch+"/"]
		return e.a.data.tabsDone[ch] && c != nil && c.comp != nil
	})
	c := e.a.convos[ch+"/"]
	t.Cleanup(func() { e.kfClearDraft(c) })
	box, _ := c.comp.(composerBox)
	before := box.DocText()
	idx := -1
	tabs := e.a.channelTabs(ch)
	for i, tb := range tabs {
		if i > 0 && isFilesTab(tb) {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("no Files & links tab")
	}
	e.a.selectChannelTab(ch, idx, tabs[idx])
	e.until("the Files & links view", 5*time.Second, func() bool { return e.a.filesTabView(ch) != nil })
	e.kfNothingFocused(t)
	for _, s := range []string{"t", "e", "s", "t"} {
		e.typeText(s)
		e.frame()
	}
	e.key("V", key.ModShortcut)
	e.settle(400 * time.Millisecond)
	if got := box.DocText(); got != before {
		t.Fatalf("typed on the Files tab with nothing focused: the hidden Messages input went from %q to %q; Slack draws no input there", before, got)
	}
	e.a.chTab[ch] = 0
	e.until("Messages again", 5*time.Second, func() bool { return e.a.filesTabView(ch) == nil })
	c.comp.Focus()
	e.settle(400 * time.Millisecond)
	if e.r.ClipboardRequested() {
		e.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("a later clipboard")) }})
		e.settle(300 * time.Millisecond)
		t.Fatalf("Mod+V pressed on the Files tab pasted into the input once it had the focus (now %q)", box.DocText())
	}
}

// testThreadsAuditActivityKeysStayInTheInbox: option+down onto a thread
// item opens it beside the inbox and leaves the keys to the inbox
// (preventMoveFocus): X picks the row instead of going into the thread's
// reply box, Escape closes the item. Enter opens it with the focus in the
// thread (keyboard mode: its list), and once Escape has closed it the
// inbox has the keys again (onViewClosed).
func testThreadsAuditActivityKeysStayInTheInbox(t *testing.T) {
	e := newActShell(t)
	ch, ts := fakeslack.ViewsChannel, fakeslack.ViewsThreadUnread
	e.fs.PostAtQuiet(ch, ts, "U0FAKE00001", "a synthetic question for the team")
	e.fs.ReplyAtQuiet(ch, ts, "1762600100.000100", fakeslack.SelfID, "a synthetic answer")
	e.fs.ReplyAtQuiet(ch, ts, "1762600200.000100", "U0FAKE00002", "a synthetic follow-up")
	cmOpenActivity(e)
	e.openRow() // a click: the inbox has the focus
	for i := 0; i < 40 && e.activity().OpenedItem() != "fa-thread"; i++ {
		e.key(key.NameDownArrow, key.ModAlt)
		e.frames(4)
	}
	if k := e.activity().OpenedItem(); k != "fa-thread" {
		t.Fatalf("option+down never opened the thread item (at %q)", k)
	}
	box := func() string {
		if c := e.a.convos[ch+"/"+ts]; c != nil {
			if cb, ok := c.comp.(composerBox); ok {
				return cb.DocText()
			}
		}
		return ""
	}
	e.until("the thread beside the inbox", func() bool {
		c := e.a.convos[ch+"/"+ts]
		if c == nil || !e.a.secondary.open() || e.a.secondary.kind != secThread {
			return false
		}
		tl, ok := c.list.(threadList)
		return ok && tl.HasMessages()
	})
	e.frames(20)
	before := box()
	e.rt.Queue(key.Event{Name: "X", State: key.Press}, key.EditEvent{Text: "x"}, key.Event{Name: "X", State: key.Release})
	e.frames(10)
	if got := box(); got != before {
		t.Fatalf("X after option+down onto a thread item went into the thread's reply box (%q, was %q); Slack's open keeps the keys in the inbox (preventMoveFocus)", got, before)
	}
	e.key(key.NameEscape, 0)
	e.frames(10)
	if e.a.secondary.open() {
		t.Fatal("Escape after option+down left the thread item open; with the keys in the inbox it closes the item")
	}

	// Enter: the thread takes the keys, and gives them back as it closes
	e.key(key.NameReturn, 0)
	e.until("Enter's thread with its list focused", func() bool {
		return e.a.secondary.open() && e.a.threadListFocused(layout.Context{Source: e.rt.Source()})
	})
	for i := 0; i < 3 && e.a.secondary.open(); i++ {
		e.key(key.NameEscape, 0)
		e.frames(10)
	}
	if e.a.secondary.open() {
		t.Fatal("three Escapes left Enter's thread open")
	}
	e.key(key.NameUpArrow, 0)
	e.key(key.NameReturn, 0)
	e.until("↑ and Enter in the inbox after the thread closed", func() bool {
		k := e.activity().OpenedItem()
		return k != "" && k != "fa-thread"
	})
}

// testThreadsAuditKeyboardModeOnlyFromNavigation: a caret arrow in the
// message input turns no keyboard mode on, so a thread opened after it
// without a click (a notification's) leaves the focus in the input, where
// the next letters go; ↑ moving the focus to the list turns it on.
func testThreadsAuditKeyboardModeOnlyFromNavigation(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	box := x.box(x.ch, "")
	t.Cleanup(func() { x.kfClearDraft(c) })
	c.comp.Focus()
	x.settle(200 * time.Millisecond)
	before := box.DocText()
	x.typeText("on it")
	x.settle(100 * time.Millisecond)
	x.key(key.NameLeftArrow, 0) // the caret, in the input
	x.settle(200 * time.Millisecond)
	if x.a.KeyboardMode() {
		t.Fatal("← moving the caret in the message input turned keyboard mode on; Slack's comes only from a focus moved to something that isn't an input")
	}
	x.root = fakeslack.ThreadOpenNewest // on screen: no wheel to it
	x.a.OpenThread(x.ch, x.root)        // as a notification's click: no press in the window
	x.until("the thread drawn", 20*time.Second, func() bool {
		tv := x.threadView(x.ch, x.root)
		return tv != nil && tv.HasMessages()
	})
	x.settle(500 * time.Millisecond)
	if !x.kfBoxFocused(c) {
		t.Fatal("the thread opened after a caret arrow took the focus out of the message input")
	}
	x.typeText("!")
	x.settle(200 * time.Millisecond)
	if got := box.DocText(); !strings.Contains(got, "!") || !strings.HasPrefix(got, before) {
		t.Fatalf("the letter typed next went elsewhere: the input holds %q", got)
	}
	x.a.CloseSecondary()
	x.kfClearDraft(c)
	c.comp.Focus()
	x.settle(200 * time.Millisecond)
	x.kfUpToList(t, func() bool { return x.cv().KeyboardSelected() != "" })
}

// testThreadsAuditTwoKeysInOneFrame: two keys typed before the frame that
// redirects them land in order at the caret of a draft, from nothing
// focused and from the channel's list. Their EditEvents carry the
// window's ranges for its empty input model, {0,0} then {1,1}; the
// second was replayed into the input with its range and went in at its
// offset ("hello" + "a", "b" became "hbelloa").
func testThreadsAuditTwoKeysInOneFrame(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	box := x.box(x.ch, "")
	t.Cleanup(func() { x.kfClearDraft(c) })
	for _, from := range []string{"nothing focused", "the list"} {
		x.kfClearDraft(c)
		box.InsertText("hello")
		x.settle(200 * time.Millisecond)
		before := box.DocText()
		if from == "the list" {
			x.a.focusList(c)
			x.until("the channel's list focused", 5*time.Second, func() bool { return x.cv().KeyboardSelected() != "" })
		} else {
			x.kfNothingFocused(t)
		}
		// k and w: not a selected message's own letters (msgActionKeys)
		x.r.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "k"}, key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "w"})
		x.until(from+": the input focused by the typing", 2*time.Second, func() bool { return x.kfBoxFocused(c) })
		x.settle(200 * time.Millisecond)
		if got, want := strings.TrimSpace(box.DocText()), strings.TrimSpace(before)+"kw"; got != want {
			t.Fatalf("from %s, k and w in one frame into the draft %q: %q, want %q", from, before, got, want)
		}
	}
}

// The keyboard focus round's smaller fixes (keyboard-focus-fixes'
// MINORs), through the real panes on fakeslack, synthetic content only.

// TestKeyboardFocusAltGrTypesNoPaste: AltGr+V, which Windows sends as
// Ctrl+Alt+V, types its character ("@" on Czech, Hungarian and Croatian
// layouts) into the input with nothing focused and pastes nothing: Slack's
// zQkO wants isCmdKey with e.key "v", and e.key is "@".
func TestKeyboardFocusAltGrTypesNoPaste(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	box := x.box(x.ch, "")
	t.Cleanup(func() { x.kfClearDraft(c) })
	x.kfNothingFocused(t)
	before := box.DocText()
	altGr := key.ModShortcut | key.ModAlt
	x.r.Queue(key.Event{Name: "V", Modifiers: altGr, State: key.Press},
		key.EditEvent{Range: x.r.EditorState().Selection.Range, Text: "@"},
		key.Event{Name: "V", Modifiers: altGr, State: key.Release})
	x.until("the @ in the input", 2*time.Second, func() bool { return x.kfBoxFocused(c) })
	x.settle(300 * time.Millisecond)
	if got, want := strings.TrimSpace(box.DocText()), strings.TrimSpace(before)+"@"; got != want {
		t.Errorf("AltGr+V with nothing focused: the input holds %q, want %q", got, want)
	}
	if x.r.ClipboardRequested() {
		t.Error("AltGr+V asked for the clipboard: it pasted as Mod+V")
	}
}

func TestKeyboard(t *testing.T) {
	t.Run("KeyboardFocusComposedTextOnly", testKeyboardFocusComposedTextOnly)
	t.Run("KeyboardFocusPressDropsPendingListFocus", testKeyboardFocusPressDropsPendingListFocus)
	t.Run("KeyboardFocusFindBarTakesEscape", testKeyboardFocusFindBarTakesEscape)
	t.Run("InputIdleSeesFocusedWidgetKeys", testInputIdleSeesFocusedWidgetKeys)
	t.Run("InputIdleSeesScroll", testInputIdleSeesScroll)
	t.Run("InputIdleSeesGrabbedDrag", testInputIdleSeesGrabbedDrag)
}

// testKeyboardFocusComposedTextOnly: with nothing focused, an input
// method's marked text (a dead key's, a CJK composition's first key)
// stays out of the message input, and the committed text goes in with the
// focus: "か", not "kか".
func testKeyboardFocusComposedTextOnly(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	box := x.box(x.ch, "")
	t.Cleanup(func() { x.kfClearDraft(c) })
	x.kfNothingFocused(t)
	before := box.DocText()
	// setMarkedText("k"): the text, then the composition over it
	x.r.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "k"}, key.CompositionEvent{Start: 0, End: 1})
	x.settle(300 * time.Millisecond)
	if got := box.DocText(); got != before || !x.r.Source().Focused(nil) {
		t.Fatalf("an input method's marked text with nothing focused: the input went from %q to %q (nothing focused %v)", before, got, x.r.Source().Focused(nil))
	}
	// insertText("か"): the commit over the marked text, the composition closed
	x.r.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 1}, Text: "か"}, key.CompositionEvent{Start: -1, End: -1})
	x.until("the committed text in the input", 2*time.Second, func() bool { return x.kfBoxFocused(c) })
	x.settle(200 * time.Millisecond)
	if got, want := strings.TrimSpace(box.DocText()), strings.TrimSpace(before)+"か"; got != want {
		t.Errorf("the composition committed: the input holds %q, want %q", got, want)
	}
}

// testKeyboardFocusPressDropsPendingListFocus: a thread opened in keyboard
// mode gives its list the focus once its replies are drawn, unless a click
// came first: a click in the message input while the replies load keeps
// the focus there when they arrive.
func testKeyboardFocusPressDropsPendingListFocus(t *testing.T) {
	x := openTopEnv(t)
	c := x.a.convos[x.ch+"/"]
	t.Cleanup(func() { x.kfClearDraft(c) })
	c.comp.Focus()
	x.settle(200 * time.Millisecond)
	x.kfUpToList(t, func() bool { return x.cv().KeyboardSelected() != "" })
	x.root = fakeslack.ThreadOpenNewest // on screen: no wheel to it
	x.fs.SetFault("conversations.replies", fakeslack.Fault{Delay: time.Second, Times: 3})
	t.Cleanup(func() { x.fs.SetFault("conversations.replies", fakeslack.Fault{}) })
	asked := x.fs.CallCount("conversations.replies")
	x.a.OpenThread(x.ch, x.root)
	x.until("the replies asked for", 10*time.Second, func() bool { return x.fs.CallCount("conversations.replies") > asked })
	r := c.compRect
	x.click(image.Pt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2))
	x.until("the click's focus in the input", 3*time.Second, func() bool { return x.kfBoxFocused(c) })
	x.until("the thread drawn", 20*time.Second, func() bool {
		tv := x.threadView(x.ch, x.root)
		return tv != nil && tv.HasMessages()
	})
	x.settle(500 * time.Millisecond)
	if tv := x.threadView(x.ch, x.root); x.kfListFocused(tv) || !x.kfBoxFocused(c) {
		t.Errorf("the thread's replies arrived after a click in the message input: its list has the focus %v, the input %v; the click's focus stays", x.kfListFocused(tv), x.kfBoxFocused(c))
	}
}

// testKeyboardFocusFindBarTakesEscape: Escape in the thread's search bar
// (Mod+F under find_in_thread) closes the bar, and only that: the shell's
// "Close / mark as read" reads keys first and took it (the channel marked
// read, the bar left open). ThreadSearchBar's onKeyDown handles Escape
// itself (preventDefault, then close).
func testKeyboardFocusFindBarTakesEscape(t *testing.T) {
	x := openTopEnv(t)
	x.a.data.core.SetExperimentGroup("find_in_thread", "on")
	x.root = fakeslack.ThreadOpenNewest // on screen: no wheel to it
	x.a.OpenThread(x.ch, x.root)
	x.until("the thread drawn", 20*time.Second, func() bool {
		tv := x.threadView(x.ch, x.root)
		return tv != nil && tv.HasMessages()
	})
	x.a.FocusThreadComposer(x.ch, x.root)
	x.until("the thread with its reply box focused", 5*time.Second, x.threadFocused)
	tv := x.threadView(x.ch, x.root)
	x.key("F", key.ModShortcut)
	x.until("the thread's search bar focused", 3*time.Second, func() bool { return findFocused(layout.Context{Source: x.r.Source()}, tv) })
	x.settle(300 * time.Millisecond)
	marks := x.fs.CallCount("conversations.mark")
	x.key(key.NameEscape, 0)
	x.until("Escape closing the search bar", 3*time.Second, func() bool { return tv.FindBar().Empty() })
	x.settle(300 * time.Millisecond)
	if !x.a.secondary.open() || x.a.secondary.kind != secThread {
		t.Error("Escape in the search bar closed the thread pane")
	}
	if n := x.fs.CallCount("conversations.mark"); n != marks {
		t.Errorf("Escape in the search bar marked the channel read (%d conversations.mark)", n-marks)
	}
}

// The focused view container, as Slack's focus manager keeps it
// (getFocusedContainer): the reply bar counts no "Unread" for the thread
// the focused secondary view shows (MessageWrapper), and Mod+F finds in
// the thread of the focused container: the split view's, and the one the
// Activity tab's own pane draws (find_in_thread). Synthetic people and
// text only.

// testThreadsAuditReplyBarCountsNoneForTheFocusedPane: an unread thread's
// reply bar shows "Unread"; with the thread open in the side pane and the
// pane focused (its reply box) in the active window the bar counts none
// (isSecondaryViewFocused); the window inactive, the focus nowhere, or
// the focus back in the channel's input, the mark is back: Slack's
// ViewContainer onBlur nulls the focused container when the focus leaves
// for nothing, the window's included. The thread is held unread
// (Mark unread) so the open pane marks nothing read meanwhile.
func testThreadsAuditReplyBarCountsNoneForTheFocusedPane(t *testing.T) {
	e, fs := replyBarEnv(t)
	ch := fs.ChannelIDs()[2]
	fs.SetThreadsByChannel(map[string]int{ch: 1})
	replier := fs.UserIDs()[3]
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question for the pane")
	e.openChannel(ch)
	cv := replyBarRows(e, ch, root)
	reply := fs.PushFollowedReplyLive(ch, root, replier, "a synthetic answer, unread", false)
	unread := func() bool { _, u, _ := cv.ReplyBarState(root); return u }
	e.until("the thread's Unread mark", 20*time.Second, unread)
	if err := e.a.data.core.MarkThreadUnread(context.Background(), ch, root, reply); err != nil {
		t.Fatal(err)
	}
	e.a.focused = true

	e.a.OpenThread(ch, root)
	e.until("the thread pane with its reply box", 15*time.Second, func() bool {
		tv := e.threadView(ch, root)
		c := e.a.convos[ch+"/"+root]
		return tv != nil && len(tv.RowRects()) > 0 && c != nil && c.comp != nil
	})
	e.a.FocusThreadComposer(ch, root)
	if !e.untilSoft(5*time.Second, func() bool { return !unread() }) {
		t.Fatal("with the thread open in the focused side pane its reply bar still says Unread; Slack's counts none (isSecondaryViewFocused)")
	}
	e.a.focused = false
	if !e.untilSoft(5*time.Second, unread) {
		t.Fatal("the window inactive, the reply bar still counts none for the pane's thread; Slack's focused container is null then (ViewContainer onBlur)")
	}
	e.a.focused = true
	e.until("no mark again in the active window", 5*time.Second, func() bool { return !unread() })
	e.r.Source().Execute(key.FocusCmd{})
	if !e.untilSoft(5*time.Second, unread) {
		t.Fatal("with the focus nowhere, the reply bar still counts none for the pane's thread; Slack's focused container is null then")
	}
	e.a.FocusThreadComposer(ch, root)
	e.until("no mark with the pane focused again", 5*time.Second, func() bool { return !unread() })
	e.a.focusChannelComposer(ch)
	e.until("the mark back with the channel's input focused", 5*time.Second, unread)
}

// findFocused reports whether tv's search bar has the key focus.
func findFocused(src layout.Context, tv *messages.ThreadView) bool {
	return tv != nil && tv.FindFocused(src)
}

// testThreadsAuditFindInTheSplitViewsThread: Mod+F with the split view's
// thread focused opens that thread's search bar (getFocusedContainer
// Split), not the channel's search.
func testThreadsAuditFindInTheSplitViewsThread(t *testing.T) {
	x := openTopEnv(t)
	x.a.data.core.SetExperimentGroup("find_in_thread", "on")
	x.root = fakeslack.ThreadOpenRead
	x.wheelTo(x.root)
	x.a.OpenSplit("c/" + x.ch + "/t/" + x.root)
	var tv *messages.ThreadView
	x.until("the split view's thread drawn", 20*time.Second, func() bool {
		x.a.inPane(paneSplit, func() { tv = x.threadView(x.ch, x.root) })
		return x.a.splitOpen() && tv != nil && len(tv.RowRects()) > 0
	})
	x.settle(500 * time.Millisecond)
	if !x.a.split.focus {
		t.Fatal("the split view didn't take the focus")
	}
	x.key("F", key.ModShortcut)
	x.until("the split view's thread search bar focused", 3*time.Second, func() bool {
		return findFocused(layout.Context{Source: x.r.Source()}, tv)
	})
}

// testThreadsAuditFindAfterTheSplitView: with a thread open in the split
// view, which had the focus, a keyboard navigation of the main view (⌘K's
// Enter: a channel there, its input focused) makes Mod+F the main view's
// search, not the split thread's search bar. The focused container is the
// one the key focus is in (ViewContainer onFocus), not the side of the
// last press: the main view's input took the focus with no press.
func testThreadsAuditFindAfterTheSplitView(t *testing.T) {
	x := openTopEnv(t)
	x.a.data.core.SetExperimentGroup("find_in_thread", "on")
	x.root = fakeslack.ThreadOpenNewest // on screen: its root loaded, no wheel to it
	x.a.OpenSplit("c/" + x.ch + "/t/" + x.root)
	var tv *messages.ThreadView
	x.until("the split view's thread drawn", 20*time.Second, func() bool {
		x.a.inPane(paneSplit, func() { tv = x.threadView(x.ch, x.root) })
		return x.a.splitOpen() && tv != nil && len(tv.RowRects()) > 0
	})
	x.settle(500 * time.Millisecond)
	other := x.fs.ChannelIDs()[2]
	x.a.Navigate("c/" + other)
	x.until("the main view's input focused", 15*time.Second, func() bool {
		c := x.a.convos[other+"/"]
		return c != nil && x.kfBoxFocused(c)
	})
	x.settle(300 * time.Millisecond)
	x.key("F", key.ModShortcut)
	x.settle(500 * time.Millisecond)
	if findFocused(layout.Context{Source: x.r.Source()}, tv) {
		t.Fatal("Mod+F in the main view's input opened the split view's thread search; the key focus was in the main view (getFocusedContainer Primary)")
	}
	if !x.a.splitOpen() {
		t.Fatal("the split view closed")
	}
}

// testThreadsAuditFindInTheActivityPanesThread: on the Activity tab with
// its persistent detail panel (the Primary view beside the inbox), Mod+F
// with the reply box of the thread the pane draws focused opens that
// thread's search bar (getFocusedContainer Primary on the ActivityInbox
// tab showing a Thread), not the channel's search.
func testThreadsAuditFindInTheActivityPanesThread(t *testing.T) {
	e := newActShell(t)
	crPersistent(e)
	e.ca.SetExperimentGroup("find_in_thread", "on")
	// the fixture's thread item (fa-thread) is this thread: its messages
	// where conversations.replies serves them (the views fixture answers
	// them only to the Threads view's getView)
	ch, ts := fakeslack.ViewsChannel, fakeslack.ViewsThreadUnread
	e.fs.PostAtQuiet(ch, ts, "U0FAKE00001", "a synthetic question for the team")
	e.fs.ReplyAtQuiet(ch, ts, "1762600100.000100", fakeslack.SelfID, "a synthetic answer")
	e.fs.ReplyAtQuiet(ch, ts, "1762600200.000100", "U0FAKE00002", "a synthetic follow-up")
	cmOpenActivity(e)
	for i := 0; i < 40 && e.activity().OpenedItem() != "fa-thread"; i++ {
		e.activity().StepItem(1, false)
		e.frames(5)
	}
	if k := e.activity().OpenedItem(); k != "fa-thread" {
		t.Fatalf("stepping through the inbox never opened the thread item (at %q)", k)
	}
	var tl threadList
	e.until("the pane's thread drawn with its reply box", func() bool {
		c := e.a.convos[ch+"/"+ts]
		if c == nil {
			return false
		}
		var ok bool
		tl, ok = c.list.(threadList)
		_, box := c.comp.(composerBox)
		return ok && box && len(tl.RowRects()) > 0
	})
	if e.a.secondary.open() {
		t.Fatalf("the item opened as a secondary view (%v), not in the Activity tab's own pane", e.a.secondary.kind)
	}
	e.a.FocusThreadComposer(ch, ts)
	e.frames(5)
	src := layout.Context{Source: e.rt.Source()}
	if cb, ok := e.a.convos[ch+"/"+ts].comp.(composerBox); !ok || !src.Focused(cb.FocusTag()) {
		t.Fatal("the pane's reply box didn't take the focus")
	}
	e.key("F", key.ModShortcut)
	e.until("the pane's thread search bar focused", func() bool { return findFocused(src, tl.ThreadView) })
}

// A focused widget that claims plain Escape (shortcut.OwnEscape: a Lists
// cell, its editor, the list search) gets it; without the claim the
// shell's "Close / mark as read" binding, read first in the frame, takes it.
func TestEscapeOwners(t *testing.T) {
	a := navTestApp(t)
	var r input.Router
	var ops op.Ops
	var w int
	claim := false
	got := 0
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(400, 300)), Source: r.Source(), Now: time.Now()}
		a.keys.process(gtx, a)
		if claim {
			shortcut.OwnEscape(&w)
		}
		for {
			e, ok := gtx.Event(key.FocusFilter{Target: &w}, key.Filter{Focus: &w, Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := e.(key.Event); ok && ke.State == key.Press {
				got++
			}
		}
		area := clip.Rect{Max: image.Pt(400, 300)}.Push(gtx.Ops)
		event.Op(gtx.Ops, &w)
		area.Pop()
		r.Frame(&ops)
	}
	esc := func() {
		r.Queue(key.Event{Name: key.NameEscape, State: key.Press}, key.Event{Name: key.NameEscape, State: key.Release})
		frame()
		frame()
	}
	frame()
	r.Source().Execute(key.FocusCmd{Tag: &w})
	frame()
	frame()
	esc()
	if got != 0 {
		t.Fatal("Escape reached an unclaimed widget before the shell's binding")
	}
	claim = true
	frame()
	esc()
	if got != 1 {
		t.Fatalf("the claiming widget got %d Escapes", got)
	}
}

// cmd/clack's trim waits for a pause in input (inputidle), and input is
// whatever the window's router is queued, whichever widget takes it (Gio
// patch 32): the review of 2026-11-16 found keyboard navigation and text
// fields other than the composer, grabbed drags and popovers reading as
// idle when only root handlers and the composer noted input.

// rootFrame lays out the App's root input handling in App.Layout's order
// around body, which registers its own handlers: the root pointer reader
// and the shortcut area first (under everything), the window-wide
// pass-through tracker last (over everything).
func rootFrame(f *navFrame, body func(gtx layout.Context)) {
	f.ops.Reset()
	gtx := layout.Context{Ops: &f.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 600)), Source: f.r.Source(), Now: time.Now()}
	f.a.readRootPointer(gtx)
	f.a.keys.process(gtx, f.a)
	body(gtx)
	f.a.rootPointer(gtx)
	f.r.Frame(&f.ops)
}

// noted reports whether input was noted since t0.
func noted(t0 time.Time) bool { return inputidle.Since() <= time.Since(t0) }

// A focused widget other than the composer (the message list's arrow-key
// navigation, a plugin's or Block Kit's text field) takes its keys, and
// they count.
func testInputIdleSeesFocusedWidgetKeys(t *testing.T) {
	f := &navFrame{a: navTestApp(t)}
	var list int
	got := 0
	focus := true
	body := func(gtx layout.Context) {
		for {
			e, ok := gtx.Event(key.FocusFilter{Target: &list}, key.Filter{Focus: &list, Name: key.NameDownArrow})
			if !ok {
				break
			}
			if ke, ok := e.(key.Event); ok && ke.State == key.Press {
				got++
			}
		}
		area := clip.Rect{Max: image.Pt(800, 600)}.Push(gtx.Ops)
		event.Op(gtx.Ops, &list)
		area.Pop()
		if focus {
			gtx.Execute(key.FocusCmd{Tag: &list})
			focus = false
		}
	}
	for i := 0; i < 3; i++ { // the focus lands a frame later
		rootFrame(f, body)
	}
	time.Sleep(30 * time.Millisecond)
	t0 := time.Now()
	for i := 0; i < 5; i++ {
		f.r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press}, key.Event{Name: key.NameDownArrow, State: key.Release})
		rootFrame(f, body)
	}
	if got != 5 {
		t.Fatalf("the focused widget took %d of 5 presses", got)
	}
	if !noted(t0) {
		t.Errorf("5 presses a focused widget took didn't count as input (the last input %v ago)", inputidle.Since())
	}
}

// A wheel scroll counts, and the scrollable under the root still gets all
// of it.
func testInputIdleSeesScroll(t *testing.T) {
	f := &navFrame{a: navTestApp(t)}
	var list int
	var got float32
	body := func(gtx layout.Context) {
		for {
			e, ok := gtx.Event(pointer.Filter{Target: &list, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -10000, Max: 10000}})
			if !ok {
				break
			}
			if pe, ok := e.(pointer.Event); ok && pe.Kind == pointer.Scroll {
				got += pe.Scroll.Y
			}
		}
		area := clip.Rect{Max: image.Pt(800, 600)}.Push(gtx.Ops)
		event.Op(gtx.Ops, &list)
		area.Pop()
	}
	rootFrame(f, body)
	rootFrame(f, body)
	time.Sleep(30 * time.Millisecond)
	t0 := time.Now()
	f.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(400, 300), Scroll: f32.Pt(0, 120)})
	rootFrame(f, body)
	rootFrame(f, body)
	if got != 120 {
		t.Errorf("the scrollable got %v of the 120 scrolled", got)
	}
	if !noted(t0) {
		t.Errorf("the scroll didn't count as input (the last input %v ago)", inputidle.Since())
	}
}

// A drag a widget grabbed (a text selection, a column resize) goes to that
// widget alone, the root's handler included out, and counts.
func testInputIdleSeesGrabbedDrag(t *testing.T) {
	f := &navFrame{a: navTestApp(t)}
	var grip int
	drags := 0
	body := func(gtx layout.Context) {
		for {
			e, ok := gtx.Event(pointer.Filter{Target: &grip, Kinds: pointer.Press | pointer.Drag | pointer.Release})
			if !ok {
				break
			}
			pe, ok := e.(pointer.Event)
			if !ok {
				continue
			}
			switch pe.Kind {
			case pointer.Press:
				gtx.Execute(pointer.GrabCmd{Tag: &grip, ID: pe.PointerID})
			case pointer.Drag:
				drags++
			}
		}
		area := clip.Rect{Max: image.Pt(800, 600)}.Push(gtx.Ops)
		event.Op(gtx.Ops, &grip)
		area.Pop()
	}
	rootFrame(f, body)
	f.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(100, 100)})
	rootFrame(f, body)
	rootFrame(f, body)
	time.Sleep(30 * time.Millisecond)
	t0 := time.Now()
	before := f.a.ptrWin
	for i := 1; i <= 5; i++ {
		// a move with the button held: the router makes it a Drag
		f.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(100+float32(20*i), 100)})
		rootFrame(f, body)
	}
	if drags == 0 {
		t.Fatal("the grabbing widget got no drags")
	}
	if f.a.ptrWin != before {
		t.Fatalf("the root tracker followed the grabbed drag (%v to %v), so this no longer tests input only the router sees", before, f.a.ptrWin)
	}
	if !noted(t0) {
		t.Errorf("a grabbed drag didn't count as input (the last input %v ago)", inputidle.Since())
	}
}
