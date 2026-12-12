package scrape

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/moroz/reverse-ats/internal/model"
)

var boardPatterns = []struct {
	typ string
	re  *regexp.Regexp
	// The last group is the board. Names in skip are paths or hosts of the ATS itself.
	skip      []string
	keepCase  bool
	euIfGroup int
}{
	{typ: "greenhouse", re: regexp.MustCompile(`(?i)(?:job-)?boards(?:\.eu)?\.greenhouse\.io/(?:embed/job_(?:board|app)(?:/js)?\?for=)?([a-z0-9_-]+)`), skip: []string{"embed"}},
	{typ: "greenhouse", re: regexp.MustCompile(`(?i)boards-api\.greenhouse\.io/v1/boards/([a-z0-9_-]+)`)},
	{typ: "lever", re: regexp.MustCompile(`(?i)jobs\.(eu\.)?lever\.co/([a-z0-9_.-]+)`), euIfGroup: 1},
	{typ: "ashby", re: regexp.MustCompile(`(?i)jobs\.ashbyhq\.com/([a-z0-9_.%-]+)`), keepCase: true, skip: []string{"api", "_next"}},
	{typ: "recruitee", re: regexp.MustCompile(`(?i)([a-z0-9-]+)\.recruitee\.com`), skip: []string{"app", "www", "api", "careers"}},
	{typ: "smartrecruiters", re: regexp.MustCompile(`(?i)(?:jobs|careers)\.smartrecruiters\.com/([a-z0-9_-]+)`), keepCase: true},
	{typ: "workable", re: regexp.MustCompile(`(?i)apply\.workable\.com/([a-z0-9_-]+)`), skip: []string{"api"}},
}

// DetectBoards finds the job boards that a careers page links to or embeds.
func DetectBoards(text string) []model.Source {
	seen := map[string]bool{}
	out := []model.Source{}
	for _, p := range boardPatterns {
	matches:
		for _, m := range p.re.FindAllStringSubmatch(text, -1) {
			board := m[len(m)-1]
			if decoded, err := url.PathUnescape(board); err == nil {
				board = decoded
			}
			if !p.keepCase {
				board = strings.ToLower(board)
			}
			for _, s := range p.skip {
				if strings.EqualFold(board, s) {
					continue matches
				}
			}
			src := model.Source{Type: p.typ, Board: board, EU: p.euIfGroup > 0 && m[p.euIfGroup] != "", Enabled: true}
			if seen[src.Key()] || CheckSource(src) != nil {
				continue
			}
			seen[src.Key()] = true
			out = append(out, src)
		}
	}
	return out
}

// CheckSource reports why a source cannot be scraped, or nil.
func CheckSource(s model.Source) error {
	if !slices.Contains(Types(), s.Type) {
		return fmt.Errorf("unknown source type %q (use %s)", s.Type, strings.Join(Types(), ", "))
	}
	if s.Type == model.SourceCareersURL {
		if u, err := url.Parse(s.Board); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s needs a full URL, got %q", s.Type, s.Board)
		}
	} else if strings.TrimSpace(s.Board) == "" || strings.ContainsAny(s.Board, "/:?#") || Printable(s.Board) != s.Board {
		return fmt.Errorf("%s needs the board name from the URL, got %q (try `jobhunt detect-ats <careers-url>`)", s.Type, s.Board)
	}
	if _, err := regexp.Compile(s.FollowLinks); err != nil {
		return fmt.Errorf("follow-links: %w", err)
	}
	return nil
}

// Printable drops control characters, so text from a web page cannot drive the terminal.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}
