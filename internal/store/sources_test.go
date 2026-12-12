package store

import (
	"errors"
	"testing"

	"github.com/moroz/reverse-ats/internal/model"
)

func TestSources(t *testing.T) {
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.SaveSources([]model.Source{
		{Type: "ashby", Board: "Acme", Company: "Acme Inc", Enabled: true},
		{Type: "lever", Board: "acme", EU: true, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSources()
	if err != nil || len(list) != 2 || list[0].Company != "Acme Inc" || !list[1].EU || !list[0].Enabled {
		t.Fatalf("got %+v, err %v", list, err)
	}
	list[0].CompanyDomain = "acme.com"
	if err := st.SaveSources(list[:1]); err != nil {
		t.Fatal(err)
	}
	if list, _ = st.ListSources(); len(list) != 2 || list[0].CompanyDomain != "acme.com" {
		t.Fatalf("got %+v", list)
	}

	id := list[0].ID
	if err := st.RecordScrape(id, 12, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordScrape(id, 0, errors.New("404 Not Found")); err != nil {
		t.Fatal(err)
	}
	list, _ = st.ListSources()
	if s := list[0]; s.LastCount == nil || *s.LastCount != 12 || s.LastError == nil || *s.LastError != "404 Not Found" {
		t.Fatalf("a failure must keep the last count: %+v", s)
	}
	if err := st.RecordScrape(id, 5, errors.New("1 linked page(s) failed")); err != nil {
		t.Fatal(err)
	}
	list, _ = st.ListSources()
	if s := list[0]; *s.LastCount != 5 || s.LastError == nil {
		t.Fatalf("a partial result must record both: %+v", s)
	}
	if err := st.RecordScrape(id, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSourceEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	list, _ = st.ListSources()
	if s := list[0]; *s.LastCount != 0 || s.LastError != nil || s.Enabled {
		t.Fatalf("got %+v", s)
	}

	if err := st.DeleteSource(id); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSource(id); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("got %v", err)
	}
}
