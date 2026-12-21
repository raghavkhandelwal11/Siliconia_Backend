// Package crypto provides envelope encryption for sensitive fields such as
// TOTP secrets, PAN and bank details (LLD 15, TRS NFR-SEC-05). Each value gets
// its own random data key, which is itself encrypted with the master key, so
// the master key can later be replaced by a managed key without re-design.
//
// Key versions (T8.3, assessment D3): every value sealed since December 2026
// starts with the fingerprint of the master key that sealed it, so a box can
// hold the current key plus previous ones during a rotation, and the
// rotate-key command can find every value still under an old key.
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

const (
	versionUnkeyed byte = 1 // no key fingerprint: opened by trying each key
	versionKeyed   byte = 2 // version | key fingerprint | ...
	kidLen              = 4
)

type masterKey struct {
	kid  []byte
	aead cipher.AEAD
}

// Box encrypts with the current master key and decrypts with it or any
// previous key it was given.
type Box struct {
	current  masterKey
	previous []masterKey
}

// NewBox creates a box from a base64 32-byte master key. previous keys (also
// base64) are only used to open values sealed before a rotation.
func NewBox(masterKeyB64 string, previous ...string) (*Box, error) {
	cur, err := parseKey(masterKeyB64)
	if err != nil {
		return nil, err
	}
	b := &Box{current: cur}
	for _, p := range previous {
		k, err := parseKey(p)
		if err != nil {
			return nil, fmt.Errorf("crypto: previous key: %w", err)
		}
		if !bytes.Equal(k.kid, cur.kid) {
			b.previous = append(b.previous, k)
		}
	}
	return b, nil
}

func parseKey(b64 string) (masterKey, error) {
	key, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(key) != 32 {
		return masterKey{}, errors.New("crypto: master key must be 32 bytes, base64-encoded")
	}
	aead, err := newGCM(key)
	if err != nil {
		return masterKey{}, err
	}
	return masterKey{kid: Fingerprint(key), aead: aead}, nil
}

// Fingerprint identifies a raw master key without revealing it: the first 4
// bytes of a domain-separated SHA-256. Operators compare it (as hex) with the
// escrow copy to prove the stored key is the one in use.
func Fingerprint(rawKey []byte) []byte {
	h := sha256.Sum256(append([]byte("siliconics-master-key-id:"), rawKey...))
	return h[:kidLen]
}

// KeyID is the current master key's fingerprint in hex.
func (b *Box) KeyID() string { return hex.EncodeToString(b.current.kid) }

// NeedsRotation reports whether ciphertext is not sealed under the current key.
func (b *Box) NeedsRotation(ciphertext []byte) bool {
	return len(ciphertext) < 1+kidLen || ciphertext[0] != versionKeyed || !bytes.Equal(ciphertext[1:1+kidLen], b.current.kid)
}

// SealedKeyID is the hex fingerprint recorded in ciphertext, or "" for values
// from before key versions.
func SealedKeyID(ciphertext []byte) string {
	if len(ciphertext) < 1+kidLen || ciphertext[0] != versionKeyed {
		return ""
	}
	return hex.EncodeToString(ciphertext[1 : 1+kidLen])
}

// Seal encrypts plaintext. aad binds the ciphertext to its context (for
// example the account ID), so it cannot be copied to another record.
//
// Layout: version(2) | key fingerprint | nonce(master) | sealed data key | nonce(data) | sealed plaintext
func (b *Box) Seal(plaintext, aad []byte) ([]byte, error) {
	master := b.current.aead
	dataKey := make([]byte, 32)
	if _, err := rand.Read(dataKey); err != nil {
		return nil, err
	}
	dataAEAD, err := newGCM(dataKey)
	if err != nil {
		return nil, err
	}
	n1 := nonce(master)
	sealedKey := master.Seal(nil, n1, dataKey, aad)
	n2 := nonce(dataAEAD)
	sealed := dataAEAD.Seal(nil, n2, plaintext, aad)

	out := make([]byte, 0, 1+kidLen+len(n1)+len(sealedKey)+len(n2)+len(sealed))
	out = append(out, versionKeyed)
	out = append(out, b.current.kid...)
	out = append(out, n1...)
	out = append(out, sealedKey...)
	out = append(out, n2...)
	return append(out, sealed...), nil
}

// Open decrypts a value produced by Seal with the same aad, under the
// current key or a previous one.
func (b *Box) Open(ciphertext, aad []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return nil, errors.New("crypto: malformed ciphertext")
	}
	switch ciphertext[0] {
	case versionKeyed:
		if len(ciphertext) < 1+kidLen {
			return nil, errors.New("crypto: malformed ciphertext")
		}
		kid := ciphertext[1 : 1+kidLen]
		for _, k := range b.keys() {
			if bytes.Equal(k.kid, kid) {
				return openWith(k.aead, ciphertext[1+kidLen:], aad)
			}
		}
		return nil, fmt.Errorf("crypto: sealed with key %x, which this server does not have (set ENCRYPTION_PREVIOUS_KEYS)", kid)
	case versionUnkeyed:
		var err error
		for _, k := range b.keys() {
			var plain []byte
			if plain, err = openWith(k.aead, ciphertext[1:], aad); err == nil {
				return plain, nil
			}
		}
		return nil, err
	}
	return nil, errors.New("crypto: malformed ciphertext")
}

func (b *Box) keys() []masterKey { return append([]masterKey{b.current}, b.previous...) }

func openWith(master cipher.AEAD, p, aad []byte) ([]byte, error) {
	ns := master.NonceSize()
	keyLen := 32 + master.Overhead()
	if len(p) < ns+keyLen+ns {
		return nil, errors.New("crypto: malformed ciphertext")
	}
	n1, p := p[:ns], p[ns:]
	sealedKey, p := p[:keyLen], p[keyLen:]
	dataKey, err := master.Open(nil, n1, sealedKey, aad)
	if err != nil {
		return nil, fmt.Errorf("crypto: open data key: %w", err)
	}
	dataAEAD, err := newGCM(dataKey)
	if err != nil {
		return nil, err
	}
	n2, sealed := p[:ns], p[ns:]
	plain, err := dataAEAD.Open(nil, n2, sealed, aad)
	if err != nil {
		return nil, fmt.Errorf("crypto: open value: %w", err)
	}
	return plain, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonce(a cipher.AEAD) []byte {
	n := make([]byte, a.NonceSize())
	_, _ = rand.Read(n)
	return n
}
