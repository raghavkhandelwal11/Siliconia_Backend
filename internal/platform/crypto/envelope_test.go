package crypto

import (
	"bytes"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"strings"
	"testing"
)

var key = config.DevKey("encryption-master")

func TestSealOpenRoundTrip(t *testing.T) {
	b, err := NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := b.Seal([]byte("JBSWY3DPEHPK3PXP"), []byte("account-1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("JBSWY3DPEHPK3PXP")) {
		t.Fatal("plaintext visible in ciphertext")
	}
	pt, err := b.Open(ct, []byte("account-1"))
	if err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("round trip failed: %q %v", pt, err)
	}
}

func TestOpenRejectsWrongContextAndTampering(t *testing.T) {
	b, _ := NewBox(key)
	ct, _ := b.Seal([]byte("secret"), []byte("account-1"))
	if _, err := b.Open(ct, []byte("account-2")); err == nil {
		t.Fatal("opened with another account's context")
	}
	ct[len(ct)-1] ^= 0xff
	if _, err := b.Open(ct, []byte("account-1")); err == nil {
		t.Fatal("opened tampered ciphertext")
	}
}

func TestSealIsRandomised(t *testing.T) {
	b, _ := NewBox(key)
	a, _ := b.Seal([]byte("same"), nil)
	c, _ := b.Seal([]byte("same"), nil)
	if bytes.Equal(a, c) {
		t.Fatal("two seals of the same value are identical")
	}
}

func TestNewBoxRejectsBadKey(t *testing.T) {
	if _, err := NewBox("c2hvcnQ="); err == nil {
		t.Fatal("accepted a short key")
	}
}

func TestKeyVersionsAndRotation(t *testing.T) {
	oldKey := config.DevKey("old-master")
	old, _ := NewBox(oldKey)
	ct, _ := old.Seal([]byte("ABCDE1234F"), []byte("acc:pan"))
	if SealedKeyID(ct) != old.KeyID() || old.NeedsRotation(ct) {
		t.Fatalf("value does not record its key: %q vs %q", SealedKeyID(ct), old.KeyID())
	}

	// After rotation the new key seals; the old one still opens old values.
	b, err := NewBox(key, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if !b.NeedsRotation(ct) {
		t.Fatal("old value not flagged for rotation")
	}
	if pt, err := b.Open(ct, []byte("acc:pan")); err != nil || string(pt) != "ABCDE1234F" {
		t.Fatalf("previous key did not open: %q %v", pt, err)
	}
	fresh, _ := b.Seal([]byte("x"), nil)
	if b.NeedsRotation(fresh) || SealedKeyID(fresh) == old.KeyID() {
		t.Fatal("new value not under the current key")
	}

	// Without the previous key the error says which key is missing.
	alone, _ := NewBox(key)
	if _, err := alone.Open(ct, []byte("acc:pan")); err == nil || !strings.Contains(err.Error(), old.KeyID()) {
		t.Fatalf("want missing-key error naming %s, got %v", old.KeyID(), err)
	}
}

// Values sealed before key versions (format 1) still open, with any known key.
func TestOpensUnversionedValues(t *testing.T) {
	b, _ := NewBox(key)
	v2, _ := b.Seal([]byte("legacy"), []byte("a"))
	v1 := append([]byte{1}, v2[1+4:]...) // the pre-December layout
	if pt, err := b.Open(v1, []byte("a")); err != nil || string(pt) != "legacy" {
		t.Fatalf("v1 value: %q %v", pt, err)
	}
	if !b.NeedsRotation(v1) || SealedKeyID(v1) != "" {
		t.Fatal("v1 value should need rotation and have no key id")
	}
	rotated, _ := NewBox(config.DevKey("new-master"), key)
	if pt, err := rotated.Open(v1, []byte("a")); err != nil || string(pt) != "legacy" {
		t.Fatalf("v1 value under a previous key: %q %v", pt, err)
	}
}
