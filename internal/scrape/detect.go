package scrape

import (
	"net/url"
	"regexp"
	"strings"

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
			key := p.typ + "/" + strings.ToLower(board)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, model.Source{
				Type:    p.typ,
				Board:   board,
				EU:      p.euIfGroup > 0 && m[p.euIfGroup] != "",
				Enabled: true,
			})
		}
	}
	return out
}
