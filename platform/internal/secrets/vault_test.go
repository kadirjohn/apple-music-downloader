package secrets

import (
	"strings"
	"testing"
)

func TestSealOpenRoundTrip(t *testing.T) {
	t.Parallel()
	v, err := NewVault([]byte("0123456789abcdef0123456789abcdef"), 1)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := v.Seal("123456:ABC-DEF-bot-token")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "ABC-DEF") {
		t.Fatal("ciphertext leaks plaintext")
	}
	if !strings.HasPrefix(sealed, "v1:") {
		t.Fatalf("missing version prefix: %q", sealed)
	}
	got, err := v.Open(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got != "123456:ABC-DEF-bot-token" {
		t.Fatalf("round trip mismatch: %q", got)
	}
	// Same plaintext must produce different ciphertext (random nonce).
	sealed2, _ := v.Seal("123456:ABC-DEF-bot-token")
	if sealed == sealed2 {
		t.Fatal("nonce is not random")
	}
}

func TestOpenRejectsTamperingAndWrongKey(t *testing.T) {
	t.Parallel()
	v, _ := NewVault([]byte("key-one-key-one-key-one"), 1)
	sealed, _ := v.Seal("secret")
	tampered := sealed[:len(sealed)-2] + "AA"
	if tampered == sealed {
		t.Skip("tamper happened to be identity")
	}
	if _, err := v.Open(tampered); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	other, _ := NewVault([]byte("key-two-key-two-key-two"), 1)
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("wrong key must fail")
	}
	v2, _ := NewVault([]byte("key-one-key-one-key-one"), 2)
	if _, err := v2.Open(sealed); err == nil {
		t.Fatal("key version mismatch must fail")
	}
	if _, err := v.Open("garbage"); err == nil {
		t.Fatal("garbage must fail")
	}
}

func TestKeyedHashAndMask(t *testing.T) {
	t.Parallel()
	v, _ := NewVault([]byte("master-key-material"), 1)
	a := v.HashKeyed("5551234")
	b := v.HashKeyed("5551234")
	c := v.HashKeyed("5551235")
	if a != b {
		t.Fatal("hash must be deterministic")
	}
	if a == c {
		t.Fatal("hash must differ per value")
	}
	if strings.Contains(a, "5551234") {
		t.Fatal("hash leaks the value")
	}
	if got := MaskToken("123456:ABCDEFGH"); !strings.HasSuffix(got, "EFGH") || strings.Contains(got, "ABCD") {
		t.Fatalf("bad mask %q", got)
	}
	if MaskToken("") != "" {
		t.Fatal("empty token must mask to empty")
	}
}

func TestNewVaultRequiresKey(t *testing.T) {
	t.Parallel()
	if _, err := NewVault(nil, 1); err != ErrKeyMissing {
		t.Fatalf("expected ErrKeyMissing, got %v", err)
	}
}
