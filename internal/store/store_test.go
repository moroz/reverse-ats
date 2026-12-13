package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/moroz/reverse-ats/internal/model"
)

func TestStoreManualJobLifecycleAndCompanyHistory(t *testing.T) {
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	minSal := 90000.0
	maxSal := 110000.0
	id1, merged, err := st.CreateManualJob(CreateManualJobInput{
		URL:            "https://jobs.ashbyhq.com/clickhouse/1?utm_source=test",
		Company:        "ClickHouse",
		Title:          "Senior Go Engineer",
		Location:       "Amsterdam, NL",
		Status:         model.StatusShortlisted,
		SalaryMin:      &minSal,
		SalaryMax:      &maxSal,
		SalaryCurrency: "EUR",
		SalaryPeriod:   "year",
		Description:    "Build distributed databases in Go.",
	})
	if err != nil || merged || id1 != 1 {
		t.Fatalf("CreateManualJob 1: id=%d merged=%v err=%v", id1, merged, err)
	}

	// Re-adding same URL merges cleanly.
	idDup, merged, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.ashbyhq.com/clickhouse/1?ref=foo",
		Company: "ClickHouse",
		Title:   "Senior Go Engineer",
	})
	if err != nil || !merged || idDup != id1 {
		t.Fatalf("expected merge into #%d, got id=%d merged=%v err=%v", id1, idDup, merged, err)
	}

	// Second role at same company, marked ghosted -> appears in prior history.
	id2, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.ashbyhq.com/clickhouse/2",
		Company: "ClickHouse",
		Title:   "Staff Engineer",
		Status:  model.StatusGhosted,
	})
	if err != nil {
		t.Fatal(err)
	}

	prior, open, err := st.GetRelatedCompanyJobs("clickhouse", id1)
	if err != nil {
		t.Fatal(err)
	}
	if len(prior) != 1 || prior[0].ID != id2 || len(open) != 0 {
		t.Fatalf("unexpected related jobs: prior=%+v open=%+v", prior, open)
	}

	// Status change + note.
	if err := st.SetStatus(id1, model.StatusApplied, "you", "sent tailored CV"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddJobNote(id1, "recruiter call Tuesday", "you"); err != nil {
		t.Fatal(err)
	}
	detail, err := st.GetJobDetail(id1)
	if err != nil || detail == nil {
		t.Fatalf("GetJobDetail: %v", err)
	}
	if detail.Status != model.StatusApplied || detail.AppliedAt == nil {
		t.Fatalf("expected applied status with applied_at, got %+v", detail)
	}
	if len(detail.Events) != 3 {
		t.Fatalf("expected 3 events (created, status, note), got %d", len(detail.Events))
	}

	// Bulk update + stats.
	updated, err := st.BulkUpdateStatus([]int64{id1, id2}, model.StatusRejected, "you")
	if err != nil || updated != 2 {
		t.Fatalf("BulkUpdateStatus: updated=%d err=%v", updated, err)
	}
	stats, err := st.GetStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Counts[model.StatusRejected] != 2 || stats.Total != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestOpenReadOnlySQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	rw, err := Open(OpenOptions{LocalPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()

	id, _, err := rw.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/1",
		Company: "Acme",
		Title:   "Backend Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}

	ro, err := Open(OpenOptions{LocalPath: dbPath, ReadOnly: true})
	if err != nil {
		t.Fatalf("Open ReadOnly failed: %v", err)
	}
	defer ro.Close()

	jobs, err := ro.ListNextQueue(5, false)
	if err != nil || len(jobs) != 1 || jobs[0].ID != id {
		t.Fatalf("ListNextQueue via ReadOnly: jobs=%+v err=%v", jobs, err)
	}
	if err := ro.SetStatus(id, model.StatusApplied, "test", ""); err == nil {
		t.Fatalf("expected write to fail on ReadOnly store")
	}
}

func TestIsTursoFileLockedError(t *testing.T) {
	if !isTursoFileLockedError(errors.New("open turso sync db: turso: error: sync engine operation failed: database error: Locking error: Failed locking file '/tmp/turso-sync.db'. File is locked by another process")) {
		t.Fatalf("expected tursogo file lock error to match")
	}
	if isTursoFileLockedError(errors.New("connection refused")) {
		t.Fatalf("unexpected match for non-lock error")
	}
}

func TestQueueHelpersAndBatchApplications(t *testing.T) {
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id1, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.ashbyhq.com/alpha/1",
		Company: "Alpha",
		Title:   "Backend Go Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}
	id2, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://boards.greenhouse.io/beta/jobs/2",
		Company: "Beta",
		Title:   "Staff Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}
	id3, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.ashbyhq.com/gamma/3",
		Company: "Gamma",
		Title:   "Principal Engineer",
		Status:  model.StatusApplied,
	})
	if err != nil {
		t.Fatal(err)
	}
	id4, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.ashbyhq.com/gamma/4",
		Company: "Gamma",
		Title:   "Senior Platform Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = id3

	if _, err := st.SetQueue([]int64{id2}); err != nil {
		t.Fatal(err)
	}

	// CountNextQueue excludes Gamma (#4) because Gamma has an applied job (#3).
	total, explicit, err := st.CountNextQueue(false)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || explicit != 1 {
		t.Fatalf("CountNextQueue(false) = (%d, %d), want (2, 1)", total, explicit)
	}
	totalWithDups, explicitWithDups, err := st.CountNextQueue(true)
	if err != nil {
		t.Fatal(err)
	}
	if totalWithDups != 3 || explicitWithDups != 1 {
		t.Fatalf("CountNextQueue(true) = (%d, %d), want (3, 1)", totalWithDups, explicitWithDups)
	}

	activeCos, err := st.GetActiveApplicationCompanies()
	if err != nil {
		t.Fatal(err)
	}
	if !activeCos["gamma"] || activeCos["alpha"] || activeCos["beta"] {
		t.Fatalf("unexpected active companies: %+v", activeCos)
	}

	stats, err := st.GetStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.QueueCount != 2 || stats.ExplicitQueueCount != 1 {
		t.Fatalf("unexpected stats queue counts: queue=%d explicit=%d", stats.QueueCount, stats.ExplicitQueueCount)
	}

	// Batch fetch applications.
	ats := "greenhouse"
	ask := "€120,000"
	if _, err := st.UpsertApplication(id2, ApplicationPatch{
		ATSType:   &ats,
		SalaryAsk: &ask,
		Answers:   map[string]any{"q1": "Go & Postgres"},
	}); err != nil {
		t.Fatal(err)
	}

	apps, err := st.GetApplicationsByJobIDs([]int64{id1, id2, id4, id2})
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 {
		t.Fatalf("expected 1 application record, got %d", len(apps))
	}
	if apps[id2].ATSType == nil || *apps[id2].ATSType != "greenhouse" || apps[id2].SalaryAsk == nil || *apps[id2].SalaryAsk != "€120,000" {
		t.Fatalf("unexpected batched application record: %+v", apps[id2])
	}
}
