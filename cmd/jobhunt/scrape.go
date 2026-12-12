package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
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
	page, err := new(scrape.Client).FetchText(ctx, target)
	if err != nil {
		return err
	}
	found := scrape.DetectBoards(target + "\n" + page)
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
		added, err := st.SaveSources(found)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "added %d, already known %d\n", added, len(found)-added)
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
		for _, a := range args {
			id, err := strconv.ParseInt(a, 10, 64)
			if err != nil {
				return fmt.Errorf("invalid source id %q", a)
			}
			if sub == "remove" {
				err = st.DeleteSource(id)
			} else {
				err = st.SetSourceEnabled(id, sub == "enable")
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unknown sources subcommand %q (use list, add, import, enable, disable, or remove)", sub)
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
				state += "  FAILED: " + *s.LastError
			}
		}
		if !s.Enabled {
			state = "disabled  " + state
		}
		fmt.Printf("%4d  %-15s  %-28s  %-24s  %s\n", s.ID, s.Type, s.Board, s.Company, state)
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
	src := model.Source{
		Type: fs.Arg(0), Board: fs.Arg(1), Company: *company, EU: *eu,
		FollowLinks: *followLinks, MaxLinks: *maxLinks, CompanyDomain: *domain, Enabled: true,
	}
	if err := checkSource(src); err != nil {
		return err
	}
	added, err := st.SaveSources([]model.Source{src})
	if err != nil {
		return err
	}
	fmt.Println(map[int]string{0: "updated", 1: "added"}[added])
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
	sources, err := readSources(in)
	if err != nil {
		return err
	}
	added, err := st.SaveSources(sources)
	if err != nil {
		return err
	}
	fmt.Printf("added %d, updated %d\n", added, len(sources)-added)
	return nil
}

// readSources reads one JSON object per line. A source is enabled unless it says otherwise.
func readSources(in io.Reader) ([]model.Source, error) {
	var out []model.Source
	sc := bufio.NewScanner(in)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		src := model.Source{Enabled: true}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		err := dec.Decode(&src)
		if err == nil {
			err = checkSource(src)
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		out = append(out, src)
	}
	return out, sc.Err()
}

func checkSource(s model.Source) error {
	if !slices.Contains(scrape.Types(), s.Type) {
		return fmt.Errorf("unknown source type %q (use %s)", s.Type, strings.Join(scrape.Types(), ", "))
	}
	if s.Type == model.SourceCareersURL {
		if u, err := url.Parse(s.Board); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s needs a full URL, got %q", s.Type, s.Board)
		}
	} else if s.Board == "" || strings.ContainsAny(s.Board, "/:?# ") {
		return fmt.Errorf("%s needs the board name from the URL, got %q (try `jobhunt detect-ats <careers-url>`)", s.Type, s.Board)
	}
	if _, err := regexp.Compile(s.FollowLinks); err != nil {
		return fmt.Errorf("follow-links: %w", err)
	}
	return nil
}
