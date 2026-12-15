package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/moroz/reverse-ats/internal/apply"
	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/mailcrypto"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/prepare"
	"github.com/moroz/reverse-ats/internal/store"
)

func TestServerSecurityAndAPILifecycle(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/clickhouse/1", Title: "Senior Go Engineer", Company: "ClickHouse", Location: "Amsterdam", Remote: "hybrid"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/clickhouse/0", Title: "Staff Engineer", Company: "ClickHouse", Location: "Remote"},
	})
	_ = st.SetStatus(1, model.StatusShortlisted, "cli", "")
	_ = st.SetStatus(2, model.StatusGhosted, "cli", "no reply")

	staticFS := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><html><body>SPA</body></html>")},
		"assets/app.js": {Data: []byte("console.log('ok');")},
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cipher, err := mailcrypto.New("server-test-secret-key-base-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, Options{Host: "127.0.0.1", Port: 4321, CVNamePrefix: "CV_Test", StaticFS: staticFS, Logger: logger, MailCipher: cipher})
	h := srv.Handler()

	// 1. DNS rebinding host guard refuses foreign Host header.
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:4321/api/stats", nil)
	req.Host = "evil.example:4321"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("expected 421 for foreign Host, got %d", rec.Code)
	}

	// 2. Foreign Origin header on mutation is refused with 403.
	req = httptest.NewRequest(http.MethodPatch, "http://127.0.0.1:4321/api/jobs/1/status", strings.NewReader(`{"status":"applied"}`))
	req.Host = "127.0.0.1:4321"
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign Origin, got %d", rec.Code)
	}

	// 3. GET /api/jobs/1 returns ClickHouse detail + prior #2 ghosted company history.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/jobs/1", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs/1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail JobDetailView
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Related.Prior) != 1 || detail.Related.Prior[0].ID != 2 {
		t.Fatalf("expected prior ClickHouse job #2, got %+v", detail.Related)
	}

	// 4. PATCH status + POST note persist and append events.
	req = httptest.NewRequest(http.MethodPatch, "http://127.0.0.1:4321/api/jobs/1/status", strings.NewReader(`{"status":"applied","note":"direct apply"}`))
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4321/api/jobs/1/notes", strings.NewReader(`{"text":"intro call booked"}`))
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST note status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4b. PUT /api/jobs/1/application stores & returns application record with resolved answers.
	req = httptest.NewRequest(http.MethodPut, "http://127.0.0.1:4321/api/jobs/1/application", strings.NewReader(`{"applyUrl":"https://jobs.ashbyhq.com/clickhouse/1/application","atsType":"ashby","emailAlias":"clickhouse@moroz.dev","salaryAsk":"€110,000 gross/yr","answers":{"q1":"Built a Go media gateway"}}`))
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT application status=%d body=%s", rec.Code, rec.Body.String())
	}
	var appDetail JobDetailView
	if err := json.Unmarshal(rec.Body.Bytes(), &appDetail); err != nil {
		t.Fatal(err)
	}
	if appDetail.Application == nil || appDetail.Application.SalaryAsk == nil || *appDetail.Application.SalaryAsk != "€110,000 gross/yr" || len(appDetail.Application.Answers) != 1 {
		t.Fatalf("unexpected application view: %+v", appDetail.Application)
	}

	// 5. POST /api/ingest accepts external JSONL payload cleanly.
	jsonl := `{"source":"proprietary","url":"https://acme.com/jobs/42","title":"Principal Go Engineer","company":"Acme"}` + "\n"
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4321/api/ingest", bytes.NewBufferString(jsonl))
	req.Host = "127.0.0.1:4321"
	req.Header.Set("Content-Type", "application/x-ndjson")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ingest status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5b. Queue ordering & GET /api/next excludes companies with active applications.
	if _, err := st.SetQueue([]int64{3}); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/next", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/next status=%d body=%s", rec.Code, rec.Body.String())
	}
	var nextResp struct {
		Items []JobListView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &nextResp); err != nil {
		t.Fatal(err)
	}
	if len(nextResp.Items) != 1 || nextResp.Items[0].ID != 3 {
		t.Fatalf("expected only Acme (#3) in /api/next after ClickHouse applied, got %+v", nextResp.Items)
	}

	// 6. SPA fallback returns index.html for client routes like /jobs/1 and /pipeline.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/pipeline", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA") {
		t.Fatalf("SPA fallback failed: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 7. Inbox dashboard lists actionable items, decrypts stored emails on demand, & resolves them.
	encBlob, err := cipher.SealEmail("h1", mailcrypto.StoredEmail{
		From:     "recruiter@clickhouse.com",
		FromName: "ClickHouse Recruiting",
		To:       []string{"clickhouse@moroz.dev"},
		Subject:  "PRIVATE-SUBJECT-INVITE Intro call",
		Date:     "2026-12-10T10:00:00Z",
		TextBody: "PRIVATE-BODY-TEXT We would love to schedule an interview!",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.DB.Exec(
		`INSERT INTO inbox_items (message_hash, job_id, company, title, label, confidence, evidence, received_at, archived, action_state, created_at, encrypted_email)
		 VALUES ('h1', 1, 'ClickHouse', 'Senior Go Engineer', 'next_step', 'high', 'schedule an interview', '2026-12-10T10:00:00Z', 0, 'open', '2026-12-10T10:00:00Z', ?),
		        ('h2', 2, 'ClickHouse', 'Staff Engineer', 'received', 'high', 'application received', '2026-12-09T10:00:00Z', 1, 'done', '2026-12-09T10:00:00Z', NULL)`,
		encBlob,
	)
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/inbox", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/inbox status=%d body=%s", rec.Code, rec.Body.String())
	}
	var dash struct {
		Actionable            []InboxItemView `json:"actionable"`
		Handled               []InboxItemView `json:"handled"`
		MailEncryptionEnabled bool            `json:"mailEncryptionEnabled"`
		Counts                map[string]int  `json:"counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatal(err)
	}
	if !dash.MailEncryptionEnabled || len(dash.Actionable) != 1 || !dash.Actionable[0].HasEmail || len(dash.Handled) != 1 || dash.Handled[0].HasEmail || dash.Counts["archived"] != 1 {
		t.Fatalf("unexpected dashboard payload: %+v", dash)
	}

	// GET /api/inbox/1/email decrypts stored email cleanly and never leaks into slog.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/inbox/1/email", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/inbox/1/email status=%d body=%s", rec.Code, rec.Body.String())
	}
	var emailView InboxEmailView
	if err := json.Unmarshal(rec.Body.Bytes(), &emailView); err != nil {
		t.Fatal(err)
	}
	if emailView.Subject != "PRIVATE-SUBJECT-INVITE Intro call" || !strings.Contains(emailView.TextBody, "PRIVATE-BODY-TEXT") {
		t.Fatalf("unexpected decrypted email response: %+v", emailView)
	}
	if strings.Contains(logBuf.String(), "PRIVATE-SUBJECT-INVITE") || strings.Contains(logBuf.String(), "PRIVATE-BODY-TEXT") {
		t.Fatalf("decrypted email leaked into server logs")
	}

	// GET /api/inbox/2/email returns 404 when no blob is stored.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/inbox/2/email", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for item without stored email, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPatch, "http://127.0.0.1:4321/api/inbox/1", strings.NewReader(`{"actionState":"done","jobStatus":"interviewing"}`))
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/inbox/1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	j1, _ := st.GetJob(1)
	if j1.Status != model.StatusInterviewing {
		t.Fatalf("expected job #1 moved to interviewing, got %s", j1.Status)
	}

	// 9. Unknown /api/* route returns 404 JSON error contract.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/does-not-exist", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("expected 404 JSON error for unknown API route, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 10. Static assets receive immutable cache header and slog recorded structured request logs.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/assets/app.js", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("static asset failed: code=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	logs := logBuf.String()
	if !strings.Contains(logs, `"msg":"http request"`) || !strings.Contains(logs, `"path":"/api/jobs/1"`) {
		t.Fatalf("expected structured slog HTTP request log, got: %s", logs)
	}
}

func TestQueueEndpointsAndMetadata(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Seed 4 jobs:
	// #1: Alpha (shortlisted, score 88, ashby URL, has form schema + answers)
	// #2: Beta (shortlisted, score 95, greenhouse URL, no application record yet)
	// #3: Gamma (applied)
	// #4: Gamma (shortlisted, score 92 — excluded by default because Gamma has #3 applied)
	_, err = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/alpha/11111111-1111-1111-1111-111111111111", Title: "Senior Go Engineer", Company: "Alpha", Remote: "remote"},
		{Source: "greenhouse", URL: "https://boards.greenhouse.io/beta/jobs/22222", Title: "Staff Backend Engineer", Company: "Beta", Remote: "hybrid"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/gamma/33333333-3333-3333-3333-333333333333", Title: "Platform Engineer", Company: "Gamma", Remote: "remote"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/gamma/44444444-4444-4444-4444-444444444444", Title: "Principal Systems Engineer", Company: "Gamma", Remote: "remote"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetStatus(1, model.StatusShortlisted, "cli", "")
	_ = st.SetStatus(2, model.StatusShortlisted, "cli", "")
	_ = st.SetStatus(3, model.StatusApplied, "cli", "")
	_ = st.SetStatus(4, model.StatusShortlisted, "cli", "")
	_, _ = st.DB.Exec("UPDATE jobs SET score = 88 WHERE id = 1")
	_, _ = st.DB.Exec("UPDATE jobs SET score = 95 WHERE id = 2")
	_, _ = st.DB.Exec("UPDATE jobs SET score = 92 WHERE id = 4")

	applyURL := "https://jobs.ashbyhq.com/alpha/11111111-1111-1111-1111-111111111111/application"
	atsType := "ashby"
	alias := "alpha@example.dev"
	ask := "€115,000 gross/yr"
	cv := "cv-go.pdf"
	schemaJSON := `{"ats":"ashby","fields":[{"path":"q_why","title":"Why Alpha?","type":"LongText","required":true},{"path":"q_loc","title":"Location","type":"String","required":true}]}`
	if _, err := st.UpsertApplication(1, store.ApplicationPatch{
		ApplyURL:       &applyURL,
		ATSType:        &atsType,
		EmailAlias:     &alias,
		SalaryAsk:      &ask,
		CVVariant:      &cv,
		FormSchemaJSON: &schemaJSON,
		Answers:        map[string]any{"q_why": "Love distributed databases"},
	}); err != nil {
		t.Fatal(err)
	}

	srv := New(st, Options{Host: "127.0.0.1", Port: 4322})
	h := srv.Handler()

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		var rBody *strings.Reader
		if body != "" {
			rBody = strings.NewReader(body)
		} else {
			rBody = strings.NewReader("")
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:4322"+path, rBody)
		req.Host = "127.0.0.1:4322"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Default GET /api/queue orders by score DESC (#2 score 95, then #1 score 88), skipping active company Gamma (#4).
	rec := doReq(http.MethodGet, "/api/queue?limit=50", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qResp struct {
		Items                  []QueueItemView `json:"items"`
		Total                  int             `json:"total"`
		ExplicitCount          int             `json:"explicitCount"`
		ReadyCount             int             `json:"readyCount"`
		StagedCount            int             `json:"stagedCount"`
		SkippedActiveCompanies int             `json:"skippedActiveCompanies"`
		IncludeDuplicates      bool            `json:"includeDuplicates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if qResp.Total != 2 || qResp.ExplicitCount != 0 || qResp.ReadyCount != 1 || qResp.StagedCount != 1 || qResp.SkippedActiveCompanies != 1 || qResp.IncludeDuplicates {
		t.Fatalf("unexpected queue summary: %+v", qResp)
	}
	if len(qResp.Items) != 2 || qResp.Items[0].ID != 2 || qResp.Items[1].ID != 1 {
		t.Fatalf("expected order [2, 1], got %+v", qResp.Items)
	}
	// Beta (#2) should auto-detect greenhouse ATS from URL even without an application record.
	if qResp.Items[0].DetectedATS == nil || *qResp.Items[0].DetectedATS != "greenhouse" || qResp.Items[0].Ready {
		t.Fatalf("unexpected item[0] metadata: %+v", qResp.Items[0])
	}
	// Alpha (#1) should carry application summary with form schema + 1 answer + essay counts + salary ask + email alias + ready=true.
	it1 := qResp.Items[1]
	if !it1.Ready || it1.Application == nil || !it1.Application.HasFormSchema || it1.Application.FormFieldCount != 2 || it1.Application.AnswerCount != 1 {
		t.Fatalf("unexpected item[1] application summary: %+v", it1.Application)
	}
	if it1.Application.EssayCount != 1 || it1.Application.RequiredEssayCount != 1 || it1.Application.UnansweredEssayCount != 0 {
		t.Fatalf("expected essayCount=1 requiredEssayCount=1 unansweredEssayCount=0 on Alpha, got %+v", it1.Application)
	}
	if it1.EffectiveURL == nil || *it1.EffectiveURL != applyURL {
		t.Fatalf("expected effectiveUrl=%q, got %v", applyURL, it1.EffectiveURL)
	}

	// 2. POST /api/queue with top=true pins #1 to Q1.
	rec = doReq(http.MethodPost, "/api/queue", `{"ids":[1],"top":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/queue status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/next?limit=50", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/next status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if qResp.ExplicitCount != 1 || len(qResp.Items) != 2 || qResp.Items[0].ID != 1 || !qResp.Items[0].Explicit || qResp.Items[0].QueueRank == nil || *qResp.Items[0].QueueRank != 1 {
		t.Fatalf("expected #1 pinned at Q1, got %+v", qResp.Items)
	}

	// 3. PUT /api/queue reorders explicit queue to [2, 1].
	rec = doReq(http.MethodPut, "/api/queue", `{"ids":[2,1]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/queue status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/queue?includeDuplicates=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue?includeDuplicates=1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if qResp.Total != 3 || qResp.ExplicitCount != 2 || !qResp.IncludeDuplicates {
		t.Fatalf("unexpected includeDuplicates queue summary: %+v", qResp)
	}
	if len(qResp.Items) != 3 || qResp.Items[0].ID != 2 || qResp.Items[1].ID != 1 || qResp.Items[2].ID != 4 || !qResp.Items[2].ActiveCompany {
		t.Fatalf("unexpected includeDuplicates items: %+v", qResp.Items)
	}

	// 4. GET /api/jobs/1 includes FormFields + QueueRank on detail view.
	rec = doReq(http.MethodGet, "/api/jobs/1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs/1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail JobDetailView
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.QueueRank == nil || *detail.QueueRank != 2 || detail.Application == nil || !detail.Application.HasFormSchema || len(detail.Application.FormFields) != 2 {
		t.Fatalf("expected queueRank=2 and 2 form fields on detail, got rank=%v app=%+v", detail.QueueRank, detail.Application)
	}

	// 5. DELETE /api/queue/2 unpins #2; DELETE /api/queue clears all pins.
	rec = doReq(http.MethodDelete, "/api/queue/2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/queue/2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/stats", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/stats status=%d body=%s", rec.Code, rec.Body.String())
	}
	var statsResp struct {
		QueueCount         int `json:"queueCount"`
		ExplicitQueueCount int `json:"explicitQueueCount"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statsResp); err != nil {
		t.Fatal(err)
	}
	if statsResp.QueueCount != 2 || statsResp.ExplicitQueueCount != 1 {
		t.Fatalf("expected stats queueCount=2 explicitQueueCount=1, got %+v", statsResp)
	}

	rec = doReq(http.MethodDelete, "/api/queue", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/queue status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/stats", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &statsResp); err != nil {
		t.Fatal(err)
	}
	if statsResp.ExplicitQueueCount != 0 {
		t.Fatalf("expected explicitQueueCount=0 after clear, got %d", statsResp.ExplicitQueueCount)
	}
}

func TestServerPrepareJobAPIAndQueueStatus(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/linear/11111111-1111-1111-1111-111111111111", Title: "Senior Go Engineer", Company: "Linear", Location: "Remote", Remote: "remote"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetStatus(1, model.StatusShortlisted, "cli", "")

	home := t.TempDir()
	cfgDir := filepath.Join(home, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "applicant-profile.toml"), []byte(`
fullName = "Jane Doe"
emailDomain = "example.dev"
emailMode = "per-company"
salaryFloorEurYear = 90000
[salaryTierAnnualEur]
high = 120000
mid = 100000
nl = 95000
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "llm.toml"), []byte(`provider = "openai"
model = "mock-model"

[essay]
provider = "anthropic"
model = "claude-opus-4-6"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	paths := config.Paths{
		Home:        home,
		ConfigDir:   cfgDir,
		DataDir:     filepath.Join(home, "data"),
		RiverDBPath: filepath.Join(home, "data", "river.db"),
	}

	releaseWorker := make(chan struct{})
	svc := &prepare.Service{
		Store: st,
		Paths: paths,
		FetchFormFunc: func(ctx context.Context, rawURL string) (*apply.FormFetchResult, error) {
			<-releaseWorker
			return &apply.FormFetchResult{
				ResolvedURL: rawURL + "/application",
				ATS:         "ashby",
				Schema: &apply.FormSchema{
					ATS: "ashby",
					Fields: []apply.FormField{
						{Path: "q_salary", Title: "Expected salary", Type: "String", Required: true},
						{Path: "q_why", Title: "Why Linear?", Type: "LongText", Required: true},
					},
				},
			}, nil
		},
		CompleteFunc: func(ctx context.Context, cfg config.LLMConfig, system, user string) (string, error) {
			if cfg.Model == "claude-opus-4-6" {
				return `{"answers":{"q_why":"Strong Go background."},"notes":"Drafted essay."}`, nil
			}
			return `{"salary_ask":"€120,000 gross/year","email_alias":"linear@example.dev","answers":{"q_salary":"€120,000 gross/year","q_why":"Should be stripped in factual mode"},"notes":"Factual ready."}`, nil
		},
	}

	q, err := prepare.NewQueue(context.Background(), svc, prepare.QueueOptions{
		RiverDBPath:       paths.RiverDBPath,
		FetchPollInterval: 40 * time.Millisecond,
		FetchCooldown:     20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}
	if err := q.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer q.Stop(context.Background())

	srv := New(st, Options{
		Host:      "127.0.0.1",
		Port:      4321,
		Paths:     paths,
		PrepQueue: q,
		StaticFS:  fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
	})
	h := srv.Handler()

	doReq := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:4321"+target, nil)
		req.Host = "127.0.0.1:4321"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 0. GET /api/meta exposes configured essayModel.
	rec := doReq(http.MethodGet, "/api/meta")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/meta status=%d body=%s", rec.Code, rec.Body.String())
	}
	var metaResp struct {
		EssayModel string `json:"essayModel"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metaResp); err != nil {
		t.Fatal(err)
	}
	if metaResp.EssayModel != "claude-opus-4-6" {
		t.Fatalf("expected essayModel=claude-opus-4-6 on /api/meta, got %+v", metaResp)
	}

	// 0b. Invalid prepare mode returns 400.
	rec = doReq(http.MethodPost, "/api/jobs/1/prepare?mode=bogus")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mode, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 1. POST /api/jobs/1/prepare defaults to factual mode (202 Accepted).
	rec = doReq(http.MethodPost, "/api/jobs/1/prepare")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/jobs/1/prepare status=%d body=%s", rec.Code, rec.Body.String())
	}
	var enq1 prepare.EnqueueResult
	if err := json.Unmarshal(rec.Body.Bytes(), &enq1); err != nil {
		t.Fatal(err)
	}
	if enq1.JobID != 1 || enq1.Mode != prepare.ModeFactual || enq1.RiverJobID <= 0 || enq1.Duplicate {
		t.Fatalf("unexpected first enqueue response: %+v", enq1)
	}

	// 2. Second POST while active deduplicates (200 OK, same riverJobId).
	rec = doReq(http.MethodPost, "/api/jobs/1/prepare")
	if rec.Code != http.StatusOK {
		t.Fatalf("second POST /api/jobs/1/prepare status=%d body=%s", rec.Code, rec.Body.String())
	}
	var enq2 prepare.EnqueueResult
	if err := json.Unmarshal(rec.Body.Bytes(), &enq2); err != nil {
		t.Fatal(err)
	}
	if !enq2.Duplicate || enq2.RiverJobID != enq1.RiverJobID {
		t.Fatalf("expected deduplicated enqueue, got %+v vs %+v", enq2, enq1)
	}

	// 3. GET /api/queue reflects active prepJob status.
	rec = doReq(http.MethodGet, "/api/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qResp struct {
		Items []QueueItemView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if len(qResp.Items) != 1 || qResp.Items[0].PrepJob == nil || qResp.Items[0].PrepJob.ID != enq1.RiverJobID || qResp.Items[0].PrepJob.Mode != prepare.ModeFactual {
		t.Fatalf("expected factual prepJob on /api/queue item, got %+v", qResp.Items)
	}

	// 4. Release worker and poll GET /api/jobs/1 until factual prep completes (leaving essay unanswered).
	close(releaseWorker)
	deadline := time.Now().Add(5 * time.Second)
	var finalDetail JobDetailView
	for time.Now().Before(deadline) {
		rec = doReq(http.MethodGet, "/api/jobs/1")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/jobs/1 status=%d body=%s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &finalDetail); err != nil {
			t.Fatal(err)
		}
		if finalDetail.PrepJob != nil && finalDetail.PrepJob.State == "completed" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if finalDetail.PrepJob == nil || finalDetail.PrepJob.State != "completed" {
		t.Fatalf("expected completed factual prepJob on detail, got %+v", finalDetail.PrepJob)
	}
	if finalDetail.Application == nil || finalDetail.Application.SalaryAsk == nil || *finalDetail.Application.SalaryAsk != "€120,000 gross/year" || len(finalDetail.Application.Answers) != 1 {
		t.Fatalf("expected factual answer persisted without essay, got %+v", finalDetail.Application)
	}
	if finalDetail.Application.RequiredEssayCount != 1 || finalDetail.Application.UnansweredEssayCount != 1 {
		t.Fatalf("expected 1 required/unanswered essay after factual prep, got %+v", finalDetail.Application)
	}

	// Verify /api/queue exposes requiredEssayCount=1 and unansweredEssayCount=1.
	rec = doReq(http.MethodGet, "/api/queue")
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if qResp.Items[0].Application == nil || qResp.Items[0].Application.RequiredEssayCount != 1 || qResp.Items[0].Application.UnansweredEssayCount != 1 {
		t.Fatalf("expected queue essay counts (1/1), got %+v", qResp.Items[0].Application)
	}

	// 5. POST /api/jobs/1/prepare?mode=essays enqueues strong-model essay drafting and fills q_why.
	rec = doReq(http.MethodPost, "/api/jobs/1/prepare?mode=essays")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/jobs/1/prepare?mode=essays status=%d body=%s", rec.Code, rec.Body.String())
	}
	var enqEssays prepare.EnqueueResult
	if err := json.Unmarshal(rec.Body.Bytes(), &enqEssays); err != nil {
		t.Fatal(err)
	}
	if enqEssays.Mode != prepare.ModeEssays || enqEssays.RiverJobID == enq1.RiverJobID {
		t.Fatalf("unexpected essays enqueue response: %+v", enqEssays)
	}

	// 5b. JSON body {"mode":"essays"} while essays job is active or completed is accepted cleanly.
	reqBody := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4321/api/jobs/1/prepare", strings.NewReader(`{"mode":"essays"}`))
	reqBody.Host = "127.0.0.1:4321"
	reqBody.Header.Set("Content-Type", "application/json")
	recBody := httptest.NewRecorder()
	h.ServeHTTP(recBody, reqBody)
	if recBody.Code != http.StatusOK && recBody.Code != http.StatusAccepted {
		t.Fatalf("POST JSON body mode=essays status=%d body=%s", recBody.Code, recBody.Body.String())
	}
	var enqBody prepare.EnqueueResult
	if err := json.Unmarshal(recBody.Body.Bytes(), &enqBody); err != nil {
		t.Fatal(err)
	}
	if enqBody.Mode != prepare.ModeEssays {
		t.Fatalf("expected mode=essays from JSON body, got %+v", enqBody)
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec = doReq(http.MethodGet, "/api/jobs/1")
		if err := json.Unmarshal(rec.Body.Bytes(), &finalDetail); err != nil {
			t.Fatal(err)
		}
		if finalDetail.PrepJob != nil && finalDetail.PrepJob.ID == enqBody.RiverJobID && finalDetail.PrepJob.State == "completed" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if finalDetail.PrepJob == nil || finalDetail.PrepJob.ID != enqBody.RiverJobID || finalDetail.PrepJob.State != "completed" || finalDetail.PrepJob.Mode != prepare.ModeEssays {
		t.Fatalf("expected completed essays prepJob, got %+v", finalDetail.PrepJob)
	}
	if len(finalDetail.Application.Answers) != 2 || finalDetail.Application.UnansweredEssayCount != 0 {
		t.Fatalf("expected both factual + essay answers persisted and unansweredEssayCount=0, got %+v", finalDetail.Application)
	}
}

type mockApplier struct {
	cdpURL  string
	profile string
	lastReq *apply.ApplyRequest
	res     *apply.StageResult
	err     error
}

func (m *mockApplier) ApplyJob(_ context.Context, req apply.ApplyRequest) (*apply.StageResult, error) {
	cp := req
	m.lastReq = &cp
	if m.err != nil {
		return nil, m.err
	}
	return m.res, nil
}
func (m *mockApplier) CDPURL() string         { return m.cdpURL }
func (m *mockApplier) BrowserProfile() string { return m.profile }
func (m *mockApplier) Close() error           { return nil }

func TestServerApplyJobEndpointAndMeta(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/linear/abc-123", Title: "Senior Go Engineer", Company: "Linear"},
		{Source: "direct", URL: "https://example.com/placeholder", Title: "Staff Engineer", Company: "NoURLCo"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Clear primary_url on job #2 to test 400 handling when no valid apply URL exists.
	_, err = st.DB.Exec(`UPDATE jobs SET primary_url = '' WHERE id = 2`)
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	cfgDir := filepath.Join(home, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "applicant-profile.toml"), []byte(`
fullName = "Jane Doe"
emailDomain = "example.dev"
emailMode = "per-company"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	mock := &mockApplier{
		cdpURL:  "http://127.0.0.1:9222",
		profile: "/tmp/test-brave-profile",
		res: &apply.StageResult{
			JobID:        1,
			Company:      "Linear",
			Title:        "Senior Go Engineer",
			ATS:          "ashby",
			ApplyURL:     "https://jobs.ashbyhq.com/linear/abc-123",
			CVFileName:   "CV_Test_Senior_Go_Engineer_Linear.pdf",
			FilledCount:  5,
			ManualCount:  1,
			ManualFields: []string{"Privacy policy consent"},
			Fields: []apply.FieldLog{
				{Status: "ok", Field: "email", Value: "linear@example.dev", Raw: "OK email -> linear@example.dev"},
				{Status: "manual", Field: "Privacy policy consent", Raw: "MANUAL Privacy policy consent"},
			},
			CDPURL: "http://127.0.0.1:9222",
		},
	}

	srv := New(st, Options{
		Host:         "127.0.0.1",
		Port:         4325,
		CVNamePrefix: "CV_Test",
		Paths:        config.Paths{Home: home, ConfigDir: cfgDir},
		Applier:      mock,
	})
	h := srv.Handler()

	doReq := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:4325"+target, nil)
		req.Host = "127.0.0.1:4325"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /api/meta exposes applyEnabled, cdpUrl, and browserProfile.
	rec := doReq(http.MethodGet, "/api/meta")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/meta status=%d body=%s", rec.Code, rec.Body.String())
	}
	var meta struct {
		ApplyEnabled   bool   `json:"applyEnabled"`
		CDPURL         string `json:"cdpUrl"`
		BrowserProfile string `json:"browserProfile"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if !meta.ApplyEnabled || meta.CDPURL != "http://127.0.0.1:9222" || meta.BrowserProfile != "/tmp/test-brave-profile" {
		t.Fatalf("unexpected /api/meta apply fields: %+v", meta)
	}

	// 2. POST /api/jobs/1/apply succeeds even without an application record, loading applicant-profile.toml defaults.
	rec = doReq(http.MethodPost, "/api/jobs/1/apply")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/jobs/1/apply status=%d body=%s", rec.Code, rec.Body.String())
	}
	var stageRes apply.StageResult
	if err := json.Unmarshal(rec.Body.Bytes(), &stageRes); err != nil {
		t.Fatal(err)
	}
	if stageRes.JobID != 1 || stageRes.FilledCount != 5 || stageRes.ManualCount != 1 || len(stageRes.ManualFields) != 1 {
		t.Fatalf("unexpected StageResult: %+v", stageRes)
	}
	if mock.lastReq == nil || mock.lastReq.Profile.FullName != "Jane Doe" || mock.lastReq.CVPrefix != "CV_Test" {
		t.Fatalf("expected applicant profile and CVPrefix passed to Applier, got %+v", mock.lastReq)
	}

	// 3. 404 when job does not exist.
	rec = doReq(http.MethodPost, "/api/jobs/999/apply")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing job, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. 400 when job has no valid apply URL.
	rec = doReq(http.MethodPost, "/api/jobs/2/apply")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing apply URL, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. 400 for non-numeric job ID.
	rec = doReq(http.MethodPost, "/api/jobs/abc/apply")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid id, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Propagates applier error as 500 JSON error.
	mock.err = errors.New("brave CDP unreachable")
	rec = doReq(http.MethodPost, "/api/jobs/1/apply")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "brave CDP unreachable") {
		t.Fatalf("expected 500 with applier error, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 7. Server without Applier returns 503 and applyEnabled=false in /api/meta.
	srvDisabled := New(st, Options{Host: "127.0.0.1", Port: 4326})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4326/api/jobs/1/apply", nil)
	req.Host = "127.0.0.1:4326"
	rec = httptest.NewRecorder()
	srvDisabled.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when applier disabled, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4326/api/meta", nil)
	req.Host = "127.0.0.1:4326"
	rec = httptest.NewRecorder()
	srvDisabled.Handler().ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ApplyEnabled || meta.CDPURL != "" || meta.BrowserProfile != "" {
		t.Fatalf("expected applyEnabled=false when applier nil, got %+v", meta)
	}
}

func TestServerJobCVPathEndpoint(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/linear/1", Title: "Senior Go Engineer", Company: "Linear"},
	}); err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	cvDir := filepath.Join(tmp, "cv")
	dataDir := filepath.Join(tmp, "data")
	cfgDir := filepath.Join(tmp, "config")
	for _, d := range []string{cvDir, dataDir, cfgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cvDir, "cv-generic.pdf"), []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := New(st, Options{
		Host:         "127.0.0.1",
		Port:         4327,
		CVNamePrefix: "CV_Jane_Doe",
		Paths: config.Paths{
			Home:      tmp,
			DataDir:   dataDir,
			ConfigDir: cfgDir,
		},
	})

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4327/api/jobs/1/cv-path", nil)
	req.Host = "127.0.0.1:4327"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/jobs/1/cv-path status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Path     string `json:"path"`
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got.Path) {
		t.Fatalf("expected absolute path, got %q", got.Path)
	}
	if got.Filename != "CV_Jane_Doe_Senior_Go_Engineer_Linear.pdf" {
		t.Fatalf("unexpected filename %q", got.Filename)
	}
	if _, err := os.Stat(got.Path); err != nil {
		t.Fatalf("expected materialized CV file at %q: %v", got.Path, err)
	}
}

func TestServerCoverLetterPDFEndpointsAndPrepareMode(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/acme/1", Title: "Senior Go Engineer", Company: "Acme Corp"},
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.SetStatus(1, model.StatusShortlisted, "cli", "")

	tmp := t.TempDir()
	cvDir := filepath.Join(tmp, "cv")
	dataDir := filepath.Join(tmp, "data")
	cfgDir := filepath.Join(tmp, "config")
	for _, d := range []string{cvDir, dataDir, cfgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "applicant-profile.toml"), []byte(`
fullName = "Jane Doe"
email = "jane@example.dev"
emailDomain = "example.dev"
emailMode = "per-company"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	paths := config.Paths{
		Home:        tmp,
		DataDir:     dataDir,
		ConfigDir:   cfgDir,
		RiverDBPath: filepath.Join(dataDir, "river.db"),
	}
	prepSvc := &prepare.Service{Store: st, Paths: paths}
	prepQ, err := prepare.NewQueue(context.Background(), prepSvc, prepare.QueueOptions{RiverDBPath: paths.RiverDBPath})
	if err != nil {
		t.Fatal(err)
	}
	defer prepQ.Stop(context.Background())

	srv := New(st, Options{
		Host:         "127.0.0.1",
		Port:         4328,
		CVNamePrefix: "CV_Jane_Doe",
		Paths:        paths,
		PrepQueue:    prepQ,
	})
	h := srv.Handler()

	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		var rdr *strings.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		} else {
			rdr = strings.NewReader("")
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:4328"+target, rdr)
		req.Host = "127.0.0.1:4328"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Before any cover letter source exists, POST & GET return 404.
	if rec := doReq(http.MethodPost, "/api/jobs/1/cover-letter-pdf", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 without cover letter source, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/jobs/1/cover-letter-pdf", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on GET without cover letter source, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Create per-company cv/cover-acmecorp.pdf + application row -> hasCoverLetterPdfSource is true in detail & queue.
	pdfFixture := []byte("%PDF-1.4\n%acme-cover-fixture\n")
	if err := os.WriteFile(filepath.Join(cvDir, "cover-acmecorp.pdf"), pdfFixture, 0o644); err != nil {
		t.Fatal(err)
	}
	ats := "ashby"
	if _, err := st.UpsertApplication(1, store.ApplicationPatch{ATSType: &ats}); err != nil {
		t.Fatal(err)
	}

	rec := doReq(http.MethodGet, "/api/jobs/1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs/1 status=%d", rec.Code)
	}
	var detail JobDetailView
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Application == nil || !detail.Application.HasCoverLetterPDFSource {
		t.Fatalf("expected hasCoverLetterPdfSource=true on detail, got %+v", detail.Application)
	}

	rec = doReq(http.MethodGet, "/api/queue", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue status=%d", rec.Code)
	}
	var qResp struct {
		Items []QueueItemView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if len(qResp.Items) != 1 || qResp.Items[0].Application == nil || !qResp.Items[0].Application.HasCoverLetterPDFSource {
		t.Fatalf("expected hasCoverLetterPdfSource=true in /api/queue, got %+v", qResp.Items)
	}

	// 3. POST /api/jobs/1/cover-letter-pdf materializes and returns path, filename, source.
	rec = doReq(http.MethodPost, "/api/jobs/1/cover-letter-pdf", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/jobs/1/cover-letter-pdf status=%d body=%s", rec.Code, rec.Body.String())
	}
	var clResp struct {
		Path     string `json:"path"`
		Filename string `json:"filename"`
		Source   string `json:"source"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clResp); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(clResp.Path) || clResp.Filename != "Cover_Letter_Jane_Doe_Senior_Go_Engineer_Acme_Corp.pdf" || clResp.Source != "cv-pdf" {
		t.Fatalf("unexpected POST cover-letter-pdf response: %+v", clResp)
	}

	// 4. GET /api/jobs/1/cover-letter-pdf serves inline PDF bytes.
	rec = doReq(http.MethodGet, "/api/jobs/1/cover-letter-pdf", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs/1/cover-letter-pdf status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/pdf") {
		t.Fatalf("expected application/pdf Content-Type, got %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "inline;") || !strings.Contains(cd, clResp.Filename) {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	if !bytes.Equal(rec.Body.Bytes(), pdfFixture) {
		t.Fatalf("PDF body mismatch: got %q", rec.Body.String())
	}

	// 5. POST /api/jobs/1/prepare accepts mode: "cover_letter".
	rec = doReq(http.MethodPost, "/api/jobs/1/prepare", `{"mode":"cover_letter"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/jobs/1/prepare cover_letter status=%d body=%s", rec.Code, rec.Body.String())
	}
	var enq prepare.EnqueueResult
	if err := json.Unmarshal(rec.Body.Bytes(), &enq); err != nil {
		t.Fatal(err)
	}
	if enq.Mode != prepare.ModeCoverLetter || enq.PrepJob == nil || enq.PrepJob.Mode != prepare.ModeCoverLetter {
		t.Fatalf("expected enqueued cover_letter mode, got %+v", enq)
	}
}

func TestHideAppliedCompaniesAPI(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// ActiveCo: 2 active processes + 1 shortlisted opening (score 96).
	// PastCo: 1 rejected application + 1 shortlisted opening (score 90).
	// FreshCo: 1 shortlisted opening (score 84).
	_, err = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/activeco/1", Title: "Senior Go Engineer", Company: "ActiveCo"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/activeco/2", Title: "Staff Backend Engineer", Company: "ActiveCo"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/activeco/3", Title: "Principal Systems Engineer", Company: "ActiveCo"},
		{Source: "greenhouse", URL: "https://boards.greenhouse.io/pastco/jobs/1", Title: "Backend Engineer", Company: "PastCo"},
		{Source: "greenhouse", URL: "https://boards.greenhouse.io/pastco/jobs/2", Title: "Staff Go Engineer", Company: "PastCo"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/freshco/1", Title: "Senior Fullstack Engineer", Company: "FreshCo"},
	})
	if err != nil {
		t.Fatal(err)
	}
	setStatus := func(id int64, status model.Status) {
		t.Helper()
		if err := st.SetStatus(id, status, "cli", ""); err != nil {
			t.Fatalf("SetStatus(%d, %s): %v", id, status, err)
		}
	}
	setScore := func(id int64, score int) {
		t.Helper()
		if _, err := st.DB.Exec("UPDATE jobs SET score = ? WHERE id = ?", score, id); err != nil {
			t.Fatalf("set score(%d, %d): %v", id, score, err)
		}
	}
	setStatus(1, model.StatusApplied)
	setStatus(2, model.StatusInterviewing)
	setStatus(3, model.StatusShortlisted)
	setStatus(4, model.StatusRejected)
	setStatus(5, model.StatusShortlisted)
	setStatus(6, model.StatusShortlisted)
	setScore(3, 96)
	setScore(5, 90)
	setScore(6, 84)
	if _, err := st.SetQueue([]int64{5}); err != nil {
		t.Fatalf("SetQueue([5]): %v", err)
	}

	srv := New(st, Options{Host: "127.0.0.1", Port: 4325})
	h := srv.Handler()

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4325"+path, nil)
		req.Host = "127.0.0.1:4325"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	type jobsResp struct {
		Items              []JobListView `json:"items"`
		Total              int           `json:"total"`
		HideApplied        string        `json:"hideApplied"`
		HiddenCompanyCount int           `json:"hiddenCompanyCount"`
	}

	// 1. Default /api/jobs?tab=shortlisted returns all 3 and exposes activeApplications=2 on ActiveCo (#3).
	rec := get("/api/jobs?tab=shortlisted")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs status=%d body=%s", rec.Code, rec.Body.String())
	}
	var jAll jobsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &jAll); err != nil {
		t.Fatal(err)
	}
	if jAll.Total != 3 || len(jAll.Items) != 3 || jAll.HideApplied != "none" || jAll.HiddenCompanyCount != 0 {
		t.Fatalf("unexpected default /api/jobs response: %+v", jAll)
	}
	if jAll.Items[0].ID != 3 || jAll.Items[0].ActiveApplications != 2 || jAll.Items[0].PriorApplications != 2 {
		t.Fatalf("expected ActiveCo #3 with activeApplications=2 priorApplications=2, got %+v", jAll.Items[0])
	}

	// 2. /api/jobs?tab=shortlisted&hideApplied=active hides ActiveCo (#3), keeping PastCo (#5) & FreshCo (#6).
	rec = get("/api/jobs?tab=shortlisted&hideApplied=active")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs?hideApplied=active status=%d body=%s", rec.Code, rec.Body.String())
	}
	var jActive jobsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &jActive); err != nil {
		t.Fatal(err)
	}
	if jActive.Total != 2 || len(jActive.Items) != 2 || jActive.HideApplied != "active" || jActive.HiddenCompanyCount != 1 {
		t.Fatalf("unexpected hideApplied=active response: %+v", jActive)
	}
	if jActive.Items[0].ID != 5 || jActive.Items[1].ID != 6 {
		t.Fatalf("expected [#5, #6], got %+v", jActive.Items)
	}

	// 3. /api/jobs?tab=shortlisted&hideApplied=any hides both ActiveCo (#3) & PastCo (#5).
	rec = get("/api/jobs?tab=shortlisted&hideApplied=any")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs?hideApplied=any status=%d body=%s", rec.Code, rec.Body.String())
	}
	var jAny jobsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &jAny); err != nil {
		t.Fatal(err)
	}
	if jAny.Total != 1 || len(jAny.Items) != 1 || jAny.Items[0].ID != 6 || jAny.HideApplied != "any" || jAny.HiddenCompanyCount != 2 {
		t.Fatalf("unexpected hideApplied=any response: %+v", jAny)
	}

	// 3b. /api/jobs?tab=all&hideApplied=active keeps ActiveCo's applied/interviewing jobs visible while hiding #3.
	rec = get("/api/jobs?tab=all&hideApplied=active")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs?tab=all&hideApplied=active status=%d body=%s", rec.Code, rec.Body.String())
	}
	var jAllTab jobsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &jAllTab); err != nil {
		t.Fatal(err)
	}
	if jAllTab.Total != 5 || jAllTab.HiddenCompanyCount != 1 {
		t.Fatalf("unexpected tab=all hideApplied=active response: %+v", jAllTab)
	}

	// 4. /api/queue supports hideApplied=active (default), hideApplied=any, hideApplied=none,
	// legacy includeDuplicates=1, precedence, and safe fallback on unknown values.
	type queueResp struct {
		Items                   []QueueItemView `json:"items"`
		Total                   int             `json:"total"`
		ExplicitCount           int             `json:"explicitCount"`
		TotalExplicitCount      int             `json:"totalExplicitCount"`
		SkippedActiveCompanies  int             `json:"skippedActiveCompanies"`
		SkippedAppliedCompanies int             `json:"skippedAppliedCompanies"`
		HideApplied             string          `json:"hideApplied"`
		IncludeDuplicates       bool            `json:"includeDuplicates"`
	}
	rec = get("/api/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qDef queueResp
	if err := json.Unmarshal(rec.Body.Bytes(), &qDef); err != nil {
		t.Fatal(err)
	}
	if qDef.Total != 2 || qDef.ExplicitCount != 1 || qDef.TotalExplicitCount != 1 || qDef.HideApplied != "active" || qDef.SkippedActiveCompanies != 1 || qDef.SkippedAppliedCompanies != 1 || qDef.IncludeDuplicates {
		t.Fatalf("unexpected default /api/queue response: %+v", qDef)
	}

	// Pinned PastCo #5 is hidden under hideApplied=any, while totalExplicitCount still reports 1 pin.
	rec = get("/api/queue?hideApplied=any")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue?hideApplied=any status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qAny queueResp
	if err := json.Unmarshal(rec.Body.Bytes(), &qAny); err != nil {
		t.Fatal(err)
	}
	if qAny.Total != 1 || qAny.ExplicitCount != 0 || qAny.TotalExplicitCount != 1 || len(qAny.Items) != 1 || qAny.Items[0].ID != 6 || qAny.HideApplied != "any" || qAny.SkippedAppliedCompanies != 2 || qAny.IncludeDuplicates {
		t.Fatalf("unexpected /api/queue?hideApplied=any response: %+v", qAny)
	}

	rec = get("/api/queue?hideApplied=none")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue?hideApplied=none status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qNone queueResp
	if err := json.Unmarshal(rec.Body.Bytes(), &qNone); err != nil {
		t.Fatal(err)
	}
	if qNone.Total != 3 || len(qNone.Items) != 3 || qNone.HideApplied != "none" || qNone.SkippedAppliedCompanies != 0 || !qNone.IncludeDuplicates {
		t.Fatalf("unexpected /api/queue?hideApplied=none response: %+v", qNone)
	}

	// Legacy includeDuplicates=1 remains backwards-compatible.
	rec = get("/api/queue?includeDuplicates=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue?includeDuplicates=1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qLegacy queueResp
	if err := json.Unmarshal(rec.Body.Bytes(), &qLegacy); err != nil {
		t.Fatal(err)
	}
	if qLegacy.Total != 3 || qLegacy.HideApplied != "none" || !qLegacy.IncludeDuplicates {
		t.Fatalf("unexpected /api/queue?includeDuplicates=1 response: %+v", qLegacy)
	}

	// Explicit hideApplied takes precedence over legacy includeDuplicates=1.
	rec = get("/api/queue?hideApplied=any&includeDuplicates=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue?hideApplied=any&includeDuplicates=1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qPrec queueResp
	if err := json.Unmarshal(rec.Body.Bytes(), &qPrec); err != nil {
		t.Fatal(err)
	}
	if qPrec.Total != 1 || qPrec.HideApplied != "any" || qPrec.IncludeDuplicates {
		t.Fatalf("expected hideApplied=any to take precedence over includeDuplicates=1, got %+v", qPrec)
	}

	// Invalid hideApplied safely falls back to active (never silently turns off duplicate protection).
	rec = get("/api/queue?hideApplied=typo")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/queue?hideApplied=typo status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qTypo queueResp
	if err := json.Unmarshal(rec.Body.Bytes(), &qTypo); err != nil {
		t.Fatal(err)
	}
	if qTypo.Total != 2 || qTypo.HideApplied != "active" || qTypo.IncludeDuplicates {
		t.Fatalf("expected invalid hideApplied to fall back to active, got %+v", qTypo)
	}

	// 5. Dashboard /api/inbox topShortlisted excludes active companies (ActiveCo #3).
	rec = get("/api/inbox")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/inbox status=%d body=%s", rec.Code, rec.Body.String())
	}
	var dashResp struct {
		TopShortlisted []JobListView `json:"topShortlisted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dashResp); err != nil {
		t.Fatal(err)
	}
	if len(dashResp.TopShortlisted) != 2 || dashResp.TopShortlisted[0].ID != 5 || dashResp.TopShortlisted[1].ID != 6 {
		t.Fatalf("expected dashboard topShortlisted to exclude ActiveCo #3, got %+v", dashResp.TopShortlisted)
	}
}
