package secrets

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func clearKnownEnv(t *testing.T) {
	t.Helper()
	t.Setenv("JOBHUNT_NO_KEYRING", "")
	for _, k := range KnownKeys {
		t.Setenv(k, "")
	}
	for _, k := range aliasKeys {
		t.Setenv(k, "")
	}
}

func TestKeyringSetGetDeleteAndPrecedence(t *testing.T) {
	MockInit()
	clearKnownEnv(t)

	// Unset initially.
	if val, src := Lookup("FASTMAIL_API_TOKEN"); val != "" || src != SourceUnset {
		t.Fatalf("expected unset initially, got (%q, %q)", val, src)
	}

	// Store in OS keyring.
	if err := Set("FASTMAIL_API_TOKEN", "keyring-token-123"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if val, src := Lookup("FASTMAIL_API_TOKEN"); val != "keyring-token-123" || src != SourceKeyring {
		t.Fatalf("expected (keyring-token-123, keyring), got (%q, %q)", val, src)
	}

	// Process env var MUST take precedence over OS keyring (and never overwrite keyring).
	t.Setenv("FASTMAIL_API_TOKEN", "env-token-456")
	if val, src := Lookup("FASTMAIL_API_TOKEN"); val != "env-token-456" || src != SourceEnv {
		t.Fatalf("expected env precedence, got (%q, %q)", val, src)
	}
	// Keyring value remains intact underneath env.
	if kv, ok, err := GetKeyring("FASTMAIL_API_TOKEN"); err != nil || !ok || kv != "keyring-token-123" {
		t.Fatalf("expected keyring value preserved, got (%q, %t, %v)", kv, ok, err)
	}

	// Clear env -> falls back to keyring.
	t.Setenv("FASTMAIL_API_TOKEN", "")
	if val, src := Lookup("FASTMAIL_API_TOKEN"); val != "keyring-token-123" || src != SourceKeyring {
		t.Fatalf("expected keyring fallback, got (%q, %q)", val, src)
	}

	// Delete removes from keyring.
	if err := Delete("FASTMAIL_API_TOKEN"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if val, src := Lookup("FASTMAIL_API_TOKEN"); val != "" || src != SourceUnset {
		t.Fatalf("expected unset after Delete, got (%q, %q)", val, src)
	}
	if err := Delete("FASTMAIL_API_TOKEN"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting absent key, got %v", err)
	}
}

func TestValidationAndEmptyRejection(t *testing.T) {
	MockInit()
	clearKnownEnv(t)

	for _, bad := range []string{"", " ", "123_BAD", "FOO=BAR", "FOO BAR", "../etc"} {
		if err := ValidateKey(bad); err == nil {
			t.Errorf("expected ValidateKey(%q) to fail", bad)
		}
		if err := Set(bad, "val"); err == nil {
			t.Errorf("expected Set(%q) to fail", bad)
		}
	}
	if err := Set("OPENAI_API_KEY", "   "); err == nil {
		t.Fatal("expected empty secret value to be rejected")
	}
}

func TestListStatusNeverLeaksValues(t *testing.T) {
	MockInit()
	clearKnownEnv(t)

	const secretVal1 = "canary-keyring-secret-DO-NOT-PRINT-111"
	const secretVal2 = "canary-env-secret-DO-NOT-PRINT-222"
	const secretVal3 = "canary-custom-secret-DO-NOT-PRINT-333"
	const secretVal4 = "canary-alias-secret-DO-NOT-PRINT-444"

	if err := Set("TURSO_AUTH_TOKEN", secretVal1); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", secretVal2)
	if err := Set("CUSTOM_ESSAY_API_KEY", secretVal3); err != nil {
		t.Fatal(err)
	}
	if err := Set("IMAP_PASS", secretVal4); err != nil {
		t.Fatal(err)
	}

	statuses := ListStatus([]string{"CUSTOM_ESSAY_API_KEY"})
	rawJSON, err := json.Marshal(statuses)
	if err != nil {
		t.Fatal(err)
	}
	out := string(rawJSON)
	for _, canary := range []string{secretVal1, secretVal2, secretVal3, secretVal4} {
		if strings.Contains(out, canary) {
			t.Fatalf("ListStatus leaked secret canary %q in %s", canary, out)
		}
	}

	byKey := make(map[string]Status, len(statuses))
	for _, st := range statuses {
		byKey[st.Key] = st
	}
	if byKey["TURSO_AUTH_TOKEN"].Source != SourceKeyring || !byKey["TURSO_AUTH_TOKEN"].Set {
		t.Fatalf("unexpected TURSO_AUTH_TOKEN status: %+v", byKey["TURSO_AUTH_TOKEN"])
	}
	if byKey["OPENAI_API_KEY"].Source != SourceEnv || !byKey["OPENAI_API_KEY"].Set {
		t.Fatalf("unexpected OPENAI_API_KEY status: %+v", byKey["OPENAI_API_KEY"])
	}
	if byKey["CUSTOM_ESSAY_API_KEY"].Source != SourceKeyring || !byKey["CUSTOM_ESSAY_API_KEY"].Set {
		t.Fatalf("unexpected CUSTOM_ESSAY_API_KEY status: %+v", byKey["CUSTOM_ESSAY_API_KEY"])
	}
	if byKey["IMAP_PASS"].Source != SourceKeyring || !byKey["IMAP_PASS"].Set {
		t.Fatalf("unexpected IMAP_PASS status: %+v", byKey["IMAP_PASS"])
	}
	if byKey["GEMINI_API_KEY"].Source != SourceUnset || byKey["GEMINI_API_KEY"].Set {
		t.Fatalf("unexpected GEMINI_API_KEY status: %+v", byKey["GEMINI_API_KEY"])
	}
}

func TestGenerateAndStoreKey(t *testing.T) {
	MockInit()
	clearKnownEnv(t)

	if err := GenerateAndStoreKey(false); err != nil {
		t.Fatalf("GenerateAndStoreKey: %v", err)
	}
	first, ok, err := GetKeyring("JOBHUNT_SECRET_KEY_BASE")
	if err != nil || !ok {
		t.Fatalf("expected key in keyring, got ok=%t err=%v", ok, err)
	}
	if len(first) != 43 {
		t.Fatalf("expected 43-char base64url 32-byte key, got len=%d", len(first))
	}

	// Refuses accidental overwrite without force=true.
	if err := GenerateAndStoreKey(false); err == nil {
		t.Fatal("expected error when overwriting existing key without force")
	}
	stillFirst, _, _ := GetKeyring("JOBHUNT_SECRET_KEY_BASE")
	if stillFirst != first {
		t.Fatal("existing key changed despite overwrite refusal")
	}

	// Rotates when force=true.
	if err := GenerateAndStoreKey(true); err != nil {
		t.Fatalf("GenerateAndStoreKey(force=true): %v", err)
	}
	second, ok, err := GetKeyring("JOBHUNT_SECRET_KEY_BASE")
	if err != nil || !ok || len(second) != 43 || second == first {
		t.Fatalf("expected rotated distinct 43-char key, ok=%t len=%d same=%t err=%v", ok, len(second), second == first, err)
	}
}

func TestProbeKeyringAndHeadlessErrors(t *testing.T) {
	MockInit()
	clearKnownEnv(t)

	if ok, err := ProbeKeyring(); !ok || err != nil {
		t.Fatalf("expected ProbeKeyring OK with mock, got (%t, %v)", ok, err)
	}

	MockInitWithError(errors.New("no secret service dbus"))
	if ok, err := ProbeKeyring(); ok || err == nil {
		t.Fatalf("expected ProbeKeyring failure, got (%t, %v)", ok, err)
	}
	// Lookup still resolves process env cleanly even when keyring errors!
	t.Setenv("ANTHROPIC_API_KEY", "env-still-works")
	if val, src := Lookup("ANTHROPIC_API_KEY"); val != "env-still-works" || src != SourceEnv {
		t.Fatalf("expected env lookup to work when keyring unavailable, got (%q, %q)", val, src)
	}

	// JOBHUNT_NO_KEYRING disables keyring cleanly.
	MockInit()
	t.Setenv("JOBHUNT_NO_KEYRING", "1")
	if ok, err := ProbeKeyring(); ok || err == nil {
		t.Fatalf("expected ProbeKeyring disabled with JOBHUNT_NO_KEYRING=1, got (%t, %v)", ok, err)
	}
	if err := Set("OPENAI_API_KEY", "nope"); err == nil {
		t.Fatal("expected Set to fail when JOBHUNT_NO_KEYRING=1")
	}
}
