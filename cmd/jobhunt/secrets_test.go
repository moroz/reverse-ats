package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/moroz/reverse-ats/internal/mailcrypto"
	"github.com/moroz/reverse-ats/internal/secrets"
)

func TestSecretsCLIFullLifecycleAndNoLeak(t *testing.T) {
	secrets.MockInit()
	t.Setenv("JOBHUNT_HOME", t.TempDir())
	t.Setenv("JOBHUNT_NO_KEYRING", "")
	for _, k := range secrets.KnownKeys {
		t.Setenv(k, "")
	}

	const canaryToken = "fmu1-super-secret-canary-token-XYZ789"
	const canaryEnv = "sk-ant-super-secret-env-canary-ABC123"

	// 1. Passing secret value as positional CLI arg MUST be rejected.
	var out, errBuf bytes.Buffer
	if err := runSecretsCommand([]string{"set", "FASTMAIL_API_TOKEN", canaryToken}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected CLI arg secret value to be rejected")
	}

	// 2. Pipe secret via stdin -> stored in keyring, NEVER echoed.
	out.Reset()
	errBuf.Reset()
	if err := runSecretsCommand([]string{"set", "FASTMAIL_API_TOKEN"}, strings.NewReader("  "+canaryToken+"\n"), &out, &errBuf); err != nil {
		t.Fatalf("secrets set failed: %v", err)
	}
	if strings.Contains(out.String(), canaryToken) || strings.Contains(errBuf.String(), canaryToken) {
		t.Fatalf("secrets set leaked secret value! stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	if got, src := secrets.Lookup("FASTMAIL_API_TOKEN"); got != canaryToken || src != secrets.SourceKeyring {
		t.Fatalf("Lookup after set = (%q, %q)", got, src)
	}

	// 3. generate-key stores valid 32-byte key usable by mailcrypto and NEVER prints it.
	out.Reset()
	errBuf.Reset()
	if err := runSecretsCommand([]string{"generate-key"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("secrets generate-key failed: %v", err)
	}
	genKey, src := secrets.Lookup("JOBHUNT_SECRET_KEY_BASE")
	if src != secrets.SourceKeyring || len(genKey) != 43 {
		t.Fatalf("unexpected generated key len=%d src=%q", len(genKey), src)
	}
	if strings.Contains(out.String(), genKey) || strings.Contains(errBuf.String(), genKey) {
		t.Fatal("secrets generate-key leaked generated key to output!")
	}
	if cipher, err := mailcrypto.FromSecrets(); err != nil || cipher == nil {
		t.Fatalf("mailcrypto.FromSecrets failed with generated keyring key: cipher=%v err=%v", cipher, err)
	}

	// Second generate-key without --force refuses overwrite; with --force succeeds.
	if err := runSecretsCommand([]string{"generate-key"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected generate-key without --force to fail when key already exists")
	}
	out.Reset()
	if err := runSecretsCommand([]string{"init-key", "--force"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("init-key --force failed: %v", err)
	}
	genKey2, _ := secrets.Lookup("JOBHUNT_SECRET_KEY_BASE")
	if genKey2 == genKey || strings.Contains(out.String(), genKey2) {
		t.Fatal("init-key --force did not rotate cleanly or leaked key")
	}

	// 4. status / list (text & JSON) show sources accurately and NEVER print values.
	t.Setenv("ANTHROPIC_API_KEY", canaryEnv)
	out.Reset()
	errBuf.Reset()
	if err := runSecretsCommand([]string{"status"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("secrets status failed: %v", err)
	}
	txt := out.String()
	for _, secret := range []string{canaryToken, canaryEnv, genKey, genKey2} {
		if strings.Contains(txt, secret) {
			t.Fatalf("secrets status text leaked secret %q", secret)
		}
	}
	if !strings.Contains(txt, "FASTMAIL_API_TOKEN") || !strings.Contains(txt, "keyring") || !strings.Contains(txt, "env") {
		t.Fatalf("unexpected secrets status text:\n%s", txt)
	}

	out.Reset()
	if err := runSecretsCommand([]string{"list", "--json"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("secrets list --json failed: %v", err)
	}
	jsonOut := out.String()
	for _, secret := range []string{canaryToken, canaryEnv, genKey, genKey2} {
		if strings.Contains(jsonOut, secret) {
			t.Fatalf("secrets list --json leaked secret %q", secret)
		}
	}
	var payload secretsStatusPayload
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON from secrets list --json: %v", err)
	}
	if !payload.KeyringAvailable || payload.Service != secrets.ServiceName {
		t.Fatalf("unexpected payload header: %+v", payload)
	}

	// 5. delete / unset removes key from keyring cleanly.
	out.Reset()
	if err := runSecretsCommand([]string{"unset", "FASTMAIL_API_TOKEN"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("secrets unset failed: %v", err)
	}
	if got, src := secrets.Lookup("FASTMAIL_API_TOKEN"); got != "" || src != secrets.SourceUnset {
		t.Fatalf("expected FASTMAIL_API_TOKEN unset after delete, got (%q, %q)", got, src)
	}
	if err := runSecretsCommand([]string{"delete", "FASTMAIL_API_TOKEN"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected deleting absent key to return an error")
	}
}
