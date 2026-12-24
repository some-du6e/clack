package jsrt

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/localimg"
)

// TestIndexedDBPersists: records, non-extractable CryptoKeys among them,
// survive into a new runtime over the same storage.
func TestIndexedDBPersists(t *testing.T) {
	kvs := map[string]KV{}
	master := bytes.Repeat([]byte{7}, 32)
	storage := func(o *Options) {
		o.MasterKey = func() ([]byte, error) { return master, nil }
		o.Storage = func(ns string) KV {
			if kvs[ns] == nil {
				kvs[ns] = NewMemKV()
			}
			return kvs[ns]
		}
	}
	const open = `const open = () => new Promise((resolve, reject) => {
		const req = indexedDB.open('persist', 1)
		req.onupgradeneeded = () => req.result.createObjectStore('keys')
		req.onsuccess = () => resolve(req.result)
		req.onerror = () => reject(req.error)
	})
	const done = (req) => new Promise((resolve, reject) => { req.onsuccess = () => resolve(req.result); req.onerror = () => reject(req.error) })
	const alg = { name: 'ECDSA', hash: 'SHA-256' }, data = new Uint8Array([1, 2, 3])
	`
	run := func(body string) string {
		r := newTest(t, storage)
		defer r.Close()
		if _, err := r.Eval("t.js", "globalThis.run = async () => {"+open+body+"}"); err != nil {
			t.Fatal(err)
		}
		out, err := r.Call(t.Context(), "run")
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	sig := run(`const pair = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])
		const db = await open()
		const tx = db.transaction('keys', 'readwrite')
		tx.objectStore('keys').put({ priv: pair.privateKey, pub: pair.publicKey }, 'device')
		await new Promise((resolve) => { tx.oncomplete = resolve })
		return btoa(String.fromCharCode(...new Uint8Array(await crypto.subtle.sign(alg, pair.privateKey, data))))`)
	got := run(`const db = await open()
		const { priv, pub } = await done(db.transaction('keys').objectStore('keys').get('device'))
		const old = Uint8Array.from(atob(` + sig + `), (c) => c.charCodeAt(0))
		const fresh = await crypto.subtle.sign(alg, priv, data)
		return [priv.extractable, await crypto.subtle.verify(alg, pub, old, data), await crypto.subtle.verify(alg, pub, fresh, data)].join()`)
	if got != `"false,true,true"` {
		t.Errorf("after reopening: %s", got)
	}
}

// TestStoredKeysSealed: a key's bytes are neither in storage nor readable
// by editing what is, and a clear-text key stored earlier is sealed.
func TestStoredKeysSealed(t *testing.T) {
	kv := NewMemKV()
	raw := bytes.Repeat([]byte{0xa5}, 32)
	clear := base64.StdEncoding.EncodeToString(raw)
	kv.Set(`["old"]`, `{"version":1,"stores":{"keys":{"keyPath":null,"autoIncrement":false}}}`)
	kv.Set(`["old","keys","\"k\""]`, `["key","secret",false,{"name":"AES-GCM","length":256},["encrypt","decrypt"],"`+clear+`"]`)
	master := bytes.Repeat([]byte{7}, 32)
	options := func(o *Options) {
		o.MasterKey = func() ([]byte, error) { return master, nil }
		o.Storage = func(string) KV { return kv }
	}
	run := func() string {
		r := newTest(t, options)
		defer r.Close()
		if _, err := r.Eval("t.js", `globalThis.run = async () => {
			const done = (req) => new Promise((resolve, reject) => { req.onsuccess = () => resolve(req.result); req.onerror = () => reject(req.error) })
			const db = await done(indexedDB.open('old'))
			const key = await done(db.transaction('keys').objectStore('keys').get('k'))
			const iv = new Uint8Array(12)
			const sealed = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, iv)
			const exported = await crypto.subtle.exportKey('raw', key).then(() => 'exported', (e) => e.name)
			return [key.extractable, sealed.byteLength, exported].join()
		}`); err != nil {
			t.Fatal(err)
		}
		out, err := r.Call(t.Context(), "run")
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for range 2 { // the run that seals it, then a restart
		if got := run(); got != `"false,28,InvalidAccessError"` {
			t.Errorf("the stored key: %s", got)
		}
		for _, name := range kv.Keys() {
			if v, _ := kv.Get(name); strings.Contains(v, clear) {
				t.Errorf("%s still holds the key in clear", name)
			}
		}
	}
}

// TestObjectURLForImages: an image blob's object URL is readable natively
// until it is revoked or the runtime closes.
func TestObjectURLForImages(t *testing.T) {
	r := newTest(t)
	if _, err := r.Eval("t.js", `globalThis.make = () => URL.createObjectURL(new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }))`); err != nil {
		t.Fatal(err)
	}
	make := func() string {
		out, err := r.Call(t.Context(), "make")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Trim(string(out), `"`)
	}
	revoked, kept := make(), make()
	if b, ok := localimg.Get(revoked); !ok || string(b) != "\x01\x02\x03" {
		t.Fatalf("Get(%q) = %v, %v", revoked, b, ok)
	}
	if _, err := r.Eval("r.js", `URL.revokeObjectURL('`+revoked+`')`); err != nil {
		t.Fatal(err)
	}
	if _, ok := localimg.Get(revoked); ok {
		t.Error("a revoked URL still holds its bytes")
	}
	r.Close()
	<-r.Done()
	if _, ok := localimg.Get(kept); ok {
		t.Error("a closed runtime's URL still holds its bytes")
	}
}
