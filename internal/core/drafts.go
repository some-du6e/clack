package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

// Drafts and scheduled messages.
//
// Slack keeps both as server-side drafts that sync across the user's
// clients (verified against the web client, 2026-11): drafts.create /
// drafts.update / drafts.delete, and a scheduled message is a draft with
// date_scheduled > 0. chat.scheduleMessage and chat.scheduledMessages.list
// answer not_allowed_token_type for session tokens.

type draftRaw struct {
	ID            string          `json:"id"`
	ClientMsgID   string          `json:"client_msg_id"`
	Blocks        json.RawMessage `json:"blocks"`
	Destinations  []draftDest     `json:"destinations"`
	DateCreated   int64           `json:"date_created"`
	DateScheduled int64           `json:"date_scheduled"`
	LastUpdatedTS string          `json:"last_updated_ts"`
	IsSent        bool            `json:"is_sent"`
	IsDeleted     bool            `json:"is_deleted"`
	FromComposer  bool            `json:"is_from_composer"`
	DateStashed   int64           `json:"date_stashed"` // ms; set on a draft saved from the composer ("Save as draft")
	FileIDs       []string        `json:"file_ids"`
	Files         []slack.File    `json:"files"`       // the file objects behind FileIDs
	Attachments   json.RawMessage `json:"attachments"` // the composer's GIFs, as saved
}

type draftDest struct {
	ChannelID string   `json:"channel_id,omitempty"`
	UserIDs   []string `json:"user_ids,omitempty"`
	ThreadTS  string   `json:"thread_ts,omitempty"`
	Broadcast bool     `json:"broadcast,omitempty"`
}

func (a *App) draftOf(d *draftRaw) Draft {
	v := Draft{ID: d.ID, ClientMsgID: d.ClientMsgID, Blocks: d.Blocks, DateCreated: d.DateCreated, DateScheduled: d.DateScheduled,
		LastUpdated: d.LastUpdatedTS, Files: len(d.FileIDs), FileIDs: d.FileIDs, FromComposer: d.FromComposer, DateStashed: d.DateStashed,
		Attachments: d.Attachments}
	v.Doc = richtext.FromMessage(a.S, &slack.Message{Blocks: d.Blocks})
	v.Text = richtext.PlainText(v.Doc)
	if len(d.Destinations) > 0 {
		dst := d.Destinations[0]
		v.Channel, v.Users, v.ThreadTS, v.Broadcast = dst.ChannelID, dst.UserIDs, dst.ThreadTS, dst.Broadcast
	}
	byID := make(map[string]slack.File, len(d.Files))
	for _, f := range d.Files {
		byID[f.ID] = f
	}
	ids := d.FileIDs
	if len(ids) == 0 {
		for _, f := range d.Files {
			ids = append(ids, f.ID)
		}
		v.FileIDs, v.Files = ids, len(ids)
	}
	for _, id := range ids {
		f, ok := byID[id]
		if !ok {
			f = slack.File{ID: id}
		}
		df := DraftFile{ID: id, Name: f.Name, Title: f.Title, Mimetype: f.Mimetype,
			PrettyType: f.PrettyType, Size: f.Size, Thumb: f.Thumb360}
		if ok {
			df.File = richtext.FileOf(&f)
		}
		v.FileInfo = append(v.FileInfo, df)
	}
	return v
}

// ---- the viewer's drafts, as last seen (memory only) ----

// draftCache mirrors the server drafts: filled by Drafts (drafts.list),
// kept current by SaveDraft/DeleteDraft and the draft_* realtime events
// (other devices). Composers restore from it (DraftFor), and the sidebar
// keeps the conversations with one (sidebarDrafts).
type draftCache struct {
	byID map[string]Draft
	gen  uint64
	// sidebar is sidebarDrafts' conversations when they last changed,
	// sorted and joined: the sections are rebuilt when they move
	sidebar string
}

// sidebarDrafts is Slack's drafts.channelIds (client-boot YFjR), which
// lJBI reads as hasDraftByChannelId, from the drafts DraftFor reads.
// Slack keys an attached draft (is_from_composer false) by its first
// destination (HOmS getDraftClientIdFromServerDraft: "channel" or
// "channel-thread_ts") and lists the channel for one that isn't a reply;
// a composer draft is keyed by its client_msg_id and one addressed to
// user ids alone has no key, so neither counts. A scheduled draft isn't
// skipped as DraftFor skips it: only a scheduled reply turns into a
// composer draft there (the scheduled messages Clack and Slack make are
// composer drafts anyway).
func (a *App) sidebarDrafts() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sidebarDraftsLocked()
}

func (a *App) sidebarDraftsLocked() map[string]bool {
	out := map[string]bool{}
	for _, d := range a.drafts.byID {
		if d.FromComposer || d.Channel == "" || d.ThreadTS != "" {
			continue
		}
		out[d.Channel] = true
	}
	return out
}

// sidebarDraftsMovedLocked records sidebarDrafts after a change to the
// cache (a.mu held) and reports whether the set changed: the caller emits
// "sidebar_changed" once it has let go of a.mu.
func (a *App) sidebarDraftsMovedLocked() bool {
	ids := make([]string, 0, len(a.drafts.byID))
	for id := range a.sidebarDraftsLocked() {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	k := strings.Join(ids, ",")
	if k == a.drafts.sidebar {
		return false
	}
	a.drafts.sidebar = k
	return true
}

// sidebarDraftsMoved emits "sidebar_changed" when moved: a closed DM with
// a draft is a candidate, and a draft keeps a row the filter would hide.
func (a *App) sidebarDraftsMoved(moved bool) {
	if moved {
		a.emit(Event{Type: "sidebar_changed"})
	}
}

func (a *App) putDraft(d Draft) {
	if d.ID == "" {
		return
	}
	a.mu.Lock()
	if a.drafts.byID == nil {
		a.drafts.byID = map[string]Draft{}
	}
	if old, ok := a.drafts.byID[d.ID]; ok {
		d.FileInfo = mergeFileInfo(d.FileInfo, old.FileInfo) // a reply may carry ids but not the file objects
	}
	a.drafts.byID[d.ID] = d
	a.drafts.gen++
	moved := a.sidebarDraftsMovedLocked()
	a.mu.Unlock()
	a.sidebarDraftsMoved(moved)
}

// mergeFileInfo fills files known only by id from what was seen before.
func mergeFileInfo(cur, old []DraftFile) []DraftFile {
	for i, f := range cur {
		if f.Name != "" {
			continue
		}
		for _, o := range old {
			if o.ID == f.ID && o.Name != "" {
				cur[i] = o
				break
			}
		}
	}
	return cur
}

func (a *App) dropDraft(id string) {
	a.mu.Lock()
	moved := false
	if _, ok := a.drafts.byID[id]; ok {
		delete(a.drafts.byID, id)
		a.drafts.gen++
		moved = a.sidebarDraftsMovedLocked()
	}
	a.mu.Unlock()
	a.sidebarDraftsMoved(moved)
}

// DraftsGen changes whenever the known drafts do (cheap; for the UI to
// notice drafts arriving after a composer opened).
func (a *App) DraftsGen() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drafts.gen
}

// DraftFor is the unsent, unscheduled draft for a conversation (threadTS
// "") or a thread, as last seen: what Slack's composer restores, text and
// attached files, when it opens there. A DM draft addressed by user ids
// only matches that DM. The newest wins. A composer draft (one saved with
// the composer's "Save as draft", is_from_composer) is no conversation's
// attached draft: Slack keys it by its client_msg_id, not its destination
// (HOmS getDraftClientIdFromServerDraft), so the composer never restores
// it; it's in DraftsFor's list.
func (a *App) DraftFor(ch, threadTS string) (Draft, bool) {
	dmUser := ""
	if c, ok := a.S.Conv(ch); ok && c.IsIM {
		dmUser = c.User
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var best Draft
	found := false
	for _, d := range a.drafts.byID {
		if d.DateScheduled != 0 || d.ThreadTS != threadTS || d.FromComposer {
			continue
		}
		if d.Channel != ch && !(d.Channel == "" && dmUser != "" && len(d.Users) == 1 && d.Users[0] == dmUser) {
			continue
		}
		if !found || draftNewer(d, best) {
			best, found = d, true
		}
	}
	return best, found
}

func draftNewer(a, b Draft) bool {
	if a.LastUpdated != b.LastUpdated {
		return a.LastUpdated > b.LastUpdated
	}
	return a.DateCreated > b.DateCreated
}

// DraftsFor is getDraftsByDestinationIdSortedByRecency (boot-shared 4gFp
// _): the drafts the composer's DraftManagementButton counts and lists for
// a conversation (threadTS "") or a thread, as last seen. They are the
// unscheduled drafts addressed there that have something in them (text
// past whitespace, or files: Kz4W draftHasContent), newest first
// (getDraftLastUpdatedTs). A conversation's list leaves out drafts with a
// thread among their destinations. A DM's takes in the drafts addressed
// to its person by user id, and so does a thread's in that DM, as
// Slack's member-addressed positions join every list of the DM. Attached
// and composer drafts both count.
func (a *App) DraftsFor(ch, threadTS string) []Draft {
	if ch == "" {
		return nil
	}
	dmUser := ""
	if c, ok := a.S.Conv(ch); ok && c.IsIM {
		dmUser = c.User
	}
	a.mu.Lock()
	var out []Draft
	for _, d := range a.drafts.byID {
		if d.DateScheduled != 0 || !draftHasContent(d) {
			continue
		}
		byUser := d.Channel == "" && dmUser != "" && len(d.Users) == 1 && d.Users[0] == dmUser
		switch {
		case threadTS == "" && d.ThreadTS != "":
			continue
		case byUser:
		case d.Channel != ch || d.ThreadTS != threadTS:
			continue
		}
		out = append(out, d)
	}
	a.mu.Unlock()
	for i := range out { // the names and emoji as they are now, not when drafts.list answered
		if d := &out[i]; len(d.Blocks) > 0 {
			d.Doc = richtext.FromMessage(a.S, &slack.Message{Blocks: d.Blocks})
			d.Text = richtext.PlainText(d.Doc)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastUpdated != out[j].LastUpdated || out[i].DateCreated != out[j].DateCreated {
			return draftNewer(out[i], out[j])
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// draftHasContent is Kz4W draftHasContent: text that isn't only
// whitespace, or a file.
func draftHasContent(d Draft) bool {
	return strings.TrimSpace(d.Text) != "" || d.Files > 0 || len(d.FileIDs) > 0
}

// Drafts lists unsent drafts, including scheduled ones (DateScheduled > 0).
func (a *App) Drafts(ctx context.Context) ([]Draft, error) {
	a.mu.Lock()
	startGen := a.drafts.gen
	a.mu.Unlock()
	var res struct {
		Drafts []draftRaw `json:"drafts"`
	}
	if err := a.C.Call(ctx, "drafts.list", url.Values{"is_active": {"true"}, "limit": {"100"}}, &res); err != nil {
		return nil, err
	}
	var out []Draft
	ids := []string{}
	byID := map[string]Draft{}
	for i := range res.Drafts {
		d := &res.Drafts[i]
		if d.IsSent || d.IsDeleted {
			continue
		}
		v := a.draftOf(d)
		ids = append(ids, v.Users...)
		out = append(out, v)
		byID[v.ID] = v
	}
	a.mu.Lock()
	if a.drafts.gen != startGen {
		// Preserve concurrent local SaveDraft mutations that landed while drafts.list was in flight.
		for id, local := range a.drafts.byID {
			if srv, ok := byID[id]; !ok || draftNewer(local, srv) {
				byID[id] = local
			}
		}
	}
	a.drafts.byID = byID
	a.drafts.gen++
	moved := a.sidebarDraftsMovedLocked()
	a.mu.Unlock()
	a.sidebarDraftsMoved(moved)
	a.EnsureUsers(ctx, ids)
	return out, nil
}

// textBlocks turns plain text into the rich_text block the composer sends.
func textBlocks(text string) json.RawMessage {
	b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{
		map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "text", "text": text}}},
	}}})
	return b
}

func msNow() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

// SaveDraft creates (ID == "") or updates a draft and returns it.
// Editing a scheduled draft requires its DateScheduled (Slack answers
// reattaching_not_allowed otherwise); the draft keeps its ID.
func (a *App) SaveDraft(ctx context.Context, o DraftOpts) (Draft, error) {
	return a.saveDraft(ctx, o, o.DateScheduled)
}

func (a *App) saveDraft(ctx context.Context, o DraftOpts, scheduleAt int64) (Draft, error) {
	if o.Channel == "" && len(o.Users) == 0 && !o.NoDestination {
		return Draft{}, errors.New("core: draft needs a channel or users")
	}
	blocks := o.Blocks
	switch {
	case len(blocks) > 0:
	case o.Text == "" && len(o.FileIDs) > 0:
		blocks = json.RawMessage(`[]`) // files only
	default:
		blocks = textBlocks(o.Text)
	}
	dests := []draftDest{{ChannelID: o.Channel, UserIDs: o.Users, ThreadTS: o.ThreadTS, Broadcast: o.Broadcast}}
	if o.NoDestination && o.Channel == "" && len(o.Users) == 0 {
		dests = []draftDest{}
	}
	dest, _ := json.Marshal(dests)
	files, _ := json.Marshal(append([]string{}, o.FileIDs...))
	atts := "[]"
	if len(o.Attachments) > 0 {
		atts = string(o.Attachments)
	}
	p := url.Values{"blocks": {string(blocks)}, "destinations": {string(dest)}, "file_ids": {string(files)},
		"attachments": {atts}, "is_from_composer": {"false"}}
	if o.DateStashed > 0 {
		// the composer's "Save as draft" (stashDraft): a composer draft,
		// stashed then (createDraftApi / updateDraftApi send both)
		p.Set("is_from_composer", "true")
		p.Set("date_stashed", strconv.FormatInt(o.DateStashed, 10))
	}
	var res struct {
		Draft draftRaw `json:"draft"`
	}
	id := o.ID
	if id == "" {
		p.Set("client_msg_id", clientMsgID())
		if err := a.C.Call(ctx, "drafts.create", p, &res); err != nil {
			return Draft{}, err
		}
		id = res.Draft.ID
		if scheduleAt == 0 {
			return a.savedDraft(&res.Draft, o), nil
		}
	}
	p.Del("client_msg_id")
	p.Set("draft_id", id)
	p.Set("client_last_updated_ts", msNow())
	if scheduleAt > 0 {
		p.Set("date_scheduled", strconv.FormatInt(scheduleAt, 10))
		p.Set("is_from_composer", "true")
	}
	if err := a.C.Call(ctx, "drafts.update", p, &res); err != nil {
		return Draft{}, err
	}
	if res.Draft.ID == "" {
		res.Draft.ID = id
	}
	return a.savedDraft(&res.Draft, o), nil
}

// savedDraft is the draft drafts.create/update answered, completed from
// what was sent when the reply leaves parts out, and remembered.
func (a *App) savedDraft(r *draftRaw, o DraftOpts) Draft {
	if len(r.Destinations) == 0 {
		r.Destinations = []draftDest{{ChannelID: o.Channel, UserIDs: o.Users, ThreadTS: o.ThreadTS, Broadcast: o.Broadcast}}
	}
	if r.FileIDs == nil && len(r.Files) == 0 {
		r.FileIDs = append([]string{}, o.FileIDs...)
	}
	if o.DateStashed > 0 && r.DateStashed == 0 {
		r.FromComposer, r.DateStashed = true, o.DateStashed
	}
	d := a.draftOf(r)
	a.putDraft(d)
	return d
}

// DeleteDraft deletes a draft (or cancels a scheduled message). The files
// stay (skip_file_deletion), as when Slack's composer is cleared or sends.
func (a *App) DeleteDraft(ctx context.Context, id string) error {
	err := a.C.Call(ctx, "drafts.delete", url.Values{"draft_id": {id}, "client_last_updated_ts": {msNow()}, "skip_file_deletion": {"true"}}, nil)
	if err == nil || isCode(err, "draft_not_found") {
		a.dropDraft(id)
	}
	return err
}

// SendDraft posts a draft now (optimistically, like Send) and deletes it.
func (a *App) SendDraft(ctx context.Context, id string) (Message, error) {
	ds, err := a.Drafts(ctx)
	if err != nil {
		return Message{}, err
	}
	for _, d := range ds {
		if d.ID != id {
			continue
		}
		ch := d.Channel
		if ch == "" && len(d.Users) > 0 {
			c, err := a.OpenDM(ctx, d.Users...)
			if err != nil {
				return Message{}, err
			}
			ch = c.ID
		}
		if len(d.FileIDs) > 0 {
			// the files were uploaded with the draft: share them with its
			// text as their comment, like the composer's send
			o := UploadOpts{Channel: ch, ThreadTS: d.ThreadTS, Comment: d.Text, Blocks: d.Blocks, Broadcast: d.Broadcast}
			for _, f := range d.FileInfo {
				// titled on Slack already: no files.edit
				o.Prepared = append(o.Prepared, PreparedUpload{ID: f.ID, Name: f.Name, Size: f.Size})
			}
			if _, err := a.Upload(ctx, o); err != nil {
				return Message{}, err
			}
			_ = a.DeleteDraft(ctx, id)
			return Message{Channel: ch, ThreadTS: d.ThreadTS, Text: d.Text}, nil
		}
		m, err := a.Send(ctx, SendOpts{Channel: ch, Text: d.Text, ThreadTS: d.ThreadTS, Broadcast: d.Broadcast, Blocks: d.Blocks})
		if err != nil {
			return Message{}, err
		}
		_ = a.DeleteDraft(ctx, id)
		return m, nil
	}
	return Message{}, errors.New("core: draft not found")
}

// ScheduleMessage schedules a message for postAt (unix seconds). Without
// Blocks the text is sent as one plain rich_text section.
func (a *App) ScheduleMessage(ctx context.Context, o SendOpts, postAt int64) (ScheduledMessage, error) {
	if postAt <= time.Now().Unix() {
		return ScheduledMessage{}, errors.New("core: postAt must be in the future")
	}
	d, err := a.saveDraft(ctx, DraftOpts{Channel: o.Channel, ThreadTS: o.ThreadTS, Broadcast: o.Broadcast, Text: o.Text, Blocks: o.Blocks}, postAt)
	if err != nil {
		return ScheduledMessage{}, err
	}
	return scheduledOf(d), nil
}

// RescheduleMessage moves a scheduled message to postAt.
func (a *App) RescheduleMessage(ctx context.Context, id string, postAt int64) (ScheduledMessage, error) {
	ds, err := a.Drafts(ctx)
	if err != nil {
		return ScheduledMessage{}, err
	}
	for _, d := range ds {
		if d.ID == id {
			nd, err := a.saveDraft(ctx, DraftOpts{ID: id, Channel: d.Channel, Users: d.Users, ThreadTS: d.ThreadTS, Broadcast: d.Broadcast, Blocks: d.Blocks, FileIDs: d.FileIDs}, postAt)
			return scheduledOf(nd), err
		}
	}
	return ScheduledMessage{}, errors.New("core: scheduled message not found")
}

// UnscheduleDraft turns a scheduled message back into a plain draft
// (Slack's "Cancel schedule and save to drafts" and the delete dialog's
// "Save as Draft": the draft is updated with dateScheduled 0).
func (a *App) UnscheduleDraft(ctx context.Context, id string) (Draft, error) {
	ds, err := a.Drafts(ctx)
	if err != nil {
		return Draft{}, err
	}
	for _, d := range ds {
		if d.ID != id {
			continue
		}
		blocks := d.Blocks
		if len(blocks) == 0 {
			blocks = textBlocks(d.Text)
		}
		dest, _ := json.Marshal([]draftDest{{ChannelID: d.Channel, UserIDs: d.Users, ThreadTS: d.ThreadTS, Broadcast: d.Broadcast}})
		files, _ := json.Marshal(append([]string{}, d.FileIDs...))
		p := url.Values{"draft_id": {id}, "blocks": {string(blocks)}, "destinations": {string(dest)}, "file_ids": {string(files)},
			"attachments": {"[]"}, "is_from_composer": {"false"}, "date_scheduled": {"0"}, "client_last_updated_ts": {msNow()}}
		var res struct {
			Draft draftRaw `json:"draft"`
		}
		if err := a.C.Call(ctx, "drafts.update", p, &res); err != nil {
			return Draft{}, err
		}
		if res.Draft.ID == "" {
			res.Draft.ID = id
		}
		res.Draft.DateScheduled = 0
		nd := a.savedDraft(&res.Draft, DraftOpts{ID: id, Channel: d.Channel, Users: d.Users, ThreadTS: d.ThreadTS, Broadcast: d.Broadcast, FileIDs: d.FileIDs})
		return nd, nil
	}
	return Draft{}, errors.New("core: scheduled message not found")
}

func scheduledOf(d Draft) ScheduledMessage {
	return ScheduledMessage{ID: d.ID, Channel: d.Channel, ThreadTS: d.ThreadTS, PostAt: d.DateScheduled, DateCreated: d.DateCreated,
		Text: d.Text, Doc: d.Doc, Blocks: d.Blocks}
}

// ScheduledMessages lists scheduled messages (ch "" = all), soonest first.
func (a *App) ScheduledMessages(ctx context.Context, ch string) ([]ScheduledMessage, error) {
	ds, err := a.Drafts(ctx)
	if err != nil {
		return nil, err
	}
	var out []ScheduledMessage
	for _, d := range ds {
		if d.DateScheduled > 0 && (ch == "" || d.Channel == ch) {
			out = append(out, scheduledOf(d))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PostAt < out[j].PostAt })
	return out, nil
}

// ScheduledFor is the scheduled messages of a conversation (threadTS "":
// those not in a thread) or of a thread, from the drafts as last seen,
// soonest first: Slack's getScheduledDraftsForChannel (QV8V), a draft
// addressed to the channel, or to a DM's member by user id. loaded is
// false until the drafts were first seen. It doesn't block.
func (a *App) ScheduledFor(ch, threadTS string) (out []ScheduledMessage, loaded bool) {
	dmUser := ""
	if c, ok := a.S.Conv(ch); ok && c.IsIM {
		dmUser = c.User
	}
	a.mu.Lock()
	loaded = a.drafts.byID != nil
	for _, d := range a.drafts.byID {
		if d.DateScheduled == 0 || d.ThreadTS != threadTS {
			continue
		}
		if d.Channel != ch && !(d.Channel == "" && dmUser != "" && len(d.Users) == 1 && d.Users[0] == dmUser) {
			continue
		}
		out = append(out, scheduledOf(d))
	}
	a.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].PostAt < out[j].PostAt })
	return out, loaded
}

// DeleteScheduled cancels a scheduled message.
func (a *App) DeleteScheduled(ctx context.Context, ch, id string) error {
	return a.DeleteDraft(ctx, id)
}

// onDraftEvent turns draft_create/update/delete/send into Event{Type:"draft"}.
func (a *App) onDraftEvent(typ string, raw json.RawMessage) {
	var e struct {
		DraftID string    `json:"draft_id"`
		Draft   *draftRaw `json:"draft"`
	}
	_ = json.Unmarshal(raw, &e)
	ev := Event{Type: "draft", Name: strings.TrimPrefix(typ, "draft_"), ID: e.DraftID, Raw: raw}
	if e.Draft != nil && e.Draft.ID != "" {
		d := a.draftOf(e.Draft)
		ev.Draft = &d
		ev.Channel, ev.ThreadTS = d.Channel, d.ThreadTS
		if ev.ID == "" {
			ev.ID = d.ID
		}
	}
	switch {
	case typ == "draft_delete" || typ == "draft_send" || (e.Draft != nil && (e.Draft.IsSent || e.Draft.IsDeleted)):
		if ev.ID != "" {
			a.dropDraft(ev.ID)
		}
	case ev.Draft != nil:
		a.putDraft(*ev.Draft)
	}
	a.emit(ev)
}
