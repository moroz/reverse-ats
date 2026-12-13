package prepare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/riverqueue/river/rivertype"

	"github.com/moroz/reverse-ats/internal/apply"
	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func setupTestWorkspace(t *testing.T, llmBaseURL string) config.Paths {
	t.Helper()
	home := t.TempDir()
	paths := config.Paths{
		Home:        home,
		ConfigDir:   filepath.Join(home, "config"),
		DataDir:     filepath.Join(home, "data"),
		RawDir:      filepath.Join(home, "data", "raw"),
		PromptDir:   filepath.Join(home, "prompts"),
		DBPath:      filepath.Join(home, "data", "jobhunt.db"),
		RiverDBPath: filepath.Join(home, "data", "river.db"),
	}
	if err := os.MkdirAll(paths.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "cv"), 0o755); err != nil {
		t.Fatal(err)
	}

	appProf := `
firstName = "Jane"
lastName = "Doe"
fullName = "Jane Doe"
legalFullName = "Jane M. Doe"
email = "jane@example.dev"
emailDomain = "example.dev"
emailMode = "per-company"
phone = "+31600000000"
city = "The Hague"
country = "Netherlands"
locationDisplay = "The Hague, Netherlands"
timezone = "CET/CEST"
euCitizen = true
authorizedInNL = true
authorizedInEU = true
requiresVisaSponsorship = false
github = "https://github.com/janedoe"
linkedin = "https://linkedin.com/in/janedoe"
noticePeriod = "1 month"
earliestStartDate = "2027-02-01"
salaryFloorEurYear = 90000
salaryMonthlyGrossNlEur = 7500

[salaryTierAnnualEur]
high = 120000
mid = 100000
nl = 95000
`
	if err := os.WriteFile(filepath.Join(paths.ConfigDir, "applicant-profile.toml"), []byte(appProf), 0o644); err != nil {
		t.Fatal(err)
	}

	prof := `
cvNamePrefix = "CV_Jane_Doe"
cvPath = "cv/cv-generic.typ"
`
	if err := os.WriteFile(filepath.Join(paths.ConfigDir, "profile.toml"), []byte(prof), 0o644); err != nil {
		t.Fatal(err)
	}

	llmCfg := `
provider = "openai"
model = "mock-gpt"
baseUrl = "` + llmBaseURL + `"
timeoutMs = 5000
`
	if err := os.WriteFile(filepath.Join(paths.ConfigDir, "llm.toml"), []byte(llmCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	cvText := `= Jane Doe
Senior Go & TypeScript Engineer based in The Hague, Netherlands.
Built distributed SQLite and Go HTTP services.`
	if err := os.WriteFile(filepath.Join(home, "cv", "cv-generic.typ"), []byte(cvText), 0o644); err != nil {
		t.Fatal(err)
	}

	coverText := `Hi team,

I build reliable Go backends and TypeScript web apps. Let's talk.

Best,
Jane`
	if err := os.WriteFile(filepath.Join(home, "cv", "cover-generic.txt"), []byte(coverText), 0o644); err != nil {
		t.Fatal(err)
	}

	return paths
}

func waitForPrepState(t *testing.T, q *Queue, jobID int64, wantStates ...string) *PrepJobStatus {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st, err := q.StatusForJob(context.Background(), jobID)
		if err != nil {
			t.Fatalf("StatusForJob: %v", err)
		}
		if st != nil {
			for _, w := range wantStates {
				if st.State == w {
					return st
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	st, _ := q.StatusForJob(context.Background(), jobID)
	t.Fatalf("timed out waiting for job #%d to reach %v (last status: %+v)", jobID, wantStates, st)
	return nil
}

func TestRiverMigrationsAndDeduplication(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	paths := setupTestWorkspace(t, "http://127.0.0.1:1")
	svc := &Service{Store: st, Paths: paths}

	// 1. First open runs River SQLite migrations cleanly.
	q, err := NewQueue(context.Background(), svc, QueueOptions{RiverDBPath: paths.RiverDBPath})
	if err != nil {
		t.Fatalf("NewQueue first open: %v", err)
	}
	// Do not Start workers yet so jobs remain in `available` state for dedup test.
	r1, err := q.Enqueue(context.Background(), 42)
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}
	if r1.Duplicate || r1.State != string(rivertype.JobStateAvailable) {
		t.Fatalf("unexpected first enqueue result: %+v", r1)
	}
	r2, err := q.Enqueue(context.Background(), 42)
	if err != nil {
		t.Fatalf("second Enqueue: %v", err)
	}
	if !r2.Duplicate || r2.RiverJobID != r1.RiverJobID {
		t.Fatalf("expected deduplicated enqueue matching riverJobId=%d, got %+v", r1.RiverJobID, r2)
	}
	if err := q.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// 2. Reopening the same river.db is idempotent and preserves queued job status.
	q2, err := NewQueue(context.Background(), svc, QueueOptions{RiverDBPath: paths.RiverDBPath})
	if err != nil {
		t.Fatalf("NewQueue reopen: %v", err)
	}
	defer q2.Stop(context.Background())

	got, err := q2.StatusForJob(context.Background(), 42)
	if err != nil || got == nil || got.ID != r1.RiverJobID {
		t.Fatalf("expected persisted River job #%d after reopen, got %+v (err=%v)", r1.RiverJobID, got, err)
	}
}

func TestWorkerPreparesAndPersistsWithSafetyFilters(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var seenSystem, seenUser string
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		for _, m := range req.Messages {
			if m.Role == "system" {
				seenSystem = m.Content
			} else if m.Role == "user" {
				seenUser = m.Content
			}
		}
		// LLM attempts to answer both valid questions AND a consent/PEP field (which Go code must strip).
		draft := map[string]any{
			"salary_ask":   "€120,000 gross/year",
			"email_alias":  "linear@example.dev",
			"cv_variant":   "CV_Jane_Doe_Senior_Go_Engineer_Linear.pdf",
			"cover_letter": "Hi team,\n\nI build reliable Go backends and TypeScript web apps. Let's talk.\n\nBest,\nJane",
			"answers": map[string]any{
				"q_why":     "I build distributed Go HTTP services and appreciate Linear's engineering craft.",
				"q_salary":  "€120,000 gross/year",
				"q_consent": true,
				"q_pep":     "No",
			},
			"manual_fields": []map[string]string{
				{"path": "q_consent", "title": "I agree to the Privacy Policy", "reason": "consent checkbox"},
			},
			"notes": "Anchored at high tier for Linear.",
		}
		content, _ := json.Marshal(draft)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": string(content)}},
			},
		})
	}))
	defer llmSrv.Close()

	paths := setupTestWorkspace(t, llmSrv.URL)

	_, err = ingest.IngestRawJobs(st, []model.RawJob{{
		Source:      "ashby",
		URL:         "https://jobs.ashbyhq.com/linear/d3bc1ced-3ce4-4086-a050-555055dbb1ff",
		Title:       "Senior Go Engineer",
		Company:     "Linear",
		Location:    "Remote (EU)",
		Remote:      "remote",
		Description: "Build fast Go services.",
	}})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetStatus(1, model.StatusShortlisted, "cli", "")

	svc := &Service{
		Store: st,
		Paths: paths,
		FetchFormFunc: func(ctx context.Context, rawURL string) (*apply.FormFetchResult, error) {
			return &apply.FormFetchResult{
				ResolvedURL: rawURL + "/application",
				ATS:         "ashby",
				Schema: &apply.FormSchema{
					ATS:   "ashby",
					URL:   rawURL,
					Title: "Senior Go Engineer",
					Fields: []apply.FormField{
						{Path: "_systemfield_name", Title: "Name", Type: "String", Required: true},
						{Path: "q_github", Title: "GitHub URL", Type: "String", Required: false},
						{Path: "q_why", Title: "Why Linear?", Type: "LongText", Required: true},
						{Path: "q_salary", Title: "Expected salary", Type: "String", Required: true},
						{Path: "q_consent", Title: "I agree to the Privacy Policy", Type: "Boolean", Required: true},
						{Path: "q_pep", Title: "Are you a Politically Exposed Person (PEP)?", Type: "ValueSelect", Required: true, Options: []string{"Yes", "No"}},
					},
				},
			}, nil
		},
	}

	q, err := NewQueue(context.Background(), svc, QueueOptions{
		RiverDBPath:       paths.RiverDBPath,
		FetchPollInterval: 50 * time.Millisecond,
		FetchCooldown:     20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}
	if err := q.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer q.Stop(context.Background())

	enq, err := q.Enqueue(context.Background(), 1)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if enq.Duplicate {
		t.Fatalf("expected non-duplicate initial enqueue")
	}

	doneStatus := waitForPrepState(t, q, 1, string(rivertype.JobStateCompleted))
	if doneStatus.Attempt != 1 || doneStatus.FinalizedAt == nil {
		t.Fatalf("unexpected completed status: %+v", doneStatus)
	}

	// Verify prompt grounding included CV, cover template, and profile.
	if !strings.Contains(seenUser, "Built distributed SQLite and Go HTTP services") ||
		!strings.Contains(seenUser, "I build reliable Go backends") ||
		!strings.Contains(seenSystem, "ZERO FABRICATION") {
		t.Fatalf("prompt missing expected grounded inputs")
	}

	// Verify persisted application record in store.Store.
	app, err := st.GetApplication(1)
	if err != nil || app == nil {
		t.Fatalf("expected persisted application record, got %+v (err=%v)", app, err)
	}
	if app.SalaryAsk == nil || *app.SalaryAsk != "€120,000 gross/year" {
		t.Fatalf("unexpected salary_ask: %v", app.SalaryAsk)
	}
	if app.EmailAlias == nil || *app.EmailAlias != "linear@example.dev" {
		t.Fatalf("unexpected email_alias: %v", app.EmailAlias)
	}
	if app.FormSchemaJSON == nil || !strings.Contains(*app.FormSchemaJSON, "q_why") {
		t.Fatalf("expected form schema persisted")
	}
	var savedAnswers map[string]any
	if app.AnswersJSON == nil || json.Unmarshal([]byte(*app.AnswersJSON), &savedAnswers) != nil {
		t.Fatalf("expected valid answers_json, got %v", app.AnswersJSON)
	}
	if savedAnswers["q_why"] == nil || savedAnswers["q_github"] != "https://github.com/janedoe" {
		t.Fatalf("expected grounded + deterministic answers, got %+v", savedAnswers)
	}
	// Safety invariant: consent and PEP fields MUST be stripped!
	if _, hasConsent := savedAnswers["q_consent"]; hasConsent {
		t.Fatalf("consent field must never be saved in answers: %+v", savedAnswers)
	}
	if _, hasPEP := savedAnswers["q_pep"]; hasPEP {
		t.Fatalf("PEP field must never be saved in answers: %+v", savedAnswers)
	}
	if app.Notes == nil || !strings.Contains(*app.Notes, "Politically Exposed Person") {
		t.Fatalf("expected PEP field recorded in manual fields notes, got %v", app.Notes)
	}

	// Re-prepare after completion should enqueue a brand-new job (not blocked by completed state).
	enq2, err := q.Enqueue(context.Background(), 1)
	if err != nil {
		t.Fatalf("second Enqueue after completion: %v", err)
	}
	if enq2.Duplicate || enq2.RiverJobID == enq.RiverJobID {
		t.Fatalf("expected new River job after previous completed, got %+v vs %+v", enq2, enq)
	}
	waitForPrepState(t, q, 1, string(rivertype.JobStateCompleted))
}

func TestPrepareNoAIAttestationLeavesEssaysBlank(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	paths := setupTestWorkspace(t, "http://127.0.0.1:1")
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{{
		Source:  "ashby",
		URL:     "https://jobs.ashbyhq.com/acme/11111111-1111-1111-1111-111111111111",
		Title:   "Backend Engineer",
		Company: "Acme",
	}})

	svc := &Service{
		Store: st,
		Paths: paths,
		FetchFormFunc: func(ctx context.Context, rawURL string) (*apply.FormFetchResult, error) {
			return &apply.FormFetchResult{
				ResolvedURL: rawURL,
				ATS:         "ashby",
				PageSnippet: "Please write all answers in your own words without AI.",
				Schema: &apply.FormSchema{
					ATS: "ashby",
					Fields: []apply.FormField{
						{Path: "q_github", Title: "GitHub URL", Type: "String", Required: false},
						{Path: "q_essay", Title: "Why do you want to work at Acme?", Type: "LongText", Required: true},
					},
				},
			}, nil
		},
		CompleteFunc: func(ctx context.Context, cfg config.LLMConfig, system, user string) (string, error) {
			// Even if the LLM mistakenly fills q_essay and cover_letter, Go code must strip them.
			return `{"salary_ask":"€100,000 gross/year","answers":{"q_essay":"AI written essay"},"cover_letter":"AI cover letter","notes":"Drafted."}`, nil
		},
	}

	res, err := svc.PrepareJob(context.Background(), 1)
	if err != nil {
		t.Fatalf("PrepareJob: %v", err)
	}
	if !res.NoAIAttestation {
		t.Fatalf("expected NoAIAttestation=true")
	}
	if res.HasCoverLetter {
		t.Fatalf("expected cover letter stripped under no-AI attestation")
	}
	app, _ := st.GetApplication(1)
	var ans map[string]any
	_ = json.Unmarshal([]byte(*app.AnswersJSON), &ans)
	if _, hasEssay := ans["q_essay"]; hasEssay {
		t.Fatalf("expected essay field stripped under no-AI attestation, got %+v", ans)
	}
	if ans["q_github"] != "https://github.com/janedoe" {
		t.Fatalf("expected factual github URL preserved, got %+v", ans)
	}
	if app.Notes == nil || !strings.Contains(*app.Notes, "no-AI") {
		t.Fatalf("expected no-AI warning in notes, got %v", app.Notes)
	}
}

func TestPrepareClosedPostingMarksJobClosed(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	paths := setupTestWorkspace(t, "http://127.0.0.1:1")
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{{
		Source:  "ashby",
		URL:     "https://jobs.ashbyhq.com/acme/dead-posting",
		Title:   "Backend Engineer",
		Company: "Acme",
	}})
	_ = st.SetStatus(1, model.StatusShortlisted, "cli", "")

	llmCalled := false
	svc := &Service{
		Store: st,
		Paths: paths,
		FetchFormFunc: func(ctx context.Context, rawURL string) (*apply.FormFetchResult, error) {
			return &apply.FormFetchResult{
				ResolvedURL:  rawURL + "?error=true",
				ATS:          "ashby",
				Closed:       true,
				ClosedReason: "HTTP 404",
			}, nil
		},
		CompleteFunc: func(ctx context.Context, cfg config.LLMConfig, system, user string) (string, error) {
			llmCalled = true
			return "{}", nil
		},
	}

	res, err := svc.PrepareJob(context.Background(), 1)
	if err != nil {
		t.Fatalf("PrepareJob closed: %v", err)
	}
	if !res.Closed || llmCalled {
		t.Fatalf("expected Closed=true and llmCalled=false, got closed=%v llmCalled=%v", res.Closed, llmCalled)
	}
	job, _ := st.GetJob(1)
	if job.Status != model.StatusClosed {
		t.Fatalf("expected job marked closed, got %s", job.Status)
	}
}

type fastRetryPolicy struct{}

func (fastRetryPolicy) NextRetry(job *rivertype.JobRow) time.Time {
	return time.Now().Add(80 * time.Millisecond)
}

func TestWorkerErrorAndRetryReporting(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	paths := setupTestWorkspace(t, "http://127.0.0.1:1")
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{{
		Source:  "other",
		URL:     "https://acme.example/jobs/1",
		Title:   "Go Engineer",
		Company: "Acme",
	}})

	var attempts atomic.Int32
	svc := &Service{
		Store: st,
		Paths: paths,
		FetchFormFunc: func(ctx context.Context, rawURL string) (*apply.FormFetchResult, error) {
			return &apply.FormFetchResult{ResolvedURL: rawURL, ATS: "other"}, nil
		},
		CompleteFunc: func(ctx context.Context, cfg config.LLMConfig, system, user string) (string, error) {
			if attempts.Add(1) == 1 {
				return "", http.ErrHandlerTimeout
			}
			return `{"salary_ask":"€100,000 gross/year","answers":{"notes":"ok"},"notes":"Succeeded on retry."}`, nil
		},
	}

	q, err := NewQueue(context.Background(), svc, QueueOptions{
		RiverDBPath:       paths.RiverDBPath,
		FetchPollInterval: 40 * time.Millisecond,
		FetchCooldown:     20 * time.Millisecond,
		RetryPolicy:       fastRetryPolicy{},
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}
	if err := q.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer q.Stop(context.Background())

	if _, err := q.Enqueue(context.Background(), 1); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	// Eventually retries and completes on attempt 2, preserving error history from attempt 1.
	stAfter := waitForPrepState(t, q, 1, string(rivertype.JobStateCompleted))
	if stAfter.Attempt != 2 {
		t.Fatalf("expected completion on attempt 2, got %+v", stAfter)
	}
	if !strings.Contains(stAfter.LastError, "timeout") {
		t.Fatalf("expected prior attempt error recorded in LastError, got %+v", stAfter)
	}
}
