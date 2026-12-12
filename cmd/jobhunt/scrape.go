package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/scrape"
	"github.com/moroz/reverse-ats/internal/store"
)

func cmdScrape(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("scrape", flag.ContinueOnError)
	source := fs.String("source", "all", strings.Join(scrape.Groups, " | ")+", or a source type")
	noIngest := fs.Bool("no-ingest", false, "only write data/raw/*.jsonl")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: jobhunt scrape [--source S] [--no-ingest]")
	}
	res, scrapeErr := scrape.Run(ctx, st, paths, scrape.Options{Source: *source, Out: os.Stderr})
	// Keep what was collected before an error or Ctrl-C.
	if len(res.Files) > 0 {
		if *noIngest {
			for _, f := range res.Files {
				fmt.Println(f)
			}
		} else {
			stats, err := ingest.IngestFiles(st, paths.RawDir, res.Files)
			if err != nil {
				return errors.Join(scrapeErr, err)
			}
			fmt.Printf("ingested: +%d new, %d duplicates merged, %d invalid\n", stats.Inserted, stats.Merged, stats.Invalid)
			for _, e := range stats.Errors[:min(len(stats.Errors), 10)] {
				fmt.Fprintf(os.Stderr, "  ! %s\n", scrape.Printable(e))
			}
		}
	}
	switch {
	case scrapeErr != nil:
		return scrapeErr
	case res.Tried == 0:
		return errors.New("nothing to scrape: add a board with `jobhunt sources add` or `jobhunt detect-ats <careers-url> --add`")
	case res.Failed == res.Tried:
		return fmt.Errorf("all %d source(s) failed", res.Failed)
	case res.Failed > 0:
		fmt.Fprintf(os.Stderr, "%d of %d sources failed (see `jobhunt sources`)\n", res.Failed, res.Tried)
	}
	return nil
}

func cmdDetectATS(ctx context.Context, st *store.Store, args []string) error {
	fs := flag.NewFlagSet("detect-ats", flag.ContinueOnError)
	add := fs.Bool("add", false, "add what is found to the scraped sources")
	company := fs.String("company", "", "company name to use with --add")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: jobhunt detect-ats <careers-url> [--add] [--company NAME] [--json]")
	}
	target := fs.Arg(0)
	found := scrape.DetectBoards(target)
	if len(found) == 0 {
		page, err := new(scrape.Client).FetchText(ctx, target)
		if err != nil {
			return err
		}
		found = scrape.DetectBoards(page)
	}
	for i := range found {
		found[i].Company = *company
	}
	if *asJSON {
		printJSON(found)
	} else {
		for _, s := range found {
			fmt.Printf("%s %s%s\n", s.Type, s.Board, map[bool]string{true: " --eu"}[s.EU])
		}
	}
	if len(found) == 0 {
		fmt.Fprintf(os.Stderr, "No known ATS found. If the page has schema.org job data, try: jobhunt sources add %s %s\n", model.SourceCareersURL, target)
		return nil
	}
	if *add {
		// Boards that are already known keep their settings, and stay off if they were disabled.
		known, err := knownSources(st)
		if err != nil {
			return err
		}
		added := slices.DeleteFunc(slices.Clone(found), func(s model.Source) bool { return known[s.Key()].ID != 0 })
		if err := st.SaveSources(added); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "added %d, already known %d\n", len(added), len(found)-len(added))
	}
	return nil
}

func cmdSources(st *store.Store, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return cmdSourcesList(st, args)
	case "add":
		return cmdSourcesAdd(st, args)
	case "import":
		return cmdSourcesImport(st, args)
	case "enable", "disable", "remove":
		if len(args) == 0 {
			return fmt.Errorf("usage: jobhunt sources %s <id> [<id> ...]", sub)
		}
		return changeSources(st, sub, args)
	}
	return fmt.Errorf("unknown sources subcommand %q (use list, add, import, enable, disable, or remove)", sub)
}

func changeSources(st *store.Store, action string, args []string) error {
	list, err := st.ListSources()
	if err != nil {
		return err
	}
	// Check every ID first, so a typo does not leave the change half done.
	ids := make([]int64, len(args))
	for i, a := range args {
		ids[i], err = strconv.ParseInt(a, 10, 64)
		if err != nil || !slices.ContainsFunc(list, func(s model.Source) bool { return s.ID == ids[i] }) {
			return fmt.Errorf("no source with id %q", a)
		}
	}
	for _, id := range ids {
		if action == "remove" {
			err = st.DeleteSource(id)
		} else {
			err = st.SetSourceEnabled(id, action == "enable")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func knownSources(st *store.Store) (map[string]model.Source, error) {
	list, err := st.ListSources()
	known := make(map[string]model.Source, len(list))
	for _, s := range list {
		known[s.Key()] = s
	}
	return known, err
}

func cmdSourcesList(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("sources list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	sources, err := st.ListSources()
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(sources)
		return nil
	}
	if len(sources) == 0 {
		fmt.Println("No sources yet. Find a company's board with: jobhunt detect-ats <careers-url>")
	}
	for _, s := range sources {
		state := "not scraped yet"
		if s.LastScrapedAt != nil {
			state = (*s.LastScrapedAt)[:min(10, len(*s.LastScrapedAt))]
			if s.LastCount != nil {
				state += fmt.Sprintf("  %d postings", *s.LastCount)
			}
			if s.LastError != nil {
				state += "  ! " + scrape.Printable(*s.LastError)
			}
		}
		if !s.Enabled {
			state = "disabled  " + state
		}
		fmt.Printf("%4d  %-15s  %-28s  %-24s  %s\n", s.ID, s.Type, s.Board, scrape.Printable(s.Company), state)
	}
	return nil
}

func cmdSourcesAdd(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("sources add", flag.ContinueOnError)
	company := fs.String("company", "", "company name")
	eu := fs.Bool("eu", false, "use Lever's EU instance")
	followLinks := fs.String("follow-links", "", "careers pages: regexp for links to read too")
	maxLinks := fs.Int("max-links", 0, "careers pages: most links to follow (default 30)")
	domain := fs.String("domain", "", "company domain, e.g. acme.com")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: jobhunt sources add <type> <board | careers-url> [--company NAME] [--eu] [--follow-links RE] [--max-links N] [--domain D]\ntypes: %s", strings.Join(scrape.Types(), ", "))
	}
	known, err := knownSources(st)
	if err != nil {
		return err
	}
	src := model.Source{Type: fs.Arg(0), Board: fs.Arg(1), Enabled: true}
	old, exists := known[src.Key()]
	if exists {
		src = old // only the flags given change it
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "company":
			src.Company = *company
		case "eu":
			src.EU = *eu
		case "follow-links":
			src.FollowLinks = *followLinks
		case "max-links":
			src.MaxLinks = *maxLinks
		case "domain":
			src.CompanyDomain = *domain
		}
	})
	if err := scrape.CheckSource(src); err != nil {
		return err
	}
	if err := st.SaveSources([]model.Source{src}); err != nil {
		return err
	}
	switch {
	case !exists:
		fmt.Println("added")
	case !src.Enabled:
		fmt.Printf("updated; it is disabled (turn it on with: jobhunt sources enable %d)\n", src.ID)
	default:
		fmt.Println("updated")
	}
	return nil
}

func cmdSourcesImport(st *store.Store, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: jobhunt sources import <file.jsonl | ->")
	}
	in := io.Reader(os.Stdin)
	if args[0] != "-" {
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	known, err := knownSources(st)
	if err != nil {
		return err
	}
	sources, err := readSources(in, known)
	if err != nil {
		return err
	}
	if err := st.SaveSources(sources); err != nil {
		return err
	}
	updated := 0
	for _, s := range sources {
		if s.ID != 0 {
			updated++
		}
	}
	fmt.Printf("added %d, updated %d\n", len(sources)-updated, updated)
	return nil
}

// readSources reads one JSON object per line. A known source keeps the fields a line leaves
// out, and a new one is enabled unless the line says otherwise.
func readSources(in io.Reader, known map[string]model.Source) ([]model.Source, error) {
	var out []model.Source
	index := map[string]int{} // a board listed twice counts once
	sc := bufio.NewScanner(in)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var id model.Source
		if err := json.Unmarshal([]byte(line), &id); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		src, ok := known[id.Key()]
		if i, listed := index[id.Key()]; listed {
			src, ok = out[i], true
		}
		if !ok {
			src.Enabled = true
		}
		rowID := src.ID
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		err := dec.Decode(&src)
		src.ID = rowID // IDs in an exported file belong to another database
		if err == nil {
			err = scrape.CheckSource(src)
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if i, listed := index[src.Key()]; listed {
			out[i] = src
			continue
		}
		index[src.Key()] = len(out)
		out = append(out, src)
	}
	return out, sc.Err()
}
