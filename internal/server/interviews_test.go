package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func TestInterviewAPI(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = ingest.IngestRawJobs(st, []model.RawJob{{Source: "ashby", URL: "https://example.org/a", Company: "Acme", Title: "Frontend Engineer"}, {Source: "ashby", URL: "https://example.org/b", Company: "Acme", Title: "Backend Engineer"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2} {
		if err = st.SetStatus(id, model.StatusApplied, "cli", ""); err != nil {
			t.Fatal(err)
		}
	}
	h := New(st, Options{Host: "127.0.0.1", Port: 4321}).Handler()
	call := func(method, path, data string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:4321/api/interviews"+path, strings.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1:4321")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("POST", "", `{"jobId":42,"start":"2026-07-12T10:00:00Z"}`, 400)
	call("POST", "", `{"jobId":1,"start":"2026-07-12T10:00:00Z","end":"2026-07-12T09:00:00Z"}`, 400)
	call("POST", "", `{"jobId":1,"start":"2026-07-12T10:00:00+02:00"}`, 204)
	// Multiple providers can send confirmations with distinct UIDs for the same slot.
	if _, err := st.DB.Exec(`INSERT INTO interviews(id,job_id,starts_at,ends_at,source,stamp)
 VALUES ('a',1,'2026-07-12T08:00:00Z','2026-07-12T08:30:00Z','invite',''),
 ('b',1,'2026-07-12T08:00:00Z','2026-07-12T08:30:00Z','invite','')`); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Events []store.Interview
		Roles  []store.Interview
	}
	if err = json.Unmarshal([]byte(call("GET", "", "", 200)), &result); err != nil || len(result.Events) != 1 || len(result.Roles) != 2 || result.Events[0].Start != "2026-07-12T08:00:00Z" {
		t.Fatal(result, err)
	}
	if result.Events[0].ID != "a" {
		t.Fatal("expected preferred calendar source")
	}
	path := "/" + result.Events[0].ID
	call("PATCH", path, `{"jobId":2}`, 204)
	events, _ := st.Interviews()
	if len(events) != 1 || events[0].JobID != 2 {
		t.Fatal(events)
	}
	call("PATCH", path, `{"hidden":true}`, 204)
	events, _ = st.Interviews()
	if len(events) != 0 {
		t.Fatal(events)
	}
}
