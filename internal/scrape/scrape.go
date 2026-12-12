package scrape

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

// Groups are the values `jobhunt scrape --source` accepts besides a source type.
var Groups = []string{"all", "ats", "careers"}

type Options struct {
	Source string // one of Groups, or a type such as "greenhouse"
	Out    io.Writer
	Client *Client
}

// Result lists the raw files written and how many sources were tried, and how many of
// those returned nothing because of an error.
type Result struct {
	Files  []string
	Tried  int
	Failed int
}

// Run scrapes the enabled sources into JSONL files in the raw directory, ready to ingest.
// A failing source is logged and recorded, and does not stop the others. The result is
// valid even when Run returns an error.
func Run(ctx context.Context, st *store.Store, paths config.Paths, opts Options) (Result, error) {
	var res Result
	if !slices.Contains(Groups, opts.Source) && !slices.Contains(Types(), opts.Source) {
		return res, fmt.Errorf("unknown source %q (use %s)", opts.Source, strings.Join(append(slices.Clone(Groups), Types()...), ", "))
	}
	if opts.Client == nil {
		opts.Client = &Client{}
	}
	sources, err := st.ListSources()
	if err != nil {
		return res, err
	}
	var jobs []model.RawJob
	for _, s := range sources {
		if !s.Enabled || !wantsBoard(opts.Source, s) {
			continue
		}
		if res.Tried > 0 {
			if ctx.Err() != nil || opts.Client.pause(ctx, 300*time.Millisecond, 900*time.Millisecond) != nil {
				break
			}
		}
		res.Tried++
		found, scrapeErr := opts.Client.Fetch(ctx, s)
		jobs = append(jobs, found...)
		if ctx.Err() != nil {
			break // interrupted, which says nothing about the board
		}
		if scrapeErr != nil && len(found) == 0 {
			res.Failed++
		}
		switch {
		case scrapeErr != nil:
			fmt.Fprintf(opts.Out, "  ! %s/%s: %d postings, then: %s\n", s.Type, s.Board, len(found), Printable(scrapeErr.Error()))
		case len(found) == 0:
			// SmartRecruiters answers the same way for a company it does not know.
			fmt.Fprintf(opts.Out, "  %s/%s: 0 postings (check the board name if you expected some)\n", s.Type, s.Board)
		default:
			fmt.Fprintf(opts.Out, "  %s/%s: %d postings\n", s.Type, s.Board, len(found))
		}
		if err := st.RecordScrape(s.ID, len(found), scrapeErr); err != nil {
			fmt.Fprintf(opts.Out, "  ! could not record the result: %v\n", err)
		}
	}
	err = errors.Join(saveRaw(paths, jobs, &res), ctx.Err())
	return res, err
}

func wantsBoard(want string, s model.Source) bool {
	switch want {
	case "all", s.Type:
		return true
	case "ats":
		return s.Type != model.SourceCareersURL
	case "careers":
		return s.Type == model.SourceCareersURL
	}
	return false
}

func saveRaw(paths config.Paths, jobs []model.RawJob, res *Result) error {
	if len(jobs) == 0 {
		return nil
	}
	if err := os.MkdirAll(paths.RawDir, 0o755); err != nil {
		return err
	}
	now := time.Now().UTC()
	path := filepath.Join(paths.RawDir, "boards-"+now.Format("2006-01-02T15-04-05.000Z")+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, j := range jobs {
		j.ScrapedAt = isoTime(now)
		if err := enc.Encode(j); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	res.Files = append(res.Files, path)
	return nil
}
