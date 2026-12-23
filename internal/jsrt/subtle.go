package jsrt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"math/big"

	"github.com/some-du6e/clack/internal/localimg"
)

// The native halves of crypto.subtle (js/web.js). Keys are bytes JS holds in
// CryptoKey's private fields: an AES key as is, a P-256 public key as the
// uncompressed point (65 bytes) and a private one as d (32) then that point.

var errOperation = &JSError{Name: "OperationError", Message: "The operation failed for an operation-specific reason"}

// aesGCM seals (or opens) data. tagBits is WebCrypto's tagLength.
func aesGCM(open bool, key, iv, data, aad []byte, tagBits int) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errOperation
	}
	var g cipher.AEAD
	switch {
	case len(iv) == 0:
		return nil, errOperation
	case tagBits == 128:
		g, err = cipher.NewGCMWithNonceSize(block, len(iv))
	case len(iv) == 12 && tagBits%8 == 0:
		g, err = cipher.NewGCMWithTagSize(block, tagBits/8)
	default:
		err = errors.New("unsupported tag length")
	}
	if err != nil {
		return nil, errOperation
	}
	if !open {
		return g.Seal(nil, iv, data, aad), nil
	}
	out, err := g.Open(nil, iv, data, aad)
	if err != nil {
		return nil, errOperation
	}
	return out, nil
}

// p256Generate returns a new private key: d then the public point.
func p256Generate() ([]byte, error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, errOperation
	}
	return append(k.Bytes(), k.PublicKey().Bytes()...), nil
}

func p256Public(point []byte) (*ecdsa.PublicKey, error) {
	if _, err := ecdh.P256().NewPublicKey(point); err != nil || len(point) != 65 {
		return nil, errOperation
	}
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(point[1:33]), Y: new(big.Int).SetBytes(point[33:])}, nil
}

// p256Sign signs hash, returning r then s, 32 bytes each (IEEE P1363, as
// WebCrypto's ECDSA signatures are; not ASN.1).
func p256Sign(key, hash []byte) ([]byte, error) {
	if len(key) != 32+65 {
		return nil, errOperation
	}
	pub, err := p256Public(key[32:])
	if err != nil {
		return nil, err
	}
	r, s, err := ecdsa.Sign(rand.Reader, &ecdsa.PrivateKey{PublicKey: *pub, D: new(big.Int).SetBytes(key[:32])}, hash)
	if err != nil {
		return nil, errOperation
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return out, nil
}

func p256Verify(point, hash, sig []byte) (bool, error) {
	pub, err := p256Public(point)
	if err != nil {
		return false, err
	}
	if len(sig) != 64 {
		return false, nil
	}
	return ecdsa.Verify(pub, hash, new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])), nil
}

// ---- object URLs the native UI can draw ----

// maxObjectURLBytes caps what one runtime's object URLs hold on the Go heap
// for <img>; past it a new URL still works in JS but doesn't draw.
const maxObjectURLBytes = 64 << 20

// putObjectURL publishes an image blob's bytes under its blob: URL, where
// the image cache reads them.
func (r *Runtime) putObjectURL(url string, data []byte) {
	if !localimg.IsBlob(url) || r.objectBytes+len(data) > maxObjectURLBytes {
		return
	}
	if r.objectURLs == nil {
		r.objectURLs = map[string]int{}
	}
	r.objectURLs[url] = len(data)
	r.objectBytes += len(data)
	localimg.PutBlob(url, data)
}

func (r *Runtime) dropObjectURL(url string) {
	if n, ok := r.objectURLs[url]; ok {
		delete(r.objectURLs, url)
		r.objectBytes -= n
		localimg.Drop(url)
	}
}

func (r *Runtime) dropObjectURLs() {
	for url := range r.objectURLs {
		r.dropObjectURL(url)
	}
}
