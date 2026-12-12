package scrape

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
)

const defaultMaxLinks = 30

var (
	jsonLDRE = regexp.MustCompile(`(?is)<script[^>]*type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	hrefRE   = regexp.MustCompile(`(?i)href=["']([^"'#]+)["']`)
	entityRE = regexp.MustCompile(`(?i)&(?:#\d+|#x[0-9a-f]+|[a-z][a-z0-9]*);`)
)

// fetchCareersPage reads schema.org JobPosting data from a page and, when FollowLinks
// is set, from the pages it links to.
func fetchCareersPage(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	page, err := c.FetchText(ctx, s.Board)
	if err != nil {
		return nil, err
	}
	company := companyName(s)
	if s.Company == "" {
		if u, err := url.Parse(s.Board); err == nil {
			company = u.Hostname()
		}
	}
	jobs := jsonLDJobs(page, s.Board, company)
	if s.FollowLinks == "" {
		return jobs, nil
	}
	re, err := regexp.Compile(s.FollowLinks)
	if err != nil {
		return jobs, fmt.Errorf("followLinks: %w", err)
	}
	maxLinks := s.MaxLinks
	if maxLinks <= 0 {
		maxLinks = defaultMaxLinks
	}
	links := matchingLinks(page, s.Board, re)
	failed := 0
	var lastErr error
	for _, link := range links[:min(len(links), maxLinks)] {
		if err := c.pause(ctx, 800*time.Millisecond, 2*time.Second); err != nil {
			return jobs, err
		}
		text, err := c.FetchText(ctx, link)
		if err != nil {
			failed++
			lastErr = err
			continue
		}
		jobs = append(jobs, jsonLDJobs(text, link, company)...)
	}
	if failed > 0 {
		return jobs, fmt.Errorf("%d linked page(s) failed, last: %w", failed, lastErr)
	}
	return jobs, nil
}

func matchingLinks(page, pageURL string, re *regexp.Regexp) []string {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range hrefRE.FindAllStringSubmatch(page, -1) {
		// Unlike html.UnescapeString, leave "&region=" alone: it is not "&reg;".
		u, err := base.Parse(entityRE.ReplaceAllStringFunc(m[1], html.UnescapeString))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		if link := u.String(); re.MatchString(link) && !seen[link] {
			seen[link] = true
			out = append(out, link)
		}
	}
	return out
}

func jsonLDJobs(page, pageURL, company string) []model.RawJob {
	var out []model.RawJob
	var visit func(v any)
	visit = func(v any) {
		if list, ok := v.([]any); ok {
			for _, item := range list {
				visit(item)
			}
			return
		}
		node := asObject(v)
		if node == nil {
			return
		}
		visit(node["@graph"])
		visit(node["itemListElement"])
		visit(node["item"])
		if isJobPosting(node["@type"]) {
			if job := jsonLDJob(node, pageURL, company); job.Title != "" {
				out = append(out, job)
			}
		}
	}
	for _, m := range jsonLDRE.FindAllStringSubmatch(page, -1) {
		dec := json.NewDecoder(strings.NewReader(m[1]))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) == nil { // malformed JSON-LD is common; skip it
			visit(v)
		}
	}
	separateSharedLinks(out, pageURL)
	return out
}

// separateSharedLinks gives each posting its own URL when several have only the page's,
// because ingest treats postings with the same URL as one job.
func separateSharedLinks(jobs []model.RawJob, pageURL string) {
	var shared []*model.RawJob
	for i := range jobs {
		if jobs[i].URL == pageURL {
			shared = append(shared, &jobs[i])
		}
	}
	u, err := url.Parse(pageURL)
	if err != nil || len(shared) < 2 {
		return
	}
	for _, j := range shared {
		q := u.Query()
		q.Set("posting", normalize.FileToken(j.Title+" "+j.Location))
		withPosting := *u
		withPosting.RawQuery = q.Encode()
		j.URL = withPosting.String()
	}
}

func isJobPosting(v any) bool {
	if list, ok := v.([]any); ok {
		for _, t := range list {
			if t == "JobPosting" {
				return true
			}
		}
	}
	return v == "JobPosting"
}

func jsonLDJob(node object, pageURL, company string) model.RawJob {
	var locations []string
	for _, l := range listOf(node["jobLocation"]) {
		address, ok := asObject(l)["address"].(string)
		if !ok {
			a := asObject(l).obj("address")
			address = joinNonEmpty(", ", a.str("addressLocality"), a.str("addressRegion"),
				firstOf(a.str("addressCountry"), a.obj("addressCountry").str("name")))
		}
		locations = append(locations, address)
	}
	location := joinNonEmpty(" / ", locations...)

	remote := detectRemote(location)
	if node.str("jobLocationType") == "TELECOMMUTE" {
		remote = string(model.RemoteRemote)
	}

	salary := node.obj("baseSalary")
	value := salary.obj("value")
	minSalary := value.num("minValue")
	if minSalary == nil {
		minSalary = value.num("value")
	}
	if minSalary == nil {
		minSalary = salary.num("value")
	}

	var types []string
	for _, t := range listOf(node["employmentType"]) {
		name, _ := t.(string)
		types = append(types, name)
	}

	link := pageURL
	if base, err := url.Parse(pageURL); err == nil && node.str("url") != "" {
		if u, err := base.Parse(node.str("url")); err == nil {
			link = u.String()
		}
	}
	// The identifier is left out: ingest expects IDs to be unique within a source, and
	// this source is shared by every company with a careers page.
	return model.RawJob{
		Source:         model.SourceCareersURL,
		URL:            link,
		Title:          normalize.HTMLToText(node.str("title")),
		Company:        firstOf(node.str("hiringOrganization"), node.obj("hiringOrganization").str("name"), company),
		Location:       location,
		Remote:         remote,
		Description:    normalize.HTMLToText(node.str("description")),
		SalaryMin:      minSalary,
		SalaryMax:      value.num("maxValue"),
		SalaryCurrency: firstOf(salary.str("currency"), value.str("currency")),
		SalaryPeriod:   salaryPeriod(firstOf(value.str("unitText"), salary.str("unitText")), "YEAR", "MONTH", "HOUR"),
		EmploymentType: joinNonEmpty(", ", types...),
		PostedAt:       node.date("datePosted"),
	}
}

// listOf treats a single JSON-LD value as a list of one.
func listOf(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	if v == nil {
		return nil
	}
	return []any{v}
}
