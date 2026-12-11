package ingest

import (
	"strings"
	"testing"

	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func TestIngestDedupAcrossSources(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	raws := []map[string]any{
		{"source": "linkedin", "url": "https://nl.linkedin.com/jobs/view/senior-dev-4012345678?trk=x", "title": "Sr. Full Stack Engineer (m/f/d)", "company": "Acme B.V.", "location": "Amsterdam, North Holland, Netherlands"},
		{"source": "linkedin", "url": "https://www.linkedin.com/jobs/view/4012345678/?refId=y", "title": "Senior Full-Stack Engineer", "company": "Acme", "location": "Amsterdam"},
		{"source": "greenhouse", "url": "https://boards.greenhouse.io/acme/jobs/9", "externalId": "9", "title": "Senior Fullstack Engineer", "company": "Acme", "location": "Amsterdam", "description": "<p>Long description with TypeScript</p>"},
		{"source": "indeed", "url": "https://nl.indeed.com/viewjob?jk=zz", "title": "Senior Full Stack Engineer - Payments", "company": "ACME BV", "location": "Amsterdam"},
		{"source": "indeed", "url": "https://nl.indeed.com/viewjob?jk=yy", "title": "Junior Data Analyst", "company": "Acme", "location": "Amsterdam"},
		{"source": "x", "url": "not a url", "title": "t", "company": "c"},
	}

	s1, err := IngestMaps(st, raws)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Invalid != 1 {
		t.Fatalf("expected 1 invalid, got %d", s1.Invalid)
	}
	jobs, err := st.ListJobs(store.ListJobsFilter{Tab: model.TabAll, Sort: store.SortNewest, Dir: store.DirAsc, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("expected 3 deduped jobs, got %d", len(jobs))
	}
	j0, err := st.GetJob(1)
	if err != nil || j0 == nil {
		t.Fatalf("GetJob(1): %v", err)
	}
	if j0.PrimaryURL != "https://boards.greenhouse.io/acme/jobs/9" {
		t.Fatalf("expected ATS URL preferred over LinkedIn, got %q", j0.PrimaryURL)
	}
	if j0.Description == nil || !strings.Contains(*j0.Description, "TypeScript") {
		t.Fatalf("expected description with TypeScript, got %v", j0.Description)
	}
	var sightingCount int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM sightings WHERE job_id = ?", j0.ID).Scan(&sightingCount); err != nil {
		t.Fatal(err)
	}
	if sightingCount != 2 {
		t.Fatalf("expected 2 sightings, got %d", sightingCount)
	}
}

func TestDedupPassKeepsMostAdvancedStatus(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = IngestRawJobs(st, []model.RawJob{
		{Source: "a", URL: "https://a.example/1", Title: "Backend Engineer Go", Company: "Foo", Location: "Utrecht"},
		{Source: "b", URL: "https://b.example/1", Title: "Platform Engineer", Company: "Foo", Location: "Utrecht"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE jobs SET title_norm = 'backend engineer go', status = 'applied' WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	merged, err := DedupPass(st)
	if err != nil {
		t.Fatal(err)
	}
	if merged != 1 {
		t.Fatalf("expected 1 merged, got %d", merged)
	}
	j, err := st.GetJob(1)
	if err != nil || j == nil {
		t.Fatal(err)
	}
	if j.Status != model.StatusApplied {
		t.Fatalf("expected applied status after merge, got %s", j.Status)
	}
}

func TestIngestReaderJSONL(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	jsonl := `{"source":"custom","url":"https://acme.com/jobs/1","title":"Senior Go Engineer","company":"Acme"}` + "\n" +
		"not-json\n" +
		`{"source":"custom","url":"https://nofluffjobs.com/pl/job/senior-go-remote","title":"Senior Go Developer","company":"Mirantis"}` + "\n"

	s, err := IngestReader(st, strings.NewReader(jsonl), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	if s.Inserted != 2 || s.Invalid != 1 {
		t.Fatalf("unexpected stats: %+v", s)
	}
	j1, _ := st.GetJob(1)
	if j1.CompanyDomain == nil || *j1.CompanyDomain != "acme.com" {
		t.Fatalf("expected company_domain acme.com, got %v", j1.CompanyDomain)
	}
	j2, _ := st.GetJob(2)
	if j2.CompanyDomain != nil {
		t.Fatalf("expected nil company_domain for job board, got %v", *j2.CompanyDomain)
	}
}
