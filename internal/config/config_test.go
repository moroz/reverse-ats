package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleConfigsLoad(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"profile", "llm", "inbox", "applicant-profile"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "config", name+".example.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".toml"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := Paths{ConfigDir: dir}

	p, err := LoadProfile(paths)
	if err != nil {
		t.Fatal(err)
	}
	if p.Salary == nil || p.Salary.MinYearly != 75000 || p.Salary.RejectIfBelow == nil || !*p.Salary.RejectIfBelow {
		t.Fatalf("got salary %+v", p.Salary)
	}
	if !p.Location.AcceptRemote || len(p.Location.Cities) != 2 || p.Languages == nil || p.CVPath != "config/cv.md" {
		t.Fatalf("got profile %+v", p)
	}
	if p.MaxPostingAgeDays != 45 || p.EffectiveAutoSkipBelow() != 35 {
		t.Fatalf("top-level settings were not read: %+v", p)
	}

	l, err := LoadLLM(paths)
	if err != nil || l.APIKeyEnv != "ANTHROPIC_API_KEY" || l.MaxDescriptionChars != 7000 {
		t.Fatalf("got llm %+v, err %v", l, err)
	}
	in, err := LoadInbox(paths)
	if err != nil || !in.ArchiveHandled || len(in.Mailboxes) != 2 {
		t.Fatalf("got inbox %+v, err %v", in, err)
	}
	ap, err := LoadApplicantProfile(paths)
	if err != nil || ap.FullName == "" || ap.SalaryTierAnnualEur.Mid == 0 || len(ap.Languages) == 0 {
		t.Fatalf("got applicant-profile %+v, err %v", ap, err)
	}
}

func writeConfig(t *testing.T, file, content string) Paths {
	t.Helper()
	paths := Paths{ConfigDir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(paths.ConfigDir, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return paths
}

var loaders = map[string]func(Paths) error{
	"profile":           func(p Paths) error { _, err := LoadProfileOptional(p); return err },
	"inbox":             func(p Paths) error { _, err := LoadInbox(p); return err },
	"llm":               func(p Paths) error { _, err := LoadLLM(p); return err },
	"applicant-profile": func(p Paths) error { _, err := LoadApplicantProfile(p); return err },
}

func TestMissingOptionalConfigs(t *testing.T) {
	for _, name := range []string{"profile", "inbox"} {
		if err := loaders[name](Paths{ConfigDir: t.TempDir()}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Ignoring a leftover JSONC file would silently fall back to defaults.
func TestLegacyJSONCIsRejected(t *testing.T) {
	for name, load := range loaders {
		err := load(writeConfig(t, name+".jsonc", "{}"))
		if err == nil || !strings.Contains(err.Error(), name+".jsonc is no longer read") {
			t.Errorf("%s: got err %v", name, err)
		}
	}
}

func TestBrokenAndMisplacedSettingsAreRejected(t *testing.T) {
	for _, tc := range []struct{ name, content, want string }{
		{"profile", "summary = ", "parse"},
		{"profile", "[location]\nacceptRemote = true\nmaxPostingAgeDays = 10\n", "location.maxPostingAgeDays"},
		{"llm", "providr = \"agent\"\n", "providr"},
		{"inbox", "archiveHanlded = false\n", "archiveHanlded"},
		{"inbox", "[aliases]\nacme-eng = \"Acme\"\naliasDomain = \"example.dev\"\n", "aliasDomain is inside [aliases]"},
		{"applicant-profile", "unknownKey = true\n", "unknownKey"},
	} {
		err := loaders[tc.name](writeConfig(t, tc.name+".toml", tc.content))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %q: got err %v", tc.name, tc.content, err)
		}
	}
}

func TestLoadSecrets(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "secrets.env")
	content := "# comment\nFASTMAIL_API_TOKEN=\"tok-123\"\nIMAP_USER=alice@example.com\n"
	if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JOBHUNT_SECRETS", f)
	t.Setenv("IMAP_USER", "")
	t.Setenv("FASTMAIL_API_TOKEN", "")

	s := LoadSecrets()
	if got := Secret("FASTMAIL_API_TOKEN", s); got != "tok-123" {
		t.Fatalf("got token %q", got)
	}
	if got := Secret("IMAP_USER", s); got != "alice@example.com" {
		t.Fatalf("got user %q", got)
	}
	t.Setenv("IMAP_USER", "override@example.com")
	if got := Secret("IMAP_USER", s); got != "override@example.com" {
		t.Fatalf("env override failed: %q", got)
	}
}

func TestLoadLLMEssayConfigAndFallbacks(t *testing.T) {
	// 1. Full [essay] block with provider switch + dossierPaths.
	paths := writeConfig(t, "llm.toml", `
provider = "openai"
model = "qwen3:14b"
baseUrl = "http://localhost:11434/v1"
concurrency = 2
timeoutMs = 30000

[essay]
provider = "anthropic"
model = "claude-opus-4-6"
apiKeyEnv = "ANTHROPIC_API_KEY"
maxTokens = 8192
dossierPaths = ["../career-dossier.md", "../extra-verified-facts.md"]
`)
	cfg, err := LoadLLM(paths)
	if err != nil {
		t.Fatalf("LoadLLM: %v", err)
	}
	if cfg.Essay == nil || len(cfg.Essay.DossierPaths) != 2 || cfg.Essay.DossierPaths[0] != "../career-dossier.md" {
		t.Fatalf("unexpected essay config: %+v", cfg.Essay)
	}
	if got := cfg.EffectiveEssayModelLabel(); got != "claude-opus-4-6" {
		t.Fatalf("EffectiveEssayModelLabel = %q, want claude-opus-4-6", got)
	}
	eff, maxTok := cfg.EffectiveEssayLLM()
	if eff.Provider != "anthropic" || eff.Model != "claude-opus-4-6" || eff.APIKeyEnv != "ANTHROPIC_API_KEY" || eff.BaseURL != "" || maxTok != 8192 {
		t.Fatalf("unexpected EffectiveEssayLLM on provider switch: cfg=%+v maxTok=%d", eff, maxTok)
	}

	// 2. Partial [essay] block inherits top-level provider/baseUrl/apiKeyEnv.
	paths2 := writeConfig(t, "llm.toml", `
provider = "openai"
model = "gpt-4o-mini"
baseUrl = "https://proxy.example/v1"
apiKeyEnv = "CUSTOM_KEY"

[essay]
model = "gpt-5"
`)
	cfg2, err := LoadLLM(paths2)
	if err != nil {
		t.Fatalf("LoadLLM partial: %v", err)
	}
	eff2, maxTok2 := cfg2.EffectiveEssayLLM()
	if eff2.Provider != "openai" || eff2.Model != "gpt-5" || eff2.BaseURL != "https://proxy.example/v1" || eff2.APIKeyEnv != "CUSTOM_KEY" || maxTok2 != 0 {
		t.Fatalf("unexpected EffectiveEssayLLM partial inheritance: cfg=%+v maxTok=%d", eff2, maxTok2)
	}

	// 3. Omitted [essay] falls back completely to top-level config.
	paths3 := writeConfig(t, "llm.toml", `
provider = "anthropic"
model = "claude-sonnet-4-5"
`)
	cfg3, err := LoadLLM(paths3)
	if err != nil {
		t.Fatalf("LoadLLM without essay: %v", err)
	}
	if cfg3.EffectiveEssayModelLabel() != "" {
		t.Fatalf("expected empty EffectiveEssayModelLabel when [essay] omitted, got %q", cfg3.EffectiveEssayModelLabel())
	}
	eff3, _ := cfg3.EffectiveEssayLLM()
	if eff3.Provider != "anthropic" || eff3.Model != "claude-sonnet-4-5" {
		t.Fatalf("unexpected fallback EffectiveEssayLLM: %+v", eff3)
	}

	// 4. Strict unknown-key check still rejects typos inside [essay].
	pathsBad := writeConfig(t, "llm.toml", `
provider = "anthropic"
[essay]
dossierPath = "../foo.md"
`)
	if _, err := LoadLLM(pathsBad); err == nil || !strings.Contains(err.Error(), "essay.dossierPath") {
		t.Fatalf("expected unknown-key error for essay.dossierPath, got %v", err)
	}
}
