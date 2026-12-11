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
	srv := New(st, Options{Host: "127.0.0.1", Port: 4321, CVNamePrefix: "CV_Test", StaticFS: staticFS, Logger: logger})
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

	// 8. Inbox dashboard lists actionable items & resolves them (with optional job status update).
	_, err = st.DB.Exec(
		`INSERT INTO inbox_items (message_hash, job_id, company, title, label, confidence, evidence, received_at, archived, action_state, created_at)
		 VALUES ('h1', 1, 'ClickHouse', 'Senior Go Engineer', 'next_step', 'high', 'schedule an interview', '2026-12-10T10:00:00Z', 0, 'open', '2026-12-10T10:00:00Z'),
		        ('h2', 2, 'ClickHouse', 'Staff Engineer', 'received', 'high', 'application received', '2026-12-09T10:00:00Z', 1, 'done', '2026-12-09T10:00:00Z')`,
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
		Actionable []InboxItemView `json:"actionable"`
		Handled    []InboxItemView `json:"handled"`
		Counts     map[string]int  `json:"counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatal(err)
	}
	if len(dash.Actionable) != 1 || len(dash.Handled) != 1 || dash.Counts["archived"] != 1 {
		t.Fatalf("unexpected dashboard payload: %+v", dash)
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
