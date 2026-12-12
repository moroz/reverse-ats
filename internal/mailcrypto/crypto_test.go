package mailcrypto

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestSealOpenEmailRoundTripAndSecurity(t *testing.T) {
	c, err := New("super-secret-key-base-with-plenty-of-entropy-0123456789")
	if err != nil {
		t.Fatal(err)
	}

	orig := StoredEmail{
		From:      "recruiting@acme.com",
		FromName:  "Acme Recruiting",
		To:        []string{"acme@moroz.dev"},
		Subject:   "Interview invitation for Senior Go Engineer",
		Date:      "2026-12-12T10:00:00.000Z",
		MessageID: "<msg-123@acme.com>",
		TextBody:  strings.Repeat("We would love to schedule an intro call next week. ", 40),
		HTMLBody:  "<p>We would love to schedule an intro call next week.</p>",
	}

	blob1, err := c.SealEmail("row-hash-abc", orig)
	if err != nil {
		t.Fatal(err)
	}
	blob2, err := c.SealEmail("row-hash-abc", orig)
	if err != nil {
		t.Fatal(err)
	}

	// Per-row random salt guarantees distinct ciphertexts for identical plaintext.
	if bytes.Equal(blob1, blob2) {
		t.Fatal("two encryptions of identical email must not produce identical ciphertexts")
	}
	// Plaintext must not appear anywhere in the encrypted blob.
	if bytes.Contains(blob1, []byte("Interview invitation")) || bytes.Contains(blob1, []byte("recruiting@acme.com")) {
		t.Fatal("ciphertext leaked plaintext email content")
	}
	// Compression should shrink repetitive payload significantly.
	if len(blob1) >= len(orig.TextBody) {
		t.Fatalf("expected compressed+encrypted blob (%d bytes) to be smaller than raw body (%d bytes)", len(blob1), len(orig.TextBody))
	}

	got, err := c.OpenEmail("row-hash-abc", blob1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != orig.Subject || got.From != orig.From || got.TextBody != orig.TextBody || got.HTMLBody != orig.HTMLBody {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, orig)
	}

	// Cross-row transplant (different rowID) must fail AEAD authentication.
	if _, err := c.OpenEmail("row-hash-OTHER", blob1); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for mismatched rowID, got %v", err)
	}

	// Wrong secret key base must fail AEAD authentication.
	other, err := New("a-completely-different-secret-key-base-9876543210")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.OpenEmail("row-hash-abc", blob1); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for wrong key, got %v", err)
	}

	// Bit flip anywhere in salt or ciphertext must fail authentication.
	tampered := append([]byte(nil), blob1...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := c.OpenEmail("row-hash-abc", tampered); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for tampered ciphertext, got %v", err)
	}
	tamperedSalt := append([]byte(nil), blob1...)
	tamperedSalt[2] ^= 0x80
	if _, err := c.OpenEmail("row-hash-abc", tamperedSalt); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for tampered salt, got %v", err)
	}
}

func TestKeyValidation(t *testing.T) {
	if _, err := New(""); !errors.Is(err, ErrNoKey) {
		t.Fatalf("expected ErrNoKey, got %v", err)
	}
	if _, err := New("too-short"); !errors.Is(err, ErrWeakKey) {
		t.Fatalf("expected ErrWeakKey, got %v", err)
	}
}
