package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/moroz/reverse-ats/internal/ingest"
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
