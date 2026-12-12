package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleConfigsLoad(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"profile", "llm", "inbox"} {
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
}

// A missing inbox config is fine, but ignoring a leftover JSONC one would silently
// turn off alias matching.
func TestLoadInboxRejectsLegacyJSONC(t *testing.T) {
	paths := Paths{ConfigDir: t.TempDir()}
	if _, err := LoadInbox(paths); err != nil {
		t.Fatalf("missing inbox config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(paths.ConfigDir, "inbox.jsonc"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInbox(paths); err == nil || !strings.Contains(err.Error(), "inbox.toml") {
		t.Fatalf("got err %v", err)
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
