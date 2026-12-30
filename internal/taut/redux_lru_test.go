package taut

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// Synthetic fixtures only.

func TestLazyMapLRUAndMirrorSections(t *testing.T) {
	h := newHarness(t)

	// 1. mirror.sections() must not trigger a full SnapshotNow() build.
	buildsBefore := h.app.SnapshotBuilds()
	if got := h.tt.mirror.sections(); got == nil {
		t.Fatalf("mirror.sections() returned nil")
	}
	if h.app.SnapshotBuilds() != buildsBefore {
		t.Fatalf("mirror.sections() bumped SnapshotBuilds from %d to %d", buildsBefore, h.app.SnapshotBuilds())
	}

	// 2. Reading many channels through state.messages[ch] must stay LRU-bounded,
	// keep plugin overrides, and transparently re-fetch evicted buckets.
	const total = 24
	for i := 0; i < total; i++ {
		ch := fmt.Sprintf("CLRU%04d", i)
		h.app.S.SetLatest(ch, []slack.Message{{
			Type: "message",
			TS:   "1700000001.000100",
			User: "UALICE",
			Text: fmt.Sprintf("synthetic-%04d", i),
		}}, true)
	}

	raw := h.js(`
		const st = __taut.getState()
		const msgs = st.messages
		msgs['COVERRIDE'] = { '1700000001.000100': { ts: '1700000001.000100', text: 'kept' } }
		const first0 = msgs['CLRU0000']
		const sameHit = (msgs['CLRU0000'] === first0)
		for (let i = 1; i < 24; i++) {
			const id = 'CLRU' + String(i).padStart(4, '0')
			const bucket = msgs[id]
			if (!bucket || !bucket['1700000001.000100']) throw new Error('missing ' + id)
		}
		// Touching an evicted oldest channel must re-fetch it cleanly from Go (new object identity).
		const after0 = msgs['CLRU0000']
		const evicted = (after0 !== first0)
		const refetched = after0?.['1700000001.000100']?.text
		const overrideText = msgs['COVERRIDE']?.['1700000001.000100']?.text
		return { sameHit, evicted, refetched, overrideText }
	`)
	var got struct {
		SameHit      bool   `json:"sameHit"`
		Evicted      bool   `json:"evicted"`
		Refetched    string `json:"refetched"`
		OverrideText string `json:"overrideText"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal %s: %v", string(raw), err)
	}
	if !got.SameHit || !got.Evicted || got.Refetched != "synthetic-0000" || got.OverrideText != "kept" {
		t.Fatalf("LRU read result = %+v", got)
	}
}
