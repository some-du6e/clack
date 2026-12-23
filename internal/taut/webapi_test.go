package taut

import (
	"os"
	"path/filepath"
	"testing"
)

// upsertEmoji adds emoji on this client, and IndexedDB is written to its own
// file under the plugin data directory.
func TestPluginWebAPIs(t *testing.T) {
	h := newHarness(t)
	h.js(`await api.redux.dispatchThunk('upsertEmoji', [{ name: 'synthetic_moji', value: 'blob:clack/synthetic', updated: 1 }])
		await new Promise((resolve, reject) => {
			const req = indexedDB.open('synthetic', 1)
			req.onupgradeneeded = () => req.result.createObjectStore('s')
			req.onerror = () => reject(req.error)
			req.onsuccess = () => {
				const tx = req.result.transaction('s', 'readwrite')
				tx.objectStore('s').put('v', 'k')
				tx.oncomplete = () => resolve()
			}
		})`)
	if url, _, ok := h.app.Emoji("synthetic_moji"); !ok || url != "blob:clack/synthetic" {
		t.Errorf("Emoji = %q, %v", url, ok)
	}
	if err := h.tt.data.flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "storage", "indexedDB.json")); err != nil {
		t.Errorf("IndexedDB wasn't persisted: %v", err)
	}
}
