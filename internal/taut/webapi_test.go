package taut

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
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

// A CryptoKey a plugin stores is sealed under a key file no storage API reads.
func TestPluginCryptoKeysSealed(t *testing.T) {
	h := newHarness(t)
	h.js(`const key = await crypto.subtle.importKey('raw', new TextEncoder().encode('synthetic-key-32-bytes-long-0000'), 'AES-GCM', false, ['encrypt'])
		await new Promise((resolve, reject) => {
			const req = indexedDB.open('sealed', 1)
			req.onupgradeneeded = () => req.result.createObjectStore('s')
			req.onerror = () => reject(req.error)
			req.onsuccess = () => {
				const tx = req.result.transaction('s', 'readwrite')
				tx.objectStore('s').put(key, 'k')
				tx.oncomplete = () => resolve()
				tx.onabort = () => reject(tx.error)
			}
		})`)
	if err := h.tt.data.flush(); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(h.dir, "storage", "indexedDB.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, clear := range []string{"synthetic-key-32-bytes", base64.StdEncoding.EncodeToString([]byte("synthetic-key-32-bytes-long-0000"))} {
		if strings.Contains(string(stored), clear) {
			t.Errorf("indexedDB.json holds the key in clear")
		}
	}
	info, err := os.Stat(filepath.Join(h.dir, "keys", "cryptokey.key"))
	if err != nil || info.Size() != 32 {
		t.Fatalf("master key file: %v, %v", info, err)
	}
	// a restart reads the same master key back
	first, err := h.tt.data.masterKey()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := newDataStore(h.dir).masterKey(); err != nil || !bytes.Equal(first, again) {
		t.Errorf("master key changed on reopen: %v", err)
	}
}
