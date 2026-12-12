package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitDoesNotMaskLegacyConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("JOBHUNT_HOME", home)
	t.Setenv("JOBHUNT_DB", filepath.Join(home, "t.db"))
	t.Setenv("JOBHUNT_SECRETS", filepath.Join(home, "secrets.env"))
	t.Setenv("JOBHUNT_TURSO_CONFIG", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")

	dir := filepath.Join(home, "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inbox.jsonc"), []byte(`{"archiveHandled": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdInit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox.toml")); !os.IsNotExist(err) {
		t.Fatalf("init created inbox.toml next to an unconverted inbox.jsonc (err %v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "profile.toml")); err != nil {
		t.Fatalf("init did not create profile.toml: %v", err)
	}
}

func TestInitScriptedHarnessesAndDoctor(t *testing.T) {
	home := filepath.Join(t.TempDir(), "my-search")
	t.Setenv("JOBHUNT_HOME", home)
	t.Setenv("JOBHUNT_DB", filepath.Join(home, "data", "jobhunt.db"))
	t.Setenv("JOBHUNT_SECRETS", filepath.Join(t.TempDir(), "secrets.env"))
	t.Setenv("JOBHUNT_TURSO_CONFIG", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")

	if err := cmdInit("--yes", "--dir", home, "--harness", "agy,claude,codex"); err != nil {
		t.Fatalf("cmdInit scripted failed: %v", err)
	}
	for _, rel := range []string{"AGENTS.md", "CLAUDE.md", "mise.toml", ".gitignore", ".git", filepath.Join(".claude", "settings.json"), filepath.Join(".agents", "rules", "jobhunt.md")} {
		if _, err := os.Stat(filepath.Join(home, rel)); err != nil {
			t.Fatalf("expected %s after scripted init: %v", rel, err)
		}
	}
	if err := cmdDoctor([]string{"--json"}); err != nil {
		t.Fatalf("cmdDoctor failed: %v", err)
	}
}
