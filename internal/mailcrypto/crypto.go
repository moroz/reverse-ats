package mailcrypto

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
	"lukechampine.com/blake3"

	"github.com/moroz/reverse-ats/internal/config"
)

const (
	Version              byte = 1
	SaltSize                  = 16
	MinKeyBaseBytes           = 16
	masterKeyContext          = "github.com/moroz/reverse-ats 2026-12-12 mail master key v1"
	rowKeyDomain              = "jobhunt.mail.row.v1\x00"
	maxDecompressedBytes      = 4 << 20 // 4 MiB guard against decompression bombs
)

var (
	ErrNoKey        = errors.New("JOBHUNT_SECRET_KEY_BASE (or SECRET_KEY_BASE) is not configured")
	ErrWeakKey      = fmt.Errorf("secret key base must be at least %d bytes", MinKeyBaseBytes)
	ErrInvalidBlob  = errors.New("invalid encrypted email payload")
	ErrDecrypt      = errors.New("failed to decrypt email payload (wrong key or tampered data)")
	ErrTooLarge     = errors.New("decompressed email payload exceeds size limit")
)

// StoredEmail is the decrypted email payload stored compressed and encrypted in inbox_items.
type StoredEmail struct {
	From      string   `json:"from"`
	FromName  string   `json:"fromName,omitempty"`
	To        []string `json:"to,omitempty"`
	Subject   string   `json:"subject"`
	Date      string   `json:"date"`
	MessageID string   `json:"messageId,omitempty"`
	TextBody  string   `json:"textBody"`
	HTMLBody  string   `json:"htmlBody,omitempty"`
}

// Cipher compresses and encrypts email rows using per-row keys derived from a
// secret key base via BLAKE3 and authenticated encryption with ChaCha20-Poly1305.
type Cipher struct {
	masterKey [32]byte
}

// New constructs a Cipher from a secret key base string.
func New(secretKeyBase string) (*Cipher, error) {
	secret := strings.TrimSpace(secretKeyBase)
	if secret == "" {
		return nil, ErrNoKey
	}
	if len(secret) < MinKeyBaseBytes {
		return nil, ErrWeakKey
	}
	var c Cipher
	blake3.DeriveKey(c.masterKey[:], masterKeyContext, []byte(secret))
	return &c, nil
}

// FromSecrets loads a Cipher from JOBHUNT_SECRET_KEY_BASE or SECRET_KEY_BASE
// (environment variables first, then secrets.env). Returns (nil, nil) if unset.
func FromSecrets(secrets map[string]string) (*Cipher, error) {
	raw := config.Secret("JOBHUNT_SECRET_KEY_BASE", secrets)
	if raw == "" {
		raw = config.Secret("SECRET_KEY_BASE", secrets)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return New(raw)
}

func (c *Cipher) deriveRowMaterial(salt []byte, rowID string) (key [chacha20poly1305.KeySize]byte, nonce [chacha20poly1305.NonceSize]byte) {
	h := blake3.New(32, c.masterKey[:])
	_, _ = h.Write([]byte(rowKeyDomain))
	_, _ = h.Write(salt)
	_, _ = h.Write([]byte(rowID))
	xof := h.XOF()
	_, _ = xof.Read(key[:])
	_, _ = xof.Read(nonce[:])
	return key, nonce
}

func buildAAD(version byte, salt []byte, rowID string) []byte {
	aad := make([]byte, 0, 1+len(salt)+len(rowID))
	aad = append(aad, version)
	aad = append(aad, salt...)
	aad = append(aad, rowID...)
	return aad
}

// SealEmail JSON-encodes, gzip-compresses, and encrypts email under a fresh per-row key.
// Envelope format: [version:1][salt:16][chacha20poly1305(ciphertext+tag)].
func (c *Cipher) SealEmail(rowID string, email StoredEmail) ([]byte, error) {
	if c == nil {
		return nil, ErrNoKey
	}
	rawJSON, err := json.Marshal(email)
	if err != nil {
		return nil, fmt.Errorf("marshal email: %w", err)
	}
	var gzBuf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gz.Write(rawJSON); err != nil {
		_ = gz.Close()
		return nil, fmt.Errorf("compress email: %w", err)
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("finalize compressed email: %w", err)
	}

	var salt [SaltSize]byte
	if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
		return nil, fmt.Errorf("generate row salt: %w", err)
	}
	rowKey, nonce := c.deriveRowMaterial(salt[:], rowID)
	defer func() {
		clear(rowKey[:])
		clear(nonce[:])
	}()

	aead, err := chacha20poly1305.New(rowKey[:])
	if err != nil {
		return nil, err
	}
	aad := buildAAD(Version, salt[:], rowID)
	sealed := aead.Seal(nil, nonce[:], gzBuf.Bytes(), aad)

	out := make([]byte, 0, 1+SaltSize+len(sealed))
	out = append(out, Version)
	out = append(out, salt[:]...)
	out = append(out, sealed...)
	return out, nil
}

// OpenEmail authenticates, decrypts, decompresses, and decodes a stored email blob.
func (c *Cipher) OpenEmail(rowID string, blob []byte) (*StoredEmail, error) {
	if c == nil {
		return nil, ErrNoKey
	}
	minLen := 1 + SaltSize + chacha20poly1305.Overhead
	if len(blob) < minLen {
		return nil, ErrInvalidBlob
	}
	if blob[0] != Version {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidBlob, blob[0])
	}
	salt := blob[1 : 1+SaltSize]
	ciphertext := blob[1+SaltSize:]

	rowKey, nonce := c.deriveRowMaterial(salt, rowID)
	defer func() {
		clear(rowKey[:])
		clear(nonce[:])
	}()

	aead, err := chacha20poly1305.New(rowKey[:])
	if err != nil {
		return nil, err
	}
	aad := buildAAD(Version, salt, rowID)
	compressed, err := aead.Open(nil, nonce[:], ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}

	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("decompress email: %w", err)
	}
	defer gz.Close()

	limited := io.LimitReader(gz, maxDecompressedBytes+1)
	rawJSON, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read decompressed email: %w", err)
	}
	if len(rawJSON) > maxDecompressedBytes {
		return nil, ErrTooLarge
	}

	var email StoredEmail
	if err := json.Unmarshal(rawJSON, &email); err != nil {
		return nil, fmt.Errorf("unmarshal email: %w", err)
	}
	return &email, nil
}
