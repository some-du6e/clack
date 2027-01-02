package composer

import (
	"context"
	"sync"
	"time"
	"weak"

	"github.com/some-du6e/clack/internal/core"
)

// Files in drafts, like Slack's composer: a draft keeps its attached files.
//
//   - Attaching uploads the bytes at once (attachments.prepare, Slack's
//     eager upload: files.getUploadURL, the multipart POST,
//     files.completeUpload; no share), which gives the
//     file its id. The server draft then carries it: drafts.create /
//     drafts.update file_ids=["F…"] (createDraftApi sends
//     file_ids: JSON.stringify(fileIds)), next to the blocks; a draft with
//     files and no text sends blocks=[]. drafts.list answers file_ids and
//     the file objects (files), so Drafts & sent and other devices see them.
//   - Locally the chips (with their bytes, memory only) belong to the
//     channel or thread, not to one composer: switching conversations and
//     back finds them again (attStore).
//   - A composer that opens empty and untouched restores the server draft
//     for its conversation (core.DraftFor): the text, and the files as
//     chips that are already uploaded (no bytes; Slack's thumb_360 for the
//     thumbnail). That covers a restart, another device and Drafts & sent.
//   - Sending shares the files (files.share with the blocks) and deletes
//     the draft; removing the last file from an empty composer deletes it
//     too. drafts.delete keeps the files (skip_file_deletion=true), as
//     Slack's clearDrafts does on send and on an emptied composer.

// attStore keeps each conversation's attachments across composer
// instances. Memory only.
var attStore struct {
	sync.Mutex
	m map[string]*attachments // draftKey
}

// attachmentsFor is the attachments of key's conversation, created on
// first use. A different session (core) starts afresh.
func attachmentsFor(key string, h Host) *attachments {
	attStore.Lock()
	defer attStore.Unlock()
	if a := attStore.m[key]; a != nil && a.core == h.Core() {
		return a
	}
	a := newAttachments(h)
	if attStore.m == nil {
		attStore.m = map[string]*attachments{}
	}
	attStore.m[key] = a
	return a
}

// ForgetCore drops what the package keeps of a finished session: its
// conversations' attachments (attStore: each holds its Host and core, and
// a later session starts afresh anyway). Each kept the session reachable
// after a sign-out or a switch; in internal/ui's tests, most finished
// tests' Apps (ci-speed-3, a heap dump's commonest root).
func ForgetCore(c *core.App) {
	attStore.Lock()
	for k, a := range attStore.m {
		if a.core == c {
			delete(attStore.m, k)
		}
	}
	attStore.Unlock()
	forgetLive(c)  // its open composers (liveComposers)
	forgetLater(c) // what it queued for the UI (restoreQ)
	drafts.Lock()
	clear(drafts.m)
	drafts.Unlock()
	serverDraftIDs.Range(func(k, _ any) bool {
		serverDraftIDs.Delete(k)
		return true
	})
}

// storedFiles reports whether key's conversation has files attached
// (HasDraft).
func storedFiles(key string) bool {
	attStore.Lock()
	a := attStore.m[key]
	attStore.Unlock()
	return a != nil && a.Len() > 0
}

// setOnChange makes f run (on any goroutine) after the file list or a
// file's id changes; the composer showing the attachments owns it.
func (a *attachments) setOnChange(f func()) {
	a.mu.Lock()
	a.onChange = f
	a.mu.Unlock()
}

// own makes c the composer showing the attachments (UI goroutine).
func (a *attachments) own(c *Composer) {
	a.owner = weak.Make(c)
	a.setOnChange(c.attChanged)
	// the + menu's Workflow row (Slack has none when editing)
	a.insertLink = func(text, url string) { c.ed.SetLink(text, url); c.Focus() }
}

// disown is c's Close. attStore keeps the attachments for good, and through
// them kept c, its conversation's list and every row in it: with no file in
// them they let c go. With files c stays: one still uploading goes into the
// draft through it. A send of c's that fails later holds c itself, and its
// files coming back reach c as before.
func (a *attachments) disown(c *Composer) {
	w := weak.Make(c)
	if a.owner != w {
		return // another composer shows them by now
	}
	a.owner = weak.Pointer[Composer]{} // one still open for the conversation takes them (Layout)
	a.mu.Lock()
	idle := len(a.chips) == 0 && len(a.gifs) == 0 && !a.picking.Load() && !a.pasting.Load()
	if idle {
		a.onChange = func() {
			if c := w.Value(); c != nil {
				c.attChanged()
			}
		}
	}
	a.mu.Unlock()
	if !idle {
		return
	}
	a.insertLink = nil
	if a.plus != nil && a.plus.Dismissed() {
		a.plus = nil
	}
}

// notify runs onChange. Call without a.mu held.
func (a *attachments) notify() {
	a.mu.Lock()
	f := a.onChange
	a.mu.Unlock()
	if f != nil {
		f()
	}
}

// draftFileIDs are the ids of the files a draft carries now: uploaded
// (prepared) and not being sent. Files still uploading join when their id
// arrives.
func (a *attachments) draftFileIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for _, c := range a.chips {
		if c.prepared != nil {
			ids = append(ids, c.prepared.ID)
		}
	}
	return ids
}

// restoreFiles adds a server draft's files as chips that are already
// uploaded. Files already attached are skipped. It doesn't notify: the
// draft it came from already has them.
func (a *attachments) restoreFiles(fs []core.DraftFile) {
	// each named file's type before the lock: the server's mimetype, else
	// the type Chromium gives its name (an id-only file's comes with
	// files.info, metaDone)
	types := make([]string, len(fs))
	for i, f := range fs {
		if f.Name != "" || f.Title != "" {
			types[i] = firstNonEmpty(f.Mimetype, attFileType(attCleanName(firstNonEmpty(f.Name, f.Title, f.ID)), ""))
		}
	}
	a.mu.Lock()
	have := map[string]bool{}
	for _, c := range a.chips {
		if c.prepared != nil {
			have[c.prepared.ID] = true
		}
	}
	added := false
	var load []*attChip
	for i, f := range fs {
		if f.ID == "" || have[f.ID] || len(a.chips) >= attMaxFiles {
			continue
		}
		name := attCleanName(firstNonEmpty(f.Name, f.Title, f.ID))
		title := firstNonEmpty(f.Title, name)
		c := &attChip{id: int(attNextID.Add(1)), name: name, title: title, kind: attKindOf(name, nil), thumbURL: f.Thumb,
			prepared: &core.PreparedUpload{ID: f.ID, Name: name, Title: title, Size: f.Size}, ftype: types[i]}
		if f.PrettyType != "" {
			c.kind.Label = f.PrettyType // PendingFile's getFileTypeDescription
		}
		switch {
		case f.File != nil:
			// the store's file (draftComposerFiles): its icon goes by its
			// filetype; DraftImageFile for an image (fileIsImage), and
			// DraftVideoFile's poster for a playable video (attach_media.go).
			// The chip's own copy: the player may write to it.
			sf := *f.File
			c.server = &sf
			switch {
			case sf.IsImage:
				if c.thumbURL == "" && sf.Thumb != nil {
					c.thumbURL = sf.Thumb.URL
				}
				c.kind.Image = c.thumbURL != ""
			case sf.IsVideo:
				c.thumbURL = ""
				if sf.Thumb != nil {
					c.thumbURL = sf.Thumb.URL
				}
			}
		case f.Thumb != "":
			c.kind.Image = true // Slack made a thumbnail: draw it like the image it is
		}
		if f.Name == "" && f.Title == "" {
			// the draft named the file by id alone: the store has no
			// file to show yet (draft_meta.go)
			c.loading = true
			load = append(load, c)
		}
		a.chips = append(a.chips, c)
		have[f.ID] = true
		added = true
	}
	a.mu.Unlock()
	for _, c := range load {
		go a.loadMeta(c)
	}
	if added {
		a.h.Invalidate()
		pendingChanged()
	}
}

// size is the file's size: its bytes, or what Slack said for a file
// restored from a draft.
func (c *attChip) size() int64 {
	if c.data == nil && c.prepared != nil {
		return c.prepared.Size
	}
	return int64(len(c.data))
}

// thumbBytes is what a thumbnail is decoded from: the file, or Slack's
// thumbnail of a restored file (core.Fetch: memory only).
func (a *attachments) thumbBytes(c *attChip) []byte {
	if len(c.data) > 0 || c.thumbURL == "" || a.core == nil {
		return c.data
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, _, err := a.core.Fetch(ctx, c.thumbURL)
	if err != nil {
		return nil
	}
	return b
}

// ---- composer side ----

// attChanged runs when the composer's files change: save the draft
// (locally and to Slack).
func (c *Composer) attChanged() {
	c.later(func() {
		c.attVer++
		c.touched = true
		c.syncDraftSoon()
		c.h.Invalidate()
	})
}

// maybeRestoreServerDraft fills an empty, untouched composer from the
// server draft for its conversation once drafts are known (UI goroutine,
// every frame; a counter compare when nothing changed).
func (c *Composer) maybeRestoreServerDraft() {
	if c.noDraft() || c.touched || c.api.a == nil {
		return
	}
	g := c.api.a.DraftsGen()
	if g == c.srvGen {
		return
	}
	c.srvGen = g
	if !c.ed.Empty() || c.att.Len() > 0 {
		c.touched = true // local content wins
		return
	}
	d, ok := c.api.a.DraftFor(c.ch, c.ts)
	if !ok {
		return
	}
	c.applyServerDraft(d)
}

// applyServerDraft puts a server draft's text and files in the composer.
func (c *Composer) applyServerDraft(d core.Draft) {
	doc := DocFromRichtext(d.Doc.Blocks)
	if (doc == nil || doc.Len() == 0) && d.Text != "" {
		doc = NewDoc()
		doc.Insert(0, d.Text, Attr{})
	}
	if doc != nil && doc.Len() > 0 {
		c.ed.SetDoc(doc)
	}
	c.lastVer = c.ed.Version()
	c.dsync.synced = c.lastVer
	if c.ts != "" {
		c.broadcast = d.Broadcast
	}
	if c.serverDraftID() == "" {
		c.setServerDraftID(d.ID)
	}
	c.att.restoreFiles(d.FileInfo)
	if gs := gifsFromDraft(d.Attachments); len(gs) > 0 {
		c.att.mu.Lock()
		c.att.gifs = gs
		c.att.mu.Unlock()
	}
	c.dsync.syncedAtt = c.attVer
	c.touched = true
	c.saveDraft()
	c.h.Invalidate()
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
