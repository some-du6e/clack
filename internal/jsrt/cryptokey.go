package jsrt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
)

// CryptoKey material never reaches JS. A CryptoKey holds, and IndexedDB
// stores, only its sealed form: the key bytes with their type, extractable
// flag and usages, AES-256-GCM encrypted under the master key
// (Options.MasterKey). Every operation unseals it here and checks those
// sealed attributes, so editing what JS or the storage file holds can't make
// a key exportable or give it another use.

const sealLabel = "clack-cryptokey-v1"

type cryptoKey struct {
	Type        string   `json:"t"` // "secret" (AES-GCM), "public" or "private" (ECDSA P-256)
	Extractable bool     `json:"e"`
	Usages      []string `json:"u"`
	Raw         []byte   `json:"r"`
}

// sealer is the AEAD under the master key, loaded on first use.
func (r *Runtime) sealer() (cipher.AEAD, error) {
	if r.seal != nil {
		return r.seal, nil
	}
	var master []byte
	if r.opts.MasterKey != nil {
		m, err := r.opts.MasterKey()
		if err != nil {
			r.opts.Log("error", "jsrt: CryptoKey master key: "+err.Error())
			return nil, errOperation
		}
		master = m
	} else {
		// no persistent key: CryptoKeys last as long as this runtime
		master = make([]byte, 32)
		rand.Read(master)
	}
	if len(master) != 32 {
		return nil, errOperation
	}
	block, err := aes.NewCipher(master)
	if err != nil {
		return nil, errOperation
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errOperation
	}
	r.seal = g
	return g, nil
}

func (r *Runtime) sealKey(k cryptoKey) ([]byte, error) {
	g, err := r.sealer()
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(k)
	if err != nil {
		return nil, errOperation
	}
	nonce := make([]byte, g.NonceSize())
	rand.Read(nonce)
	return g.Seal(nonce, nonce, plain, []byte(sealLabel)), nil
}

func (r *Runtime) openKey(sealed []byte) (cryptoKey, error) {
	var k cryptoKey
	g, err := r.sealer()
	if err != nil {
		return k, err
	}
	if len(sealed) < g.NonceSize() {
		return k, errOperation
	}
	plain, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], []byte(sealLabel))
	if err != nil || json.Unmarshal(plain, &k) != nil {
		return k, errOperation
	}
	return k, nil
}

// useKey returns the bytes of a key of type typ that allows usage.
func (r *Runtime) useKey(sealed []byte, typ, usage string) ([]byte, error) {
	k, err := r.openKey(sealed)
	if err != nil {
		return nil, err
	}
	if k.Type != typ || !slices.Contains(k.Usages, usage) {
		return nil, &JSError{Name: "InvalidAccessError", Message: "The key does not support the '" + usage + "' operation"}
	}
	return k.Raw, nil
}

// exportKey returns an extractable key's bytes (a public key always is).
func (r *Runtime) exportKey(sealed []byte) ([]byte, error) {
	k, err := r.openKey(sealed)
	if err != nil {
		return nil, err
	}
	if !k.Extractable {
		return nil, &JSError{Name: "InvalidAccessError", Message: "key is not extractable"}
	}
	return k.Raw, nil
}

// legacyKey matches a CryptoKey as IndexedDB first stored it, its bytes in
// the clear: ["key",type,extractable,algorithm,usages,base64]. Quotes in a
// stored string are escaped and a stored array is ["arr",[…]], so nothing
// else matches.
var legacyKey = regexp.MustCompile(`\["key","(secret|public|private)",(true|false),\{[^{}]*\},(\[(?:"(?:sign|verify|encrypt|decrypt|wrapKey|unwrapKey)"(?:,"(?:sign|verify|encrypt|decrypt|wrapKey|unwrapKey)")*)?\]),"([A-Za-z0-9+/=]*)"\]`)

// sealStoredKeys rewrites any clear-text CryptoKey in the IndexedDB storage
// to its sealed form. Without a lasting master key it leaves them: sealing
// under a random one would lose them.
func (r *Runtime) sealStoredKeys(kv KV) {
	if r.opts.MasterKey == nil {
		return
	}
	for _, name := range kv.Keys() {
		v, ok := kv.Get(name)
		if !ok || !legacyKey.MatchString(v) {
			continue
		}
		out := legacyKey.ReplaceAllStringFunc(v, func(m string) string {
			p := legacyKey.FindStringSubmatch(m)
			k := cryptoKey{Type: p[1], Extractable: p[2] == "true"}
			raw, err := base64.StdEncoding.DecodeString(p[4])
			if err != nil || json.Unmarshal([]byte(p[3]), &k.Usages) != nil {
				return m
			}
			k.Raw = raw
			sealed, err := r.sealKey(k)
			if err != nil {
				return m
			}
			return `["ckey","` + base64.StdEncoding.EncodeToString(sealed) + `"]`
		})
		if out != v {
			kv.Set(name, out)
		}
	}
}
