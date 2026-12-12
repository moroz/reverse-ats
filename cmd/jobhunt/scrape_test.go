package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func TestSourcesCommands(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sources := func(args ...string) {
		t.Helper()
		if err := cmdSources(st, args); err != nil {
			t.Fatalf("sources %v: %v", args, err)
		}
	}
	get := func(key string) model.Source {
		t.Helper()
		known, err := knownSources(st)
		if err != nil {
			t.Fatal(err)
		}
		return known[key]
	}

	sources("add", "lever", "acme", "--eu", "--company", "Acme")
	sources("add", "ashby", "Big Corp")
	sources("add", "careers-page", "https://acme.com/jobs", "--follow-links", "/jobs/", "--max-links", "5")
	sources("disable", "1", "2")

	// Adding or finding a known board again changes nothing that was not asked for.
	sources("add", "lever", "ACME", "--domain", "acme.com")
	if s := get("lever/acme"); !s.EU || s.Company != "Acme" || s.CompanyDomain != "acme.com" || s.Enabled {
		t.Errorf("add: got %+v", s)
	}
	if err := cmdDetectATS(t.Context(), st, []string{"https://jobs.lever.co/acme", "--add"}); err != nil {
		t.Fatal(err)
	}
	if s := get("lever/acme"); !s.EU || s.Enabled {
		t.Errorf("detect-ats: got %+v", s)
	}

	file := filepath.Join(t.TempDir(), "sources.jsonl")
	lines := `{"type":"careers-page","board":"https://acme.com/jobs","company":"Acme"}
		{"type":"ashby","board":"new"}
		{"type":"ashby","board":"NEW","company":"New"}`
	if err := os.WriteFile(file, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	sources("import", file)
	if s := get("careers-page/https://acme.com/jobs"); s.FollowLinks != "/jobs/" || s.MaxLinks != 5 || s.Company != "Acme" || !s.Enabled {
		t.Errorf("import: got %+v", s)
	}
	if s := get("ashby/new"); s.Company != "New" || !s.Enabled {
		t.Errorf("import: got %+v", s)
	}

	for _, args := range [][]string{
		{"remove", "1", "abc"}, {"remove", "1", "999"}, {"enable"}, {"nope"},
		{"add", "ashby", "https://jobs.ashbyhq.com/acme"}, {"add", "careers-page", "acme.com"}, {"add", "monster", "acme"},
	} {
		if err := cmdSources(st, args); err == nil {
			t.Errorf("sources %v: no error", args)
		}
	}
	if get("lever/acme").ID == 0 {
		t.Error("a remove with a bad id still removed the others")
	}
}

func TestScrapeRejectsBadUsage(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, args := range [][]string{{"ashby"}, {"--source", "nope"}, {}} { // the last has no sources to read
		if err := cmdScrape(t.Context(), st, config.Paths{RawDir: t.TempDir()}, args); err == nil {
			t.Errorf("scrape %v: no error", args)
		}
	}
}
