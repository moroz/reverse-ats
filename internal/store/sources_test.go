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

	added, err := st.SaveSources([]model.Source{
		{Type: "ashby", Board: "Acme", Company: "Acme Inc", Enabled: true},
		{Type: "lever", Board: "acme", EU: true, Enabled: true},
	})
	if err != nil || added != 2 {
		t.Fatalf("added %d, err %v", added, err)
	}
	// Saving a known board again updates it, and an empty company does not erase the name.
	added, err = st.SaveSources([]model.Source{{Type: "ashby", Board: "acme", Enabled: true}})
	if err != nil || added != 0 {
		t.Fatalf("added %d, err %v", added, err)
	}
	list, err := st.ListSources()
	if err != nil || len(list) != 2 || list[0].Company != "Acme Inc" || !list[1].EU || !list[0].Enabled {
		t.Fatalf("got %+v, err %v", list, err)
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
