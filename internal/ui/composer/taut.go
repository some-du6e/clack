package composer

import (
	"context"
	"encoding/json"
	"log"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/taut"
)

// Taut plugin support for the composer (docs/PLUGINS-taut.md).
//
// The composer routes Slack's named actions through taut.Dispatch with
// Slack's argument shapes, so plugins that patch those thunks (SilentTyping,
// OwlMode, NativeAtChannel, AnonymizeFilenames, PrivateChannel…) see and
// change them exactly as in Slack. With no plugin patching a name, every
// call site takes its old direct path: one atomic load decides, and
// nothing is allocated (see BenchmarkThunkGuard / TestRoutingAllocs).
//
// The pattern is the same everywhere:
//
//	if t := currentTaut(); t.ThunkPatched(thX) {
//		… taut.Dispatch(ctx, t, thX, xArgs{…}, func(ctx, a xArgs) (R, error) { …native… })
//	} else {
//		…native, unchanged…
//	}
//
// The closure is only built inside the patched branch. A shared helper that
// took the native as a parameter would make the caller's closure escape
// (and allocate) even when nothing is patched.

// Slack's thunk names the composer dispatches.
const (
	thTyping         = "currentUserStartedTyping"
	thTypingEnded    = "currentUserEndedTyping"
	thPrepareAndSend = "prepareAndSendMessage"
	thSendMessage    = "sendMessage"
	thDraftCreate    = "syncDraftCreate"
	thDraftUpdate    = "syncDraftUpdates"
	thDraftDelete    = "deleteDraftApi"
	thPendingFile    = "addAndUploadPendingFile"
	thUploadFiles    = "uploadFiles"
	thACChannels     = "autocompleteChannels"
	thACMembers      = "autocompleteMembers"
)

var tautRef atomic.Pointer[taut.Taut]

// SetTaut connects the composer to the plugin system (the ui root calls it
// next to taut.New, and again after an account switch; nil disconnects).
func SetTaut(t *taut.Taut) {
	extendTaut(t)
	tautRef.Store(t)
}

// currentTaut is the plugin system, or nil. Every *taut.Taut method the
// composer uses on the hot path is nil-safe or guarded here.
func currentTaut() *taut.Taut { return tautRef.Load() }

// tautCtx bounds a synchronous JS round trip made on the UI goroutine
// (inline markup parsing, link transforms). Plugins answer in well under a
// millisecond; a wedged plugin must not freeze typing.
const tautSyncTimeout = 150 * time.Millisecond

// tautSyncOff is when synchronous plugin calls may run again (unix ns).
// tautSyncTrip timeouts in a row turn them all off for tautSyncPause: the
// timeout is per call, and a parse runs per line, so a wedged plugin would
// otherwise cost 150 ms per line on every frame. (One slow call, e.g. the
// runtime's first, doesn't trip it.)
var (
	tautSyncOff   atomic.Int64
	tautSyncSlow  atomic.Int32
	tautSyncTrip  = int32(3)
	tautSyncPause = 30 * time.Second
)

func tautSyncAllowed() bool { return time.Now().UnixNano() >= tautSyncOff.Load() }

// tautSyncDone counts timeouts and trips the breaker.
func tautSyncDone(ctx context.Context, what string) {
	if ctx.Err() == nil {
		tautSyncSlow.Store(0)
		return
	}
	if tautSyncSlow.Add(1) >= tautSyncTrip {
		tautSyncSlow.Store(0)
		tautSyncOff.Store(time.Now().Add(tautSyncPause).UnixNano())
		log.Printf("composer: plugin %s timed out (%v) %d times in a row; skipping plugin markup and link transforms for %v", what, tautSyncTimeout, tautSyncTrip, tautSyncPause)
	}
}

// ---- Slack's argument shapes ----

type typingArgs struct {
	ChannelID string `json:"channelId"`
	ThreadTs  string `json:"threadTs,omitempty"`
}

// prepareSendArgs is prepareAndSendMessage's options object. Slack's
// composer passes the Quill delta; Clack also passes the blocks and the
// mrkdwn fallback it built from it, so plugins needn't convert.
type prepareSendArgs struct {
	ChannelID       string          `json:"channelId"`
	ReplyToTs       string          `json:"replyToTs,omitempty"`
	Delta           map[string]any  `json:"delta,omitempty"`
	Text            string          `json:"text"`
	Blocks          json.RawMessage `json:"blocks,omitempty"`
	ShouldBroadcast bool            `json:"shouldBroadcast,omitempty"`
	Broadcast       bool            `json:"broadcast,omitempty"`
	DraftID         string          `json:"draftId,omitempty"`
	ViewContext     string          `json:"viewContext,omitempty"`
	FileIDs         []string        `json:"fileIds,omitempty"`
	// SlashCommandAppID picks the app whose command a plugin turned the
	// message into (NativeAtChannel: at-channel's /channel).
	SlashCommandAppID string `json:"slashCommandAppId,omitempty"`
	// IncludeBroadcastKeywordWarning asks for the "Notify N people?"
	// dialog first (MessagePaneInput passes it; InputContainer, the
	// thread composer, doesn't).
	IncludeBroadcastKeywordWarning bool `json:"includeBroadcastKeywordWarning,omitempty"`
	// EnableSlashCommands is what /msg passes (false); this build's
	// prepareAndSendMessage reads no such option (handleSlashCommand runs
	// unless the send is scheduled), so it changes nothing here either.
	EnableSlashCommands *bool `json:"enableSlashCommands,omitempty"`
}

// sendMessageArgs is the chat.postMessage-shaped sendMessage thunk.
type sendMessageArgs struct {
	Channel        string          `json:"channel"`
	Blocks         json.RawMessage `json:"blocks,omitempty"`
	Text           string          `json:"text,omitempty"`
	ThreadTs       string          `json:"thread_ts,omitempty"`
	ReplyBroadcast bool            `json:"reply_broadcast,omitempty"`
	Attachments    json.RawMessage `json:"attachments,omitempty"` // the draft's GIFs (EwsX)
}

// draftSyncArgs is syncDraftCreate / syncDraftUpdates: the composer's
// draftId (Slack's "C…" or "C…-<threadTs>", which OwlMode parses) plus the
// draft. ID is the server draft id (Dr…), empty on create.
type draftSyncArgs struct {
	DraftID   string          `json:"draftId"`
	ID        string          `json:"id,omitempty"`
	ChannelID string          `json:"channelId"`
	ThreadTs  string          `json:"threadTs,omitempty"`
	Broadcast bool            `json:"broadcast,omitempty"`
	Ops       []any           `json:"ops,omitempty"`
	Blocks    json.RawMessage `json:"blocks,omitempty"`
	Text      string          `json:"text,omitempty"`
	FileIDs   []string        `json:"file_ids,omitempty"`
	// Attachments are the draft's GIFs (EwsX, status draft)
	Attachments json.RawMessage `json:"attachments,omitempty"`
	// DateStashed (ms) saves a composer draft: "Save as draft"
	// (stashDraft's date_stashed, is_from_composer)
	DateStashed int64 `json:"dateStashed,omitempty"`
}

// draftResult is what the draft natives return (the saved draft's id).
type draftResult struct {
	ID string `json:"id"`
}

type draftRef struct {
	ID            string `json:"id"`
	ClientDraftID string `json:"client_draft_id,omitempty"`
}

// deleteDraftArgs is deleteDraftApi's {draft: {id, …}, reason?}.
type deleteDraftArgs struct {
	Draft  draftRef `json:"draft"`
	Reason string   `json:"reason,omitempty"`
}

// pendingFileArgs is addAndUploadPendingFile's {file}.
type pendingFileArgs struct {
	File taut.File `json:"file"`
}

// pendingFileResult is addAndUploadPendingFile's answer: Slack's fileIds,
// plus what the composer needs to share the file later.
type pendingFileResult struct {
	FileIDs []string `json:"fileIds"`
	Name    string   `json:"name,omitempty"`
	Title   string   `json:"title,omitempty"`
	Size    int64    `json:"size,omitempty"`
}

// uploadFilesArgs is uploadFiles' {files, channelId, …}: upload and share
// in one go (the composer's fallback for files not uploaded at attach).
type uploadFilesArgs struct {
	Files          []taut.File `json:"files"`
	ChannelID      string      `json:"channelId"`
	ThreadTs       string      `json:"threadTs,omitempty"`
	InitialComment string      `json:"initialComment,omitempty"`
	FileIDs        []string    `json:"fileIds,omitempty"` // already uploaded (shared with these)
}

// ---- typing ----

// sendTyping reports typing (currentUserStartedTyping; SilentTyping and
// OwlMode swallow it) and waits for it. Call off the UI goroutine. It is
// the user's keystroke's (taut.UserAction): the send after it can't
// overtake it, or the typing would go out after the message ("is
// typing…" under a sent message for 6 s), as Slack's InputContainer
// dispatches it from the change handler, before any send.
func sendTyping(api coreAPI, ch, ts string) {
	if t := currentTaut(); t.ThunkPatched(thTyping) {
		_, _ = taut.Dispatch(taut.UserAction(context.Background()), t, thTyping, typingArgs{ChannelID: ch, ThreadTs: ts}, typingThunkNative(api))
		return
	}
	_ = typingNative(api, ch, ts)
}

// startTyping is sendTyping for the composer's keystroke, on the UI
// goroutine, without the wait: a plugin's patch has its JS call queued
// before startTyping returns (taut.DispatchThen), so Enter right after the
// keystroke comes after it; it went through a goroutine of its own first,
// and the message could go ahead. Unpatched, the native runs on a
// goroutine.
func startTyping(api coreAPI, ch, ts string) {
	if t := currentTaut(); t.ThunkPatched(thTyping) {
		taut.DispatchThen(taut.UserAction(context.Background()), t, thTyping, typingArgs{ChannelID: ch, ThreadTs: ts}, typingThunkNative(api), nil)
		return
	}
	go func() { _ = typingNative(api, ch, ts) }()
}

// typingThunkNative is currentUserStartedTyping's native core.
func typingThunkNative(api coreAPI) func(context.Context, typingArgs) (any, error) {
	return func(_ context.Context, a typingArgs) (any, error) {
		return nil, typingNative(api, a.ChannelID, a.ThreadTs)
	}
}

// typingNative is currentUserStartedTyping's native (core.Typing over the
// realtime socket). A var so tests can observe it without a socket.
var typingNative = func(api coreAPI, ch, ts string) error { return api.typingErr(ch, ts) }

// ---- send ----

// transformBlocks applies onMessageSendBlocks to a send, edit or schedule
// and returns the mrkdwn fallback rebuilt from the new blocks when a plugin
// changed them (ClearURLs, InvisibleForward…).
func transformBlocks(ctx context.Context, text string, blocks json.RawMessage) (string, json.RawMessage) {
	t := currentTaut()
	if t == nil || !t.HasSendTransforms() || len(blocks) == 0 {
		return text, blocks
	}
	out := t.TransformSendBlocks(ctx, blocks)
	if string(out) == string(blocks) {
		return text, blocks
	}
	if d, err := DocFromBlocksJSON(out, nil); err == nil && d != nil {
		if m := d.Mrkdwn(); m != "" {
			text = m
		}
	}
	return text, out
}

// postMessage is the send itself (Slack's sendMessage thunk, inside
// prepareAndSendMessage). It applies the send transforms first.
//
// sent (nil for none) is the thunk's jumpToTimestamp: sendMessage (n6uE,
// build 2c0d02ca130f) makes the message's client_msg_id
// (`client_msg_id || uuid()`), puts the pending copy at the end of the
// history (addMsgToEnd) and, for a top-level message (no thread_ts),
// dispatches jumpToTimestamp({ts}) to it in the sending view. The native
// calls sent with that client_msg_id before core.Send puts the pending
// copy in, so the list finds the message whichever arrives first.
func postMessage(ctx context.Context, api coreAPI, ch, ts, text string, blocks json.RawMessage, broadcast bool, sent func(cid string, files bool), attachments ...json.RawMessage) error {
	// the send's last trip into JS holds nothing after it: the network
	// follows (taut.LastHop)
	thunk := currentTaut().ThunkPatched(thSendMessage)
	tctx := ctx
	if !thunk {
		tctx = taut.LastHop(ctx)
	}
	text, blocks = transformBlocks(tctx, text, blocks)
	var atts json.RawMessage
	if len(attachments) > 0 {
		atts = attachments[0]
	}
	send := func(ctx context.Context, ch, ts, text string, blocks json.RawMessage, broadcast bool, atts json.RawMessage) error {
		cid := uuidv4() // c5Jz, as sendMessage's own
		if sent != nil {
			sent(cid, false)
		}
		_, err := api.send(ctx, ch, ts, text, blocks, broadcast, cid, atts)
		return err
	}
	if t := currentTaut(); thunk && t.ThunkPatched(thSendMessage) {
		_, err := taut.Dispatch(taut.LastHop(ctx), t, thSendMessage, sendMessageArgs{Channel: ch, Blocks: blocks, Text: text, ThreadTs: ts, ReplyBroadcast: broadcast, Attachments: atts},
			func(ctx context.Context, a sendMessageArgs) (any, error) {
				return nil, send(ctx, a.Channel, a.ThreadTs, a.Text, a.Blocks, a.ReplyBroadcast, a.Attachments)
			})
		return err
	}
	return send(ctx, ch, ts, text, blocks, broadcast, atts)
}

// sendFiles shares files with the message the way Slack's composer does
// (files.share with the message's blocks, reason send_composer_message):
// prepared ones (uploaded at attach) by id, raw ones through uploadFiles.
// An empty message (comment "") shares the files alone.
func sendFiles(ctx context.Context, api coreAPI, ch, ts, comment string, blocks json.RawMessage, broadcast bool, prepared []core.PreparedUpload, pending []*core.PendingFile, raw []core.UploadFile, attachments ...json.RawMessage) error {
	var atts json.RawMessage
	if len(attachments) > 0 {
		atts = attachments[0]
	}
	if comment != "" {
		comment, blocks = transformBlocks(ctx, comment, blocks)
	} else {
		blocks = nil // convertDeltaToBlocks: an empty delta has no blocks, so files.share gets none
	}
	if len(raw) > 0 {
		if t := currentTaut(); t.ThunkPatched(thUploadFiles) {
			// a plugin's uploadFiles sees uploaded files by id: wait for
			// the eager uploads still running
			for _, pf := range pending {
				p, err := pf.Wait(ctx)
				if err != nil {
					return err
				}
				prepared = append(prepared, p)
			}
			files := make([]taut.File, len(raw))
			for i, f := range raw {
				files[i] = taut.File{Name: f.Name, Type: f.FileType(), Data: f.Data}
			}
			ids := make([]string, len(prepared))
			for i, p := range prepared {
				ids[i] = p.ID
			}
			byID := map[string]core.PreparedUpload{}
			for _, p := range prepared {
				byID[p.ID] = p
			}
			_, err := taut.Dispatch(ctx, t, thUploadFiles, uploadFilesArgs{Files: files, ChannelID: ch, ThreadTs: ts, InitialComment: comment, FileIDs: ids},
				func(ctx context.Context, a uploadFilesArgs) (any, error) {
					o := core.UploadOpts{Channel: a.ChannelID, ThreadTS: a.ThreadTs, Comment: a.InitialComment, Broadcast: broadcast, Attachments: atts}
					if a.InitialComment == comment {
						o.Blocks = blocks // a plugin that rewrites the comment sends it as text
					}
					for _, f := range a.Files {
						o.Files = append(o.Files, core.UploadFile{Name: f.Name, Title: f.Name, Data: f.Data, Type: f.UploadType()})
					}
					for _, id := range a.FileIDs {
						if p, ok := byID[id]; ok {
							o.Prepared = append(o.Prepared, p)
						}
					}
					_, err := api.upload(ctx, o)
					return nil, err
				})
			return err
		}
	}
	_, err := api.upload(ctx, core.UploadOpts{Channel: ch, ThreadTS: ts, Comment: comment, Blocks: blocks, Attachments: atts, Broadcast: broadcast,
		Files: raw, Prepared: prepared, Pending: pending})
	return err
}

// ---- uploads at attach ----

// prepareFile uploads one attached file's bytes (addAndUploadPendingFile;
// AnonymizeFilenames renames it). It returns the prepared upload to share
// on send. Call off the UI goroutine.
func prepareFile(ctx context.Context, api coreAPI, f core.UploadFile, progress func(sent, total int64)) (core.PreparedUpload, error) {
	name, data := f.Name, f.Data
	if t := currentTaut(); t.ThunkPatched(thPendingFile) {
		var up core.PreparedUpload
		ft := f.FileType() // the File's type as Chromium gives it (a clip's the recorder's)
		r, err := taut.Dispatch(ctx, t, thPendingFile, pendingFileArgs{File: taut.File{Name: name, Type: ft, Data: data}},
			func(ctx context.Context, a pendingFileArgs) (pendingFileResult, error) {
				// the plugin's File goes up with its own type; handing
				// nothing back keeps the original File
				n, d, typ := a.File.Name, a.File.Data, a.File.UploadType()
				if n == "" && len(d) == 0 {
					typ = ft
				}
				if n == "" {
					n = name
				}
				if len(d) == 0 {
					d = data
				}
				p, err := api.prepareUpload(ctx, core.UploadFile{Name: n, Title: n, Data: d, Subtype: f.Subtype, Type: typ}, progress)
				if err != nil {
					return pendingFileResult{}, err
				}
				up = p
				return pendingFileResult{FileIDs: []string{p.ID}, Name: p.Name, Title: p.Title, Size: p.Size}, nil
			})
		if err != nil {
			return core.PreparedUpload{}, err
		}
		if up.ID == "" && len(r.FileIDs) > 0 {
			// A plugin answered without calling the original.
			up = core.PreparedUpload{ID: r.FileIDs[0], Name: r.Name, Title: r.Title, Size: r.Size}
		}
		return up, nil
	}
	return api.prepareUpload(ctx, core.UploadFile{Name: name, Title: name, Data: data, Subtype: f.Subtype, Type: f.Type}, progress)
}

// ---- hooks (composer.addSendCheck / addLinkTransform / patchInlineMarkup) ----

// syncHooks points the composer's plugin hooks at taut while plugins
// register them, and back to nil (the zero-cost native path) when none do.
// It runs on the UI goroutine at the start of every composer Layout (three
// atomic loads), the only goroutine that reads the hook vars. Hooks set by
// someone else (tests, another package) are left alone: syncHooks only
// clears what it installed.
func syncHooks() {
	t := currentTaut()
	on := t != nil && t.HasSendChecks()
	switch {
	case on && SendChecks == nil:
		SendChecks, installed.send = tautSendCheck, true
	case !on && installed.send:
		SendChecks, installed.send = nil, false
	}
	on = t != nil && t.HasLinkTransforms()
	switch {
	case on && LinkTransforms == nil:
		LinkTransforms, installed.link = tautLinkTransform, true
	case !on && installed.link:
		LinkTransforms, installed.link = nil, false
	}
	on = t != nil && t.HasInlineMarkup()
	switch {
	case on && InlineMarkup == nil:
		InlineMarkup, installed.markup = tautInlineMarkup, true
	case !on && installed.markup:
		InlineMarkup, installed.markup = nil, false
	}
	on = t != nil && t.HasPasteClipboard()
	switch {
	case on && PreparePaste == nil:
		PreparePaste, installed.paste = tautPreparePaste, true
	case !on && installed.paste:
		PreparePaste, installed.paste = nil, false
	}
	// the focus goes to the stand-in Quill whenever Taut runs: a plugin
	// patches Slack's clipboard when it sees a composer take the focus
	on = t != nil
	switch {
	case on && ComposerFocus == nil:
		ComposerFocus, installed.focus = tautComposerFocus, true
	case !on && installed.focus:
		ComposerFocus, installed.focus = nil, false
	}
}

// installed records which hook vars syncHooks set (UI goroutine only).
var installed struct{ send, link, markup, paste, focus bool }

// linkSource is Taut's addLinkTransform context source for the current
// LinkTransforms call: "paste", or "link-dialog" while the dialog saves.
var linkSource = "paste"

// tautSendCheck runs every composer.addSendCheck off the UI goroutine.
func tautSendCheck(m SendCheck, done func(ok bool)) {
	t := currentTaut()
	if t == nil {
		done(true)
		return
	}
	// the user's: ahead of the JS work queued before it (taut.UserAction),
	// queued now, before this frame's layout queues the composer's
	// re-render (SendCheckAsync); done hears the answer on another
	// goroutine
	t.SendCheckAsync(taut.UserAction(context.Background()), checkContext(m), done)
}

// checkContext is the send checks' {kind, channelId, threadTs} and the
// message.
func checkContext(m SendCheck) taut.ComposerContext {
	kind := "channel"
	if m.ThreadTS != "" {
		kind = "thread"
	}
	return taut.ComposerContext{Kind: kind, ChannelID: m.ChannelID, ThreadTs: m.ThreadTS, Blocks: m.Blocks, Text: m.Text}
}

// checkThenSendInJS reports whether a message without files goes through
// the plugins' send checks and prepareAndSendMessage (patched or not) in
// one JS call (sendJob.checkThenRun): Taut's checks are the hook (UI
// goroutine).
func checkThenSendInJS() bool { return installed.send }

// tautLinkTransform runs composer.addLinkTransform (ClearURLs) on one URL.
func tautLinkTransform(u string) string {
	t := currentTaut()
	if t == nil || !tautSyncAllowed() {
		return u
	}
	// the UI goroutine waits for it: the user's lane, ahead of the queued
	// renders (and never held back by a send's chain: jsrt.UserChain)
	ctx, cancel := context.WithTimeout(taut.UserAction(context.Background()), tautSyncTimeout)
	defer cancel()
	out := t.TransformLink(ctx, u, linkSource)
	tautSyncDone(ctx, "link transform")
	return out
}

// tautPreparePaste runs a paste through the stand-in Quill clipboard's
// preparePastedDelta, which a plugin patched (ClearURLs).
func tautPreparePaste(kind string, src *Doc, formats map[string]any) *Doc {
	t := currentTaut()
	if t == nil || !tautSyncAllowed() {
		return nil
	}
	ctx, cancel := context.WithTimeout(taut.UserAction(context.Background()), tautSyncTimeout) // as tautLinkTransform
	defer cancel()
	d := pasteThroughDelta(src, func(ops json.RawMessage) (json.RawMessage, bool) {
		return t.PreparePastedDelta(ctx, kind, ops, formats)
	})
	tautSyncDone(ctx, "paste")
	return d
}

// pasteThroughDelta hands src to prepare as its Quill delta's ops (what
// Slack's clipboard module is given) and reads the ops it returns back
// into a Doc; nil when prepare leaves them as they were (src goes in as
// it is) or returns ones that aren't a delta.
//
// The ops are compared as JSON values, not bytes: Go escapes & < > and
// U+2028/U+2029 where QuickJS writes them as they are, so an untouched
// paste with those in it must still be untouched. Only the ops a plugin
// changed are rebuilt (changedOps): every other op's runes come from src
// as they were, with what a delta can't carry (a custom emoji's image, the
// paste's quoteTail). A plugin that changes the delta's shape (adds or
// drops ops, rewrites a line, a mention or an embed) gets the whole delta
// read back, in linear time, with src's emoji and quoteTail.
func pasteThroughDelta(src *Doc, prepare func(ops json.RawMessage) (json.RawMessage, bool)) *Doc {
	inOps, spans := src.deltaOps(true)
	ops, err := json.Marshal(inOps)
	if err != nil {
		return nil
	}
	out, changed := prepare(ops)
	if !changed {
		return nil
	}
	var back []any
	if err := json.Unmarshal(out, &back); err != nil || len(back) == 0 {
		return nil
	}
	var in []any // the ops as JSON reads them (numbers float64), as back's are
	if err := json.Unmarshal(ops, &in); err != nil {
		return nil
	}
	if d, same, ok := changedOps(src, in, spans, back); ok {
		if same {
			return nil
		}
		return d
	}
	d, _ := qToDoc(qFromSlackDelta(map[string]any{"ops": back}))
	keepEmoji(d, src)
	d.quoteTail = src.quoteTail
	return d
}

// keepEmoji gives d's emoji src's atoms of the same name: a delta's
// slackemoji carries a name and its unicode, not a custom emoji's image.
func keepEmoji(d, src *Doc) {
	var byName map[string]*Atom
	for _, a := range src.Attrs {
		if a.Atom != nil && a.Atom.Kind == AtomEmoji {
			if byName == nil {
				byName = map[string]*Atom{}
			}
			byName[a.Atom.ID] = a.Atom
		}
	}
	for i, a := range d.Attrs {
		if a.Atom != nil && a.Atom.Kind == AtomEmoji && byName[a.Atom.ID] != nil {
			d.Attrs[i].Atom = byName[a.Atom.ID]
		}
	}
}

// changedOps rebuilds src with out's ops where they differ from in's
// (src's, each spans' runes of it): an unchanged op's runes, attrs and
// line copied from src, a changed text run (no newline, mention, slug or
// embed) read with its inline formats. same: no op changed. ok is false
// when out isn't src's delta with some text changed (another count of
// ops, a changed line, embed, mention or slug): read it whole then.
func changedOps(src *Doc, in []any, spans [][2]int, out []any) (d *Doc, same, ok bool) {
	if len(in) != len(out) || len(in) != len(spans) || len(src.Lines) == 0 {
		return nil, false, false
	}
	d = &Doc{Runes: make([]rune, 0, len(src.Runes)), Attrs: make([]Attr, 0, len(src.Attrs)), Lines: make([]Line, 0, len(src.Lines)), quoteTail: src.quoteTail}
	same = true
	line := 0 // the src line the next newline ends: every one is in an unchanged op
	last := len(out) - 1
	for k := range out {
		sp := spans[k]
		if reflect.DeepEqual(in[k], out[k]) {
			for i := sp[0]; i < sp[1]; i++ {
				d.Runes = append(d.Runes, src.Runes[i])
				d.Attrs = append(d.Attrs, src.Attrs[i])
				if src.Runes[i] == '\n' && line < len(src.Lines) {
					d.Lines = append(d.Lines, src.Lines[line])
					line++
				}
			}
			if k == last && sp[0] == sp[1] { // the closing "\n": the last line, no rune
				d.Lines = append(d.Lines, src.Lines[len(src.Lines)-1])
			}
			continue
		}
		same = false
		op, _ := out[k].(map[string]any)
		ins, isText := op["insert"].(string)
		if !isText || ins == "" || k == last || strings.ContainsAny(ins, "\n\r") {
			return nil, false, false
		}
		raw, _ := op["attributes"].(map[string]any)
		if raw["slackmention"] != nil || raw["slackslug"] != nil {
			return nil, false, false
		}
		if was, _ := in[k].(map[string]any); was != nil {
			if _, wasText := was["insert"].(string); !wasText || sp[1]-sp[0] == 0 || (sp[1]-sp[0] == 1 && src.Attrs[sp[0]].Atom != nil) {
				return nil, false, false // an embed or atom became text: read it whole
			}
		}
		a := qAttr(qAttrsFromJSON(raw))
		for _, r := range ins {
			if r == ObjRune {
				r = ' '
			}
			d.Runes = append(d.Runes, r)
			d.Attrs = append(d.Attrs, a)
		}
	}
	if same {
		return nil, true, true
	}
	if len(d.Lines) != len(src.Lines) {
		return nil, false, false
	}
	return d, false, true
}

// tautComposerFocus tells Taut the composer of kind took or lost the
// keyboard focus.
func tautComposerFocus(kind string, on bool) {
	if t := currentTaut(); t != nil {
		t.ComposerFocus(kind, on)
	}
}

// tautInlineMarkup runs composer.patchInlineMarkup's parse (RealMarkdown).
func tautInlineMarkup(line string) []MarkupSpan {
	t := currentTaut()
	if t == nil || !tautSyncAllowed() {
		return nil
	}
	ctx, cancel := context.WithTimeout(taut.UserAction(context.Background()), tautSyncTimeout) // as tautLinkTransform
	defer cancel()
	spans := t.ParseInlineMarkup(ctx, line)
	tautSyncDone(ctx, "inline markup")
	return fromTautSpans(spans)
}

// fromTautSpans converts taut's spans (rune offsets, JSON format) to the
// composer's.
func fromTautSpans(in []taut.MarkupSpan) []MarkupSpan {
	if len(in) == 0 {
		return nil
	}
	out := make([]MarkupSpan, 0, len(in))
	for _, s := range in {
		sp := MarkupSpan{Start: s.Start, End: s.End, ContentStart: s.ContentStart, ContentEnd: s.ContentEnd}
		var f any
		_ = json.Unmarshal(s.Format, &f)
		switch v := f.(type) {
		case string:
			sp.Format = v
		case map[string]any:
			if l, ok := v["link"].(string); ok {
				sp.Format, sp.Link = "link", l
			}
		case nil:
		default:
			continue
		}
		out = append(out, sp)
	}
	return out
}
