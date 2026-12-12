package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/mailcrypto"
	"github.com/moroz/reverse-ats/internal/model"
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

	// 7. GET /api/shortlist.md returns valid markdown.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4321/api/shortlist.md", nil)
	req.Host = "127.0.0.1:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "# Shortlist") {
		t.Fatalf("shortlist.md failed: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 8. Inbox dashboard lists actionable items, decrypts stored emails on demand, & resolves them.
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
