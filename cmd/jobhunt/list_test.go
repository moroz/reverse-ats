package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func TestListJobsPagesPastStoreCap(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const total = 1005
	var b strings.Builder
	for i := range total {
		fmt.Fprintf(&b, `{"source":"test","url":"https://example.com/jobs/%d","title":"Engineer %d","company":"Company %d"}`+"\n", i, i, i)
	}
	if _, err := ingest.IngestReader(st, strings.NewReader(b.String()), "test"); err != nil {
		t.Fatal(err)
	}

	for limit, want := range map[int]int{50: 50, 1002: 1002, 5000: total} {
		rows, err := listJobs(st, store.ListJobsFilter{Sort: store.SortScore, Dir: store.DirDesc}, limit)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[int64]bool{}
		for _, r := range rows {
			seen[r.ID] = true
		}
		if len(rows) != want || len(seen) != want {
			t.Fatalf("limit %d: got %d rows, %d distinct, want %d", limit, len(rows), len(seen), want)
		}
	}
}

func TestListJobsEmptyIsNotNil(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, limit := range []int{0, 50} {
		if rows, err := listJobs(st, store.ListJobsFilter{}, limit); err != nil || rows == nil {
			t.Errorf("limit %d: got %v, err %v", limit, rows, err)
		}
	}
}

func TestListJobsHideAppliedFilter(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	jsonl := strings.Join([]string{
		`{"source":"test","url":"https://example.com/active/1","title":"Senior Go Engineer","company":"ActiveCo"}`,
		`{"source":"test","url":"https://example.com/active/2","title":"Staff Go Engineer","company":"ActiveCo"}`,
		`{"source":"test","url":"https://example.com/past/1","title":"Backend Engineer","company":"PastCo"}`,
		`{"source":"test","url":"https://example.com/past/2","title":"Platform Engineer","company":"PastCo"}`,
		`{"source":"test","url":"https://example.com/fresh/1","title":"Principal Engineer","company":"FreshCo"}`,
	}, "\n") + "\n"
	if _, err := ingest.IngestReader(st, strings.NewReader(jsonl), "test"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     int64
		status model.Status
	}{
		{1, model.StatusApplied},
		{2, model.StatusShortlisted},
		{3, model.StatusRejected},
		{4, model.StatusShortlisted},
		{5, model.StatusShortlisted},
	} {
		if err := st.SetStatus(tc.id, tc.status, "cli", ""); err != nil {
			t.Fatalf("SetStatus(%d, %s): %v", tc.id, tc.status, err)
		}
	}

	activeRows, err := listJobs(st, store.ListJobsFilter{
		Statuses:    []model.Status{model.StatusShortlisted},
		HideApplied: store.HideAppliedActive,
		Sort:        store.SortScore,
		Dir:         store.DirDesc,
	}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(activeRows) != 2 {
		t.Fatalf("HideAppliedActive: got %d rows, want 2", len(activeRows))
	}

	anyRows, err := listJobs(st, store.ListJobsFilter{
		Statuses:    []model.Status{model.StatusShortlisted},
		HideApplied: store.HideAppliedAny,
		Sort:        store.SortScore,
		Dir:         store.DirDesc,
	}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(anyRows) != 1 || anyRows[0].Company != "FreshCo" {
		t.Fatalf("HideAppliedAny: got %+v, want only FreshCo", anyRows)
	}

	// Conflicting CLI flags must return an error.
	if err := cmdList(st, []string{"--hide-active", "--hide-applied"}); err == nil {
		t.Fatal("expected cmdList to reject combining --hide-active and --hide-applied")
	}
	if err := cmdNext(st, []string{"--include-duplicates", "--hide-applied"}); err == nil {
		t.Fatal("expected cmdNext to reject combining --include-duplicates and --hide-applied")
	}
	if err := cmdQueue(st, []string{"list", "--include-duplicates", "--hide-applied"}); err == nil {
		t.Fatal("expected cmdQueue list to reject combining --include-duplicates and --hide-applied")
	}
}

func TestHideAppliedFlagResolvers(t *testing.T) {
	if mode, err := resolveListHideApplied(false, false); err != nil || mode != store.HideAppliedNone {
		t.Fatalf("list(false,false) = (%q, %v)", mode, err)
	}
	if mode, err := resolveListHideApplied(true, false); err != nil || mode != store.HideAppliedActive {
		t.Fatalf("list(true,false) = (%q, %v)", mode, err)
	}
	if mode, err := resolveListHideApplied(false, true); err != nil || mode != store.HideAppliedAny {
		t.Fatalf("list(false,true) = (%q, %v)", mode, err)
	}
	if _, err := resolveListHideApplied(true, true); err == nil {
		t.Fatal("expected error when combining list flags")
	}

	if mode, err := resolveQueueHideApplied(false, false); err != nil || mode != store.HideAppliedActive {
		t.Fatalf("queue(false,false) = (%q, %v)", mode, err)
	}
	if mode, err := resolveQueueHideApplied(true, false); err != nil || mode != store.HideAppliedNone {
		t.Fatalf("queue(true,false) = (%q, %v)", mode, err)
	}
	if mode, err := resolveQueueHideApplied(false, true); err != nil || mode != store.HideAppliedAny {
		t.Fatalf("queue(false,true) = (%q, %v)", mode, err)
	}
	if _, err := resolveQueueHideApplied(true, true); err == nil {
		t.Fatal("expected error when combining queue flags")
	}
}
