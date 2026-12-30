package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Optimistic sends.
//
// Send inserts a pending copy of the message into the cached timeline (or
// thread) under a local ts and emits Event{Type:"message"} with
// Msg.Pending=true at once. When Slack confirms (the realtime echo with
// the same client_msg_id, or the chat.postMessage reply, whichever comes
// first) the pending copy is replaced and Event{Type:"sent", ReplacesTS:
// <local ts>, TS: <real ts>, Msg} is emitted; the echo does not produce a
// second "message" event. On failure the copy stays with Failed=true
// (Event{Type:"update"}) until Resend or DiscardPending.

type pendingSend struct {
	opts      SendOpts
	ts        string // local ts of the pending copy
	realTS    string // set once confirmed
	failed    bool
	confirmed bool
	done      chan struct{} // closed on confirmation or discard to stop queued posts and retries
	// files: a file message's placeholder (Upload): never Failed (Slack
	// removes it and gives the files back), and release frees its
	// previews once it is gone.
	files   bool
	release func()
}

// pendingTS returns a local ts that sorts after everything cached in ch.
func (a *App) pendingTS(ch, threadTS string) string {
	now := time.Now()
	ts := fmt.Sprintf("%d.%06d", now.Unix(), now.Nanosecond()/1000)
	var last string
	if threadTS != "" {
		if th, ok := a.S.Thread(ch, threadTS); ok && len(th) > 0 {
			last = th[len(th)-1].TS
		}
	} else if tl := a.S.Timeline(ch); tl != nil && len(tl.Msgs) > 0 {
		last = tl.Msgs[len(tl.Msgs)-1].TS
	}
	a.mu.Lock()
	for _, p := range a.pending {
		if !p.confirmed && store.TSLess(last, p.ts) {
			last = p.ts
		}
	}
	a.mu.Unlock()
	if last != "" && !store.TSLess(last, ts) {
		ts = tsAfter(last)
	}
	return ts
}

// tsAfter returns ts plus one microsecond.
func tsAfter(ts string) string {
	sec, frac, ok := strings.Cut(ts, ".")
	s, err1 := strconv.ParseInt(sec, 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	if !ok || err1 != nil || err2 != nil || len(frac) != 6 {
		return ts + "1"
	}
	f++
	if f > 999999 {
		s, f = s+1, 0
	}
	return fmt.Sprintf("%d.%06d", s, f)
}

func isTopLevel(m *slack.Message) bool {
	return m.ThreadTS == "" || m.ThreadTS == m.TS || m.Subtype == "thread_broadcast" || m.ReplyBroadcast
}

// putLocal inserts or replaces a message in the cached timeline / thread.
func (a *App) putLocal(ch string, m slack.Message) {
	if isTopLevel(&m) {
		a.S.UpsertLocal(ch, m) // the local clock's ts: the notifications' maxTs takes the server's alone
	}
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		a.S.AddReplyLocal(ch, m)
	}
}

// putSent is putLocal for the server's copy of a send (the API's answer,
// or its echo once confirmed): its ts is the server's.
func (a *App) putSent(ch string, m slack.Message) {
	a.S.NoteAdded(m.TS)
	a.putLocal(ch, m)
}

// putChanged is putLocal for the socket's message_changed of a message no
// window or cached thread held: a top-level message goes into the window
// only inside the range the window holds (store.UpsertInRange: one older
// than a window with more history beyond it stays out, as Slack's invH
// keeps it a slice of its own), a reply to its cached thread.
func (a *App) putChanged(ch string, m slack.Message) {
	if isTopLevel(&m) {
		a.S.UpsertInRange(ch, m)
	}
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		a.S.AddReply(ch, m)
	}
}

// Send posts a message optimistically (see above). It blocks until Slack
// answers and returns the confirmed message.
func (a *App) Send(ctx context.Context, o SendOpts) (Message, error) {
	if o.Channel == "" {
		return Message{}, errors.New("core: Send needs a channel")
	}
	cid := o.ClientMsgID
	if cid == "" {
		cid = clientMsgID()
	}
	return a.send(ctx, o, cid)
}

// registerPending reserves a unique timestamp for both text and file sends.
func (a *App) registerPending(cid string, p *pendingSend) bool {
	p.ts = a.pendingTS(p.opts.Channel, p.opts.ThreadTS)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending[cid] != nil {
		return false
	}
	// Concurrent sends can compute the same timestamp before either registers.
	for _, other := range a.pending {
		if !other.confirmed && !store.TSLess(other.ts, p.ts) {
			p.ts = tsAfter(other.ts)
		}
	}
	a.pending[cid] = p
	return true
}

func (a *App) send(ctx context.Context, o SendOpts, cid string) (Message, error) {
	p := &pendingSend{opts: o, done: make(chan struct{})}
	if !a.registerPending(cid, p) {
		return Message{}, errors.New("core: client_msg_id already in use")
	}
	local := slack.Message{Type: "message", TS: p.ts, User: a.S.SelfID(), Text: o.Text, ThreadTS: o.ThreadTS,
		ClientMsgID: cid, Blocks: o.Blocks, ReplyBroadcast: o.Broadcast && o.ThreadTS != "", IsPending: true}
	a.putLocal(o.Channel, local)
	v := a.message(o.Channel, &local)
	a.emit(Event{Type: "message", Channel: o.Channel, TS: p.ts, ThreadTS: o.ThreadTS, UserID: local.User, Msg: &v,
		ClientMsgID: cid, Reply: !isTopLevel(&local), ConvKind: a.kindOf(o.Channel)})

	m, err := a.postWithRateLimitRetry(ctx, p.done, slack.PostOpts{Channel: o.Channel, Text: o.Text, ThreadTS: o.ThreadTS,
		Broadcast: o.Broadcast, Blocks: o.Blocks, Attachments: o.Attachments, ClientMsgID: cid, BlocksOnly: o.BlocksOnly,
		AgentMessageSourceType: o.AgentMessageSourceType})
	if err != nil {
		a.mu.Lock()
		confirmed := p.confirmed
		if !confirmed && a.pending[cid] != p {
			a.mu.Unlock()
			return Message{}, err // discarded while the request was in flight
		}
		if !confirmed {
			p.failed = true
		}
		a.mu.Unlock()
		if confirmed { // the echo beat the (failed) reply: it was sent after all
			if got, ok := a.S.Find(o.Channel, p.realTS); ok {
				return a.message(o.Channel, &got), nil
			}
			// Even if the confirmed message was evicted from the window, never
			// fall through and re-insert the local copy as failed.
			return Message{TS: p.realTS, ClientMsgID: cid, Text: o.Text, ThreadTS: o.ThreadTS}, nil
		}
		fm, ok := a.S.Find(o.Channel, p.ts)
		if !ok {
			// its copy went meanwhile (a newest page that started the
			// window over, an eviction): Slack's sendMessage puts the
			// failed message back at the end (addMsgToEnd) so it can be
			// retried
			a.putLocal(o.Channel, local)
			if !a.isPlaceholder(cid, p.ts) {
				a.S.Remove(o.Channel, p.ts)
				return Message{}, err
			}
			fm, ok = a.S.Find(o.Channel, p.ts)
		}
		if ok {
			fv := a.message(o.Channel, &fm)
			a.emit(Event{Type: "update", Channel: o.Channel, TS: p.ts, ThreadTS: o.ThreadTS, Msg: &fv, ClientMsgID: cid})
		}
		return Message{}, err
	}
	if m.ClientMsgID == "" {
		m.ClientMsgID = cid
	}
	if m.ThreadTS == "" {
		m.ThreadTS = o.ThreadTS
	}
	if o.Broadcast && o.ThreadTS != "" {
		m.ReplyBroadcast = true
	}
	if m.User == "" {
		m.User = local.User
	}
	a.S.KeepPin(o.Channel, m) // pinned before the reply came (store/pins.go)
	if !a.confirmPending(o.Channel, m) {
		if got, ok := a.S.Find(o.Channel, m.TS); ok { // the echo already replaced it
			m = &got
		}
	}
	return a.message(o.Channel, m), nil
}

// confirmPending swaps a pending copy for the confirmed message. It reports
// false when there was nothing pending for its client_msg_id (already
// confirmed, or not ours).
func (a *App) confirmPending(ch string, m *slack.Message) bool {
	if m.ClientMsgID == "" {
		return false
	}
	a.mu.Lock()
	p, ok := a.pending[m.ClientMsgID]
	if !ok || p.confirmed || p.opts.Channel != ch || m.TS == "" {
		a.mu.Unlock()
		return false
	}
	p.confirmed, p.failed, p.realTS = true, false, m.TS
	if p.done != nil {
		close(p.done)
	}
	cid := m.ClientMsgID
	a.retireLocal(p.ts, m.TS)
	release := p.release
	a.mu.Unlock()
	if p.files {
		log.Printf("upload: share %s confirmed", cid[:min(8, len(cid))])
		// the echo may carry stubs of files the placeholder already has
		// processed (Slack draws them from its file store)
		if old, ok := a.S.Find(ch, p.ts); ok {
			keepFiles(m, &old)
		}
	}
	if release != nil {
		defer release()
	}
	time.AfterFunc(2*time.Minute, func() {
		a.mu.Lock()
		delete(a.pending, cid)
		a.mu.Unlock()
	})
	a.S.Remove(ch, p.ts)
	a.putSent(ch, *m)
	v := a.message(ch, m)
	a.emit(Event{Type: "sent", Channel: ch, TS: m.TS, ThreadTS: m.ThreadTS, ReplacesTS: p.ts, ClientMsgID: cid,
		UserID: m.User, Msg: &v, Reply: !isTopLevel(m), ConvKind: a.kindOf(ch)})
	return true
}

type sendLaneEntry struct {
	busy chan struct{}
	refs int
}

// sendLane serializes chat.postMessage per (channel, threadTS) so rapid or
// ratelimited sends always land in FIFO order, and cleans up idle entries.
func (a *App) sendLane(ctx context.Context, done <-chan struct{}, ch, threadTS string) (func(), error) {
	key := ch + "\x00" + threadTS
	a.mu.Lock()
	if a.sendMu == nil {
		a.sendMu = map[string]*sendLaneEntry{}
	}
	e := a.sendMu[key]
	if e == nil {
		e = &sendLaneEntry{busy: make(chan struct{}, 1)}
		a.sendMu[key] = e
	}
	e.refs++
	a.mu.Unlock()
	release := func() {
		a.mu.Lock()
		e.refs--
		if e.refs == 0 && a.sendMu[key] == e {
			delete(a.sendMu, key)
		}
		a.mu.Unlock()
	}
	select {
	case e.busy <- struct{}{}:
		return func() { <-e.busy; release() }, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-done:
		release()
		return nil, context.Canceled
	}
}

// postWithRateLimitRetry sends chat.postMessage, automatically queuing and
// retrying on Slack 429 / ratelimited responses and transient 5xx/network
// errors (respecting Retry-After and ctx cancellation) with the same
// ClientMsgID so Slack deduplicates.
func (a *App) postWithRateLimitRetry(ctx context.Context, done <-chan struct{}, opts slack.PostOpts) (*slack.Message, error) {
	unlock, err := a.sendLane(ctx, done, opts.Channel, opts.ThreadTS)
	if err != nil {
		return nil, err
	}
	defer unlock()
	const maxRetries = 5
	for attempt := 0; ; attempt++ {
		select {
		case <-done:
			return nil, context.Canceled
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		m, err := a.C.Post(ctx, opts)
		if err == nil {
			if m.TS == "" {
				return nil, errors.New("core: chat.postMessage returned no timestamp")
			}
			return m, nil
		}
		if ctx.Err() != nil || errors.Is(err, slack.ErrSignedOut) {
			return nil, err
		}
		var wait time.Duration
		var he *slack.HTTPError
		var se *slack.Error
		retryable := false
		if errors.As(err, &he) {
			if he.RetryAfter > 0 {
				wait = time.Duration(he.RetryAfter) * time.Second
			}
			retryable = he.Status == 429 || he.Status >= 500
		} else if errors.As(err, &se) {
			retryable = se.Code == "ratelimited" || se.Code == "internal_error" || se.Code == "service_unavailable"
		} else {
			// Transport / network error (EOF, connection reset, DNS, timeout)
			retryable = true
		}
		if errors.Is(err, slack.RateLimited) {
			retryable = true
		}
		if !retryable || attempt >= maxRetries {
			return nil, err
		}
		if wait <= 0 {
			wait = time.Duration(attempt+1) * 1500 * time.Millisecond
		}
		if wait > slack.MaxRetryAfter {
			return nil, err // leave longer waits to an explicit retry
		}
		log.Printf("core: Send %s transient error (%v, attempt %d/%d), retrying in %s", opts.Channel, err, attempt+1, maxRetries, wait)
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-done:
			t.Stop()
			return nil, context.Canceled
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
	}
}

// Resend retries a failed send (same client_msg_id, so Slack de-duplicates).
func (a *App) Resend(ctx context.Context, ch, clientMsgID string) (Message, error) {
	a.mu.Lock()
	p, ok := a.pending[clientMsgID]
	if !ok || p.opts.Channel != ch || !p.failed || p.confirmed || p.files {
		a.mu.Unlock()
		return Message{}, errors.New("core: no failed message to resend")
	}
	p.failed = false // claim this resend atomically so concurrent Resend calls can't race
	opts := p.opts
	a.mu.Unlock()
	a.DiscardPending(ch, clientMsgID)
	return a.send(slack.NoBackoff(ctx), opts, clientMsgID) // a user retry: skip the backoff window
}

// DiscardPending drops a pending or failed local message (emits "delete").
func (a *App) DiscardPending(ch, clientMsgID string) {
	a.mu.Lock()
	p, ok := a.pending[clientMsgID]
	if !ok || p.confirmed || p.opts.Channel != ch {
		a.mu.Unlock()
		return
	}
	delete(a.pending, clientMsgID)
	if p.done != nil {
		close(p.done)
	}
	a.mu.Unlock()
	if p.release != nil {
		defer p.release()
	}
	a.S.Remove(ch, p.ts)
	a.emit(Event{Type: "delete", Channel: ch, TS: p.ts, ThreadTS: p.opts.ThreadTS, ClientMsgID: clientMsgID})
}

// pendingState reports whether a cached message is a local pending/failed copy.
func (a *App) pendingState(m *slack.Message) (pending, failed bool) {
	if m.ClientMsgID == "" {
		return false, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.pending[m.ClientMsgID]; ok && p.ts == m.TS && !p.confirmed {
		return !p.failed, p.failed
	}
	return false, false
}

// maxRetired bounds the remembered local ts of confirmed sends.
const maxRetired = 512

// retireLocal remembers that local ts was replaced by real (caller holds a.mu).
func (a *App) retireLocal(local, real string) {
	if a.retired == nil {
		a.retired = map[string]string{}
	}
	if _, ok := a.retired[local]; !ok {
		a.retiredQ = append(a.retiredQ, local)
	}
	a.retired[local] = real
	for len(a.retiredQ) > maxRetired {
		delete(a.retired, a.retiredQ[0])
		a.retiredQ = a.retiredQ[1:]
	}
}

// LocalTS reports whether ts is (or was) the local ts of an optimistic
// send, and the real ts it became once Slack confirmed it (""
// while pending or failed). Copies of the pending message that outlive
// the swap (a plugin's cached messages bucket, a view's snapshot) must be
// dropped, not shown next to the confirmed message.
func (a *App) LocalTS(ts string) (real string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r, done := a.retired[ts]; done {
		return r, true
	}
	for _, p := range a.pending {
		if p.ts == ts {
			return p.realTS, true
		}
	}
	return "", false
}

// isLocalTS reports whether ts belongs to an unconfirmed local message.
func (a *App) isLocalTS(ts string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pending {
		if p.ts == ts && !p.confirmed {
			return true
		}
	}
	return false
}

// wasConfirmed reports whether m is the (late) echo of an already confirmed send.
func (a *App) wasConfirmed(m *slack.Message) bool {
	if m.ClientMsgID == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.pending[m.ClientMsgID]
	return ok && p.confirmed && p.realTS == m.TS
}

// ClientMsgIDs lists the client_msg_ids of the messages core holds for ch
// (timeline and cached threads), for de-duplicating copies of them.
func (a *App) ClientMsgIDs(ch string) map[string]bool {
	return a.S.ClientMsgIDs(ch)
}
