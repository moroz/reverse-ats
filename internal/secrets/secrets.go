package secrets

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/zalando/go-keyring"
)

// ServiceName is the OS keyring service name used by jobhunt.
const ServiceName = "jobhunt"

// ErrNotFound is returned when a secret does not exist in the OS keyring.
var ErrNotFound = keyring.ErrNotFound

// Source indicates where a secret value is resolved from.
type Source string

const (
	SourceEnv     Source = "env"
	SourceKeyring Source = "keyring"
	SourceUnset   Source = "unset"
)

// Status describes the presence and source of a secret key without ever containing its value.
type Status struct {
	Key    string `json:"key"`
	Source Source `json:"source"`
	Set    bool   `json:"set"`
}

// KnownKeys lists the standard secret keys recognized by jobhunt in display order.
var KnownKeys = []string{
	"JOBHUNT_SECRET_KEY_BASE",
	"TURSO_DATABASE_URL",
	"TURSO_AUTH_TOKEN",
	"FASTMAIL_API_TOKEN",
	"IMAP_HOST",
	"IMAP_PORT",
	"IMAP_USER",
	"IMAP_PASSWORD",
	"ANTHROPIC_API_KEY",
	"OPENAI_API_KEY",
	"GEMINI_API_KEY",
}

// aliasKeys are recognized alternate secret names that appear in status output when configured.
var aliasKeys = []string{
	"SECRET_KEY_BASE",
	"JMAP_TOKEN",
	"IMAP_PASS",
	"INBOX_ALIAS_DOMAIN",
	"INBOX_PLUS_ADDRESS",
}

var validKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// MockInit replaces the OS keyring provider with an in-memory mock for headless unit tests.
func MockInit() {
	keyring.MockInit()
}

// MockInitWithError replaces the OS keyring provider with a mock that always returns err.
func MockInitWithError(err error) {
	keyring.MockInitWithError(err)
}

// KeyringDisabled reports whether OS keyring access is explicitly disabled via JOBHUNT_NO_KEYRING.
func KeyringDisabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("JOBHUNT_NO_KEYRING")))
	return v == "1" || v == "true" || v == "yes"
}

// ValidateKey checks that key is a valid environment-style secret identifier.
func ValidateKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("secret key cannot be empty")
	}
	if !validKeyRE.MatchString(key) {
		return fmt.Errorf("invalid secret key %q (use letters, digits, and underscores, e.g. FASTMAIL_API_TOKEN)", key)
	}
	return nil
}

// Set stores a secret value in the OS keyring under ServiceName.
// Secret values are never logged or included in returned errors.
func Set(key, value string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("secret value for %s cannot be empty (use 'jobhunt secrets delete %s' to remove it)", key, key)
	}
	if KeyringDisabled() {
		return errors.New("OS keyring is disabled via JOBHUNT_NO_KEYRING")
	}
	if err := keyring.Set(ServiceName, key, value); err != nil {
		return fmt.Errorf("store %s in OS keyring: %w", key, err)
	}
	return nil
}

// GetKeyring retrieves a secret directly from the OS keyring.
// Returns ("", false, nil) when the key is absent or keyring is disabled.
func GetKeyring(key string) (string, bool, error) {
	if KeyringDisabled() {
		return "", false, nil
	}
	val, err := keyring.Get(ServiceName, key)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	if val == "" {
		return "", false, nil
	}
	return val, true, nil
}

// Delete removes a secret from the OS keyring.
func Delete(key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	if KeyringDisabled() {
		return errors.New("OS keyring is disabled via JOBHUNT_NO_KEYRING")
	}
	if err := keyring.Delete(ServiceName, key); err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return fmt.Errorf("%s: %w", key, ErrNotFound)
		}
		return fmt.Errorf("delete %s from OS keyring: %w", key, err)
	}
	return nil
}

// ProbeKeyring checks whether the OS keyring backend is reachable without writing any data.
func ProbeKeyring() (bool, error) {
	if KeyringDisabled() {
		return false, errors.New("disabled via JOBHUNT_NO_KEYRING")
	}
	_, err := keyring.Get(ServiceName, "__jobhunt_keyring_probe__")
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return true, nil
	}
	return false, err
}

// Lookup resolves a secret in strict precedence order:
//  1. Process environment variable (e.g. mise + age encrypted env vars, CI, shell env)
//  2. OS keyring (zalando/go-keyring, service "jobhunt")
func Lookup(name string) (string, Source) {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v, SourceEnv
	}
	if v, ok, err := GetKeyring(name); err == nil && ok && v != "" {
		return v, SourceKeyring
	}
	return "", SourceUnset
}

// Get returns the resolved secret value for name (env -> OS keyring), or "" if unset.
func Get(name string) string {
	val, _ := Lookup(name)
	return val
}

// ListStatus inspects known secret keys (plus any custom extraKeys such as apiKeyEnv
// from config/llm.toml and any configured alias keys) and returns ONLY key names and
// their source — never values.
func ListStatus(extraKeys []string) []Status {
	var ordered []string
	seen := make(map[string]bool)
	addKey := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		ordered = append(ordered, k)
	}

	for _, k := range KnownKeys {
		addKey(k)
	}
	for _, k := range extraKeys {
		addKey(k)
	}
	for _, k := range aliasKeys {
		if seen[k] {
			continue
		}
		if _, src := Lookup(k); src != SourceUnset {
			addKey(k)
		}
	}

	out := make([]Status, 0, len(ordered))
	for _, k := range ordered {
		_, src := Lookup(k)
		out = append(out, Status{
			Key:    k,
			Source: src,
			Set:    src != SourceUnset,
		})
	}
	return out
}

// GenerateKeyBase creates a cryptographically random 32-byte base64url key (43 chars).
func GenerateKeyBase() (string, error) {
	var raw [32]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		return "", fmt.Errorf("generate random key: %w", err)
	}
	defer clear(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// GenerateAndStoreKey creates a random 32-byte base64url JOBHUNT_SECRET_KEY_BASE
// and writes it directly into the OS keyring without returning or printing the key.
func GenerateAndStoreKey(force bool) error {
	if !force {
		if _, exists, err := GetKeyring("JOBHUNT_SECRET_KEY_BASE"); err == nil && exists {
			return errors.New("JOBHUNT_SECRET_KEY_BASE is already set in OS keyring (pass --force to rotate; warning: rotating breaks decryption of existing encrypted emails)")
		}
	}
	key, err := GenerateKeyBase()
	if err != nil {
		return err
	}
	return Set("JOBHUNT_SECRET_KEY_BASE", key)
}

// IsKnownKey reports whether key is in KnownKeys or aliasKeys.
func IsKnownKey(key string) bool {
	return slices.Contains(KnownKeys, key) || slices.Contains(aliasKeys, key)
}
