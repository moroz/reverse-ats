package triage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func testProfile() config.Profile {
	return config.Profile{
		Summary:              "Senior Go/TS dev",
		TargetTitles:         []string{"Senior Full Stack Engineer"},
		RequireTitleKeywords: []string{"engineer", "developer"},
		ExcludeTitleKeywords: []string{"junior"},
		Location: config.LocationConfig{
			Cities:       []string{"Amsterdam", "Utrecht"},
			AcceptRemote: true,
			AcceptHybrid: true,
			AcceptOnsite: false,
		},
		Salary:            &config.SalaryConfig{MinYearly: 70000, Currency: "EUR"},
		Languages:         &config.LanguageConfig{RejectIfRequired: []string{"dutch"}},
		MaxPostingAgeDays: 45,
	}
}

func testJobs() []map[string]any {
	return []map[string]any{
		{"source": "t", "url": "https://e.x/1", "title": "Senior Full Stack Engineer", "company": "Good Co", "location": "Amsterdam", "remote": "hybrid", "description": "TypeScript, React, Node. English is our working language; Dutch is a plus."},
		{"source": "t", "url": "https://e.x/2", "title": "Junior Developer", "company": "A", "location": "Amsterdam"},
		{"source": "t", "url": "https://e.x/3", "title": "Senior Developer", "company": "B", "location": "Utrecht", "remote": "hybrid", "description": "You speak fluent Dutch and English."},
		{"source": "t", "url": "https://e.x/4", "title": "Senior Engineer", "company": "C", "location": "Berlin, Germany", "remote": "onsite"},
		{"source": "t", "url": "https://e.x/5", "title": "Staff Engineer", "company": "D", "location": "Remote - EU", "salaryMax": 4500.0, "salaryPeriod": "month", "salaryCurrency": "EUR"},
		{"source": "t", "url": "https://e.x/6", "title": "Account Manager", "company": "E", "location": "Amsterdam"},
		{"source": "t", "url": "https://e.x/7", "title": "Backend Engineer", "company": "F", "remote": "remote"},
	}
}

func TestPrefilterRules(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := ingest.IngestMaps(st, testJobs()); err != nil {
		t.Fatal(err)
	}
	p := testProfile()
	now := time.Now().UTC()
	reasons := func(id int64) string {
		j, _ := st.GetJob(id)
		return strings.Join(PrefilterJob(*j, p, now), "; ")
	}
	if r := reasons(1); r != "" {
		t.Fatalf("job 1 should pass, got %q", r)
	}
	if r := reasons(2); !strings.Contains(r, "junior") {
		t.Fatalf("job 2 expected junior fail, got %q", r)
	}
	if r := reasons(3); !strings.Contains(r, "requires dutch") {
		t.Fatalf("job 3 expected dutch fail, got %q", r)
	}
	if r := reasons(4); !strings.Contains(r, "on-site") {
		t.Fatalf("job 4 expected onsite fail, got %q", r)
	}
	if r := reasons(5); !strings.Contains(r, "salary max 54000") {
		t.Fatalf("job 5 expected salary fail, got %q", r)
	}
	if r := reasons(6); !strings.Contains(r, "not a target role") {
		t.Fatalf("job 6 expected target role fail, got %q", r)
	}
	if r := reasons(7); r != "" {
		t.Fatalf("job 7 should pass, got %q", r)
	}

	res, err := RunPrefilter(st, p, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed != 2 || res.Failed != 5 {
		t.Fatalf("unexpected prefilter result: %+v", res)
	}

	// onsiteCities allows local on-site while keeping commute cities hybrid-only
	pLocal := p
	pLocal.Location = config.LocationConfig{
		Cities:       []string{"The Hague", "Rotterdam"},
		OnsiteCities: []string{"The Hague"},
		AcceptRemote: true,
		AcceptHybrid: true,
		AcceptOnsite: false,
	}
	st2, _ := store.OpenMemory()
	defer st2.Close()
	_, _ = ingest.IngestMaps(st2, []map[string]any{
		{"source": "t", "url": "https://e.x/l1", "title": "Senior Engineer", "company": "LocalCo", "location": "Den Haag", "remote": "onsite"},
		{"source": "t", "url": "https://e.x/l2", "title": "Senior Engineer", "company": "RtmOnsite", "location": "Rotterdam", "remote": "onsite"},
		{"source": "t", "url": "https://e.x/l3", "title": "Senior Engineer", "company": "RtmHybrid", "location": "Rotterdam", "remote": "hybrid"},
	})
	j1, _ := st2.GetJob(1)
	j2, _ := st2.GetJob(2)
	j3, _ := st2.GetJob(3)
	if r := PrefilterJob(*j1, pLocal, now); len(r) != 0 {
		t.Fatalf("local onsite should pass, got %v", r)
	}
	if r := strings.Join(PrefilterJob(*j2, pLocal, now), ";"); !strings.Contains(r, "on-site outside local area") {
		t.Fatalf("remote city onsite should fail, got %q", r)
	}
	if r := PrefilterJob(*j3, pLocal, now); len(r) != 0 {
		t.Fatalf("commute hybrid should pass, got %v", r)
	}
}

func TestLanguageDetectionWrittenInDutch(t *testing.T) {
	nl := "Wij zijn op zoek naar een ervaren ontwikkelaar voor ons team in Utrecht. Je werkt aan de backend van het platform en bent verantwoordelijk voor de kwaliteit van onze code. Bij ons krijg je de ruimte om te groeien en met moderne technologie te werken. Je hebt ervaring met TypeScript en kennis van cloud omgevingen. Wat wij bieden is een goed salaris en een leuk team van collega's die met elkaar samenwerken."
	if got := RequiredLanguage(nl, []string{"dutch"}); got != "dutch" {
		t.Fatalf("expected dutch, got %q", got)
	}
	en := "We are looking for an experienced engineer to join the team. Knowledge of Dutch is nice to have."
	if got := RequiredLanguage(en, []string{"dutch"}); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

func TestTriageCommandProviderAndAgentRoundTrip(t *testing.T) {
	tr1, err := ParseTriage("Sure!\n```json\n{\"score\": 88, \"oneLiner\": \"great\"}\n```")
	if err != nil || tr1.Verdict != "apply" || tr1.Score != 88 {
		t.Fatalf("ParseTriage 1: %+v err=%v", tr1, err)
	}
	tr2, err := ParseTriage(`{"score": 140, "verdict": "nope"}`)
	if err != nil || tr2.Score != 100 || tr2.Verdict != "apply" {
		t.Fatalf("ParseTriage 2: %+v err=%v", tr2, err)
	}

	tmp := t.TempDir()
	paths := config.Paths{
		Home:      tmp,
		ConfigDir: filepath.Join(tmp, "config"),
		DataDir:   filepath.Join(tmp, "data"),
		RawDir:    filepath.Join(tmp, "data", "raw"),
		PromptDir: filepath.Join(tmp, "prompts"),
	}
	p := testProfile()

	st, _ := store.OpenMemory()
	defer st.Close()
	_, _ = ingest.IngestMaps(st, testJobs())
	_, _ = RunPrefilter(st, p, false)

	// Fake CLI command using sh: scores 91 if prompt mentions "Senior Full Stack", else 30.
	script := `input=$(cat); if echo "$input" | grep -q "Title: Senior Full Stack"; then echo '{"score":91,"verdict":"apply","oneLiner":"strong match"}'; else echo '{"score":30,"verdict":"skip","oneLiner":"meh"}'; fi`
	res, err := RunTriage(context.Background(), st, paths, p, config.LLMConfig{
		Provider:    "command",
		Command:     []string{"sh", "-c", script},
		Concurrency: 2,
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 2 || res.Failed != 0 {
		t.Fatalf("unexpected RunTriage result: %+v", res)
	}
	j1, _ := st.GetJob(1)
	if j1.Score == nil || *j1.Score != 91 {
		t.Fatalf("expected job 1 score 91, got %v", j1.Score)
	}
	j7, _ := st.GetJob(7)
	if j7.Status != model.StatusSkipped {
		t.Fatalf("expected job 7 auto-skipped, got %s", j7.Status)
	}

	top, err := Shortlist(st, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(paths.DataDir, "shortlist.md")); !os.IsNotExist(err) {
		t.Fatalf("Shortlist must not write data/shortlist.md, got stat err=%v", err)
	}
	if len(top) != 1 || top[0].ID != 1 {
		t.Fatalf("expected 1 shortlisted job, got %+v", top)
	}
	j1After, _ := st.GetJob(1)
	if j1After.Status != model.StatusShortlisted {
		t.Fatalf("expected job 1 shortlisted, got %s", j1After.Status)
	}

	// Agent batch export + import round trip.
	st2, _ := store.OpenMemory()
	defer st2.Close()
	_, _ = ingest.IngestMaps(st2, testJobs())
	_, _ = RunPrefilter(st2, p, false)

	exp, err := ExportBatch(st2, paths, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	if exp.Count != 2 {
		t.Fatalf("expected 2 exported, got %d", exp.Count)
	}
	batchContent, err := os.ReadFile(exp.File)
	if err != nil || !strings.Contains(string(batchContent), `<job_posting id="1">`) {
		t.Fatalf("batch file missing job posting 1: err=%v", err)
	}
	resultsPayload, _ := json.Marshal([]map[string]any{
		{"id": 1, "score": 80, "verdict": "apply", "oneLiner": "ok"},
		{"id": 999, "score": 1},
	})
	if err := os.WriteFile(exp.ResultsFile, resultsPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	imp, err := ImportResults(st2, p, exp.ResultsFile, "agent")
	if err != nil {
		t.Fatal(err)
	}
	if imp.Imported != 1 || len(imp.Errors) != 1 {
		t.Fatalf("unexpected import result: %+v", imp)
	}
}

func TestBuildHarnessExecAndSanitizedEnv(t *testing.T) {
	bin, args, stdin, err := BuildHarnessExec("claude", "", "claude-sonnet-4-5", "hello")
	if err != nil || bin != "claude" || stdin != "hello" {
		t.Fatalf("claude: bin=%q args=%v stdin=%q err=%v", bin, args, stdin, err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--tools ") || !strings.Contains(joined, "--no-session-persistence") || !strings.Contains(joined, "--model claude-sonnet-4-5") {
		t.Fatalf("unexpected claude args: %v", args)
	}

	bin, args, stdin, err = BuildHarnessExec("agy", "", "", "hello-agy")
	if err != nil || bin != "agy" || stdin != "" {
		t.Fatalf("agy: bin=%q args=%v stdin=%q err=%v", bin, args, stdin, err)
	}
	if len(args) < 2 || args[len(args)-2] != "--print" || args[len(args)-1] != "hello-agy" {
		t.Fatalf("expected agy prompt via --print arg, got %v", args)
	}

	bin, args, stdin, err = BuildHarnessExec("codex", "", "o3", "hello-codex")
	if err != nil || bin != "codex" || stdin != "hello-codex" || args[len(args)-1] != "-" {
		t.Fatalf("codex: bin=%q args=%v stdin=%q err=%v", bin, args, stdin, err)
	}

	env := sanitizedChildEnv([]string{
		"PATH=/usr/bin",
		"CLAUDECODE=1",
		"FASTMAIL_API_TOKEN=secret",
		"IMAP_PASSWORD=secret",
		"TURSO_AUTH_TOKEN=secret",
		"JOBHUNT_SECRET_KEY_BASE=secret",
		"HOME=/home/user",
	})
	envStr := strings.Join(env, "\n")
	for _, forbidden := range []string{"CLAUDECODE", "FASTMAIL_", "IMAP_", "TURSO_", "JOBHUNT_SECRET_KEY_BASE"} {
		if strings.Contains(envStr, forbidden) {
			t.Fatalf("sanitizedChildEnv leaked %s: %v", forbidden, env)
		}
	}
	if !strings.Contains(envStr, "PATH=/usr/bin") || !strings.Contains(envStr, "HOME=/home/user") {
		t.Fatalf("sanitizedChildEnv dropped normal env vars: %v", env)
	}
}
