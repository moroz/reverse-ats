package store

import (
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
