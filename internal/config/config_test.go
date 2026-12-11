package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseJSONC(t *testing.T) {
	input := `{ // line comment
		"a": "http://example.com/a, ]", /* block comment */
		"b": [1, 2,],
	}`
	var out struct {
		A string `json:"a"`
		B []int  `json:"b"`
	}
	if err := ParseJSONC([]byte(input), &out); err != nil {
		t.Fatalf("ParseJSONC failed: %v", err)
	}
	if out.A != "http://example.com/a, ]" {
		t.Fatalf("got A=%q", out.A)
	}
	if len(out.B) != 2 || out.B[0] != 1 || out.B[1] != 2 {
		t.Fatalf("got B=%v", out.B)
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
