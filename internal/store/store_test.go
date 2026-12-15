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

func TestHideAppliedCompaniesFiltering(t *testing.T) {
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// ActiveCo: 2 active processes (applied + interviewing) + 1 shortlisted opening (using a variant legal suffix).
	active1ID, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/active/1",
		Company: "ActiveCo B.V.",
		Title:   "Senior Backend Engineer",
		Status:  model.StatusApplied,
	})
	if err != nil {
		t.Fatal(err)
	}
	active2ID, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/active/2",
		Company: "ActiveCo",
		Title:   "Staff Platform Engineer",
		Status:  model.StatusInterviewing,
	})
	if err != nil {
		t.Fatal(err)
	}
	activeOpenID, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/active/3",
		Company: "ActiveCo Inc.",
		Title:   "Principal Go Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}

	// PastCo: 1 rejected prior application + 1 shortlisted opening.
	_, _, err = st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/past/1",
		Company: "PastCo",
		Title:   "Backend Engineer",
		Status:  model.StatusRejected,
	})
	if err != nil {
		t.Fatal(err)
	}
	pastOpenID, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/past/2",
		Company: "PastCo Ltd",
		Title:   "Staff Go Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}

	// FreshCo: 1 shortlisted opening, no prior applications.
	freshOpenID, _, err := st.CreateManualJob(CreateManualJobInput{
		URL:     "https://jobs.example.com/fresh/1",
		Company: "FreshCo",
		Title:   "Senior Fullstack Engineer",
		Status:  model.StatusShortlisted,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify ParseHideAppliedModeWithDefault handles valid and invalid inputs safely.
	if mode, ok := ParseHideAppliedModeWithDefault("typo", HideAppliedActive); ok || mode != HideAppliedActive {
		t.Fatalf("ParseHideAppliedModeWithDefault(typo) = (%q, %v), want (%q, false)", mode, ok, HideAppliedActive)
	}
	if mode, ok := ParseHideAppliedModeWithDefault("none", HideAppliedActive); !ok || mode != HideAppliedNone {
		t.Fatalf("ParseHideAppliedModeWithDefault(none) = (%q, %v), want (%q, true)", mode, ok, HideAppliedNone)
	}
	if mode, ok := ParseHideAppliedModeWithDefault("any", HideAppliedActive); !ok || mode != HideAppliedAny {
		t.Fatalf("ParseHideAppliedModeWithDefault(any) = (%q, %v), want (%q, true)", mode, ok, HideAppliedAny)
	}

	// Verify GetCompanyFlags distinguishes Active vs Prior across normalized company names.
	flags, err := st.GetCompanyFlags([]string{"activeco", "pastco", "freshco"})
	if err != nil {
		t.Fatal(err)
	}
	if flags["activeco"].Active != 2 || flags["activeco"].Prior != 2 || flags["activeco"].Open != 1 {
		t.Fatalf("unexpected activeco flags: %+v", flags["activeco"])
	}
	if flags["pastco"].Active != 0 || flags["pastco"].Prior != 1 || flags["pastco"].Open != 1 {
		t.Fatalf("unexpected pastco flags: %+v", flags["pastco"])
	}
	if flags["freshco"].Active != 0 || flags["freshco"].Prior != 0 || flags["freshco"].Open != 1 {
		t.Fatalf("unexpected freshco flags: %+v", flags["freshco"])
	}

	// ListJobsPage on shortlisted tab.
	allRows, allTotal, err := st.ListJobsPage(ListJobsFilter{Tab: model.TabShortlisted, HideApplied: HideAppliedNone})
	if err != nil || allTotal != 3 || len(allRows) != 3 {
		t.Fatalf("HideAppliedNone: got %d (total=%d), err=%v", len(allRows), allTotal, err)
	}
	activeFiltered, activeTotal, err := st.ListJobsPage(ListJobsFilter{Tab: model.TabShortlisted, HideApplied: HideAppliedActive})
	if err != nil || activeTotal != 2 || len(activeFiltered) != 2 {
		t.Fatalf("HideAppliedActive: got %d (total=%d), err=%v", len(activeFiltered), activeTotal, err)
	}
	seenActiveFiltered := map[int64]bool{}
	for _, r := range activeFiltered {
		seenActiveFiltered[r.ID] = true
		if r.ID == activeOpenID {
			t.Fatalf("HideAppliedActive should exclude ActiveCo #%d", activeOpenID)
		}
	}
	if !seenActiveFiltered[pastOpenID] || !seenActiveFiltered[freshOpenID] {
		t.Fatalf("HideAppliedActive should keep PastCo #%d and FreshCo #%d, got %+v", pastOpenID, freshOpenID, seenActiveFiltered)
	}

	anyFiltered, anyTotal, err := st.ListJobsPage(ListJobsFilter{Tab: model.TabShortlisted, HideApplied: HideAppliedAny})
	if err != nil || anyTotal != 1 || len(anyFiltered) != 1 || anyFiltered[0].ID != freshOpenID {
		t.Fatalf("HideAppliedAny: got %+v (total=%d), want only FreshCo #%d, err=%v", anyFiltered, anyTotal, freshOpenID, err)
	}

	// TabAll with HideAppliedActive keeps ActiveCo's applied/interviewing jobs visible while hiding its shortlisted opening.
	allTabFiltered, allTabTotal, err := st.ListJobsPage(ListJobsFilter{Tab: model.TabAll, HideApplied: HideAppliedActive})
	if err != nil || allTabTotal != 5 || len(allTabFiltered) != 5 {
		t.Fatalf("TabAll + HideAppliedActive: got %d (total=%d), want 5, err=%v", len(allTabFiltered), allTabTotal, err)
	}
	seenAllTab := map[int64]bool{}
	for _, r := range allTabFiltered {
		seenAllTab[r.ID] = true
	}
	if seenAllTab[activeOpenID] || !seenAllTab[active1ID] || !seenAllTab[active2ID] {
		t.Fatalf("TabAll + HideAppliedActive should hide only open role #%d and keep active roles #%d/#%d, got %+v", activeOpenID, active1ID, active2ID, seenAllTab)
	}

	// ListNextQueueWithFilter / CountNextQueueWithFilter.
	qNone, err := st.ListNextQueueWithFilter(10, HideAppliedNone)
	if err != nil || len(qNone) != 3 {
		t.Fatalf("queue HideAppliedNone: got %d, err=%v", len(qNone), err)
	}
	qActive, err := st.ListNextQueueWithFilter(10, HideAppliedActive)
	if err != nil || len(qActive) != 2 {
		t.Fatalf("queue HideAppliedActive: got %d, err=%v", len(qActive), err)
	}
	qAny, err := st.ListNextQueueWithFilter(10, HideAppliedAny)
	if err != nil || len(qAny) != 1 || qAny[0].ID != freshOpenID {
		t.Fatalf("queue HideAppliedAny: got %+v, want only FreshCo #%d, err=%v", qAny, freshOpenID, err)
	}
	if totalAny, _, err := st.CountNextQueueWithFilter(HideAppliedAny); err != nil || totalAny != 1 {
		t.Fatalf("CountNextQueueWithFilter(HideAppliedAny) = %d, err=%v; want 1", totalAny, err)
	}
}
