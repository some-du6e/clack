package jsrt

import (
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/localimg"
)

// TestIndexedDBPersists: records, non-extractable CryptoKeys among them,
// survive into a new runtime over the same storage.
func TestIndexedDBPersists(t *testing.T) {
	kvs := map[string]KV{}
	storage := func(o *Options) {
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
