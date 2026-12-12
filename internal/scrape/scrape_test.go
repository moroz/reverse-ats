package scrape

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

// pages answers requests from a map of URL to body; anything else is a 404.
type pages map[string]string

func (p pages) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := p[r.URL.String()]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Body: io.NopCloser(strings.NewReader(body)), Request: r,
	}, nil
}

func testClient(p pages) *Client {
	return &Client{
		HTTP:  &http.Client{Transport: p},
		Pause: func(ctx context.Context, _, _ time.Duration) error { return ctx.Err() },
	}
}

func f(v float64) *float64 { return &v }

func TestFetch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		src   model.Source
		pages pages
		want  []model.RawJob
	}{
		{
			name: "greenhouse",
			src:  model.Source{Type: "greenhouse", Board: "acme", CompanyDomain: "acme.com"},
			pages: pages{"https://boards-api.greenhouse.io/v1/boards/acme/jobs?content=true": `{"jobs":[
				{"id":4000000000001,"absolute_url":"https://boards.greenhouse.io/acme/jobs/1","title":"Engineer","company_name":"Acme Inc",
				 "location":{"name":"Remote, NL"},"content":"&lt;p&gt;Go &amp;amp; SQL&lt;/p&gt;","first_published":"2026-12-01T10:00:00-05:00"}]}`},
			want: []model.RawJob{{Source: "greenhouse", ExternalID: "4000000000001", URL: "https://boards.greenhouse.io/acme/jobs/1",
				Title: "Engineer", Company: "Acme Inc", Location: "Remote, NL", Remote: "remote", Description: "Go & SQL",
				PostedAt: "2026-12-01T15:00:00.000Z", CompanyDomain: "acme.com"}},
		},
		{
			name: "lever eu",
			src:  model.Source{Type: "lever", Board: "acme", Company: "Acme", EU: true},
			pages: pages{"https://api.eu.lever.co/v0/postings/acme?mode=json": `[
				{"id":"a-1","hostedUrl":"https://jobs.eu.lever.co/acme/a-1","text":"Engineer","createdAt":1764590400000,"workplaceType":"hybrid",
				 "categories":{"allLocations":["Amsterdam","Berlin"],"commitment":"Full-time"},"descriptionPlain":"Intro",
				 "lists":[{"text":"You","content":"<li>Go</li>"}],"additionalPlain":"Bye",
				 "salaryRange":{"min":70000,"max":90000,"currency":"EUR","interval":"per-year-salary"}}]`},
			want: []model.RawJob{{Source: "lever", ExternalID: "a-1", URL: "https://jobs.eu.lever.co/acme/a-1", Title: "Engineer",
				Company: "Acme", Location: "Amsterdam, Berlin", Remote: "hybrid", Description: "Intro\n\nYou\n• Go\n\nBye",
				SalaryMin: f(70000), SalaryMax: f(90000), SalaryCurrency: "EUR", SalaryPeriod: "year", EmploymentType: "Full-time",
				PostedAt: "2025-12-01T12:00:00.000Z"}},
		},
		{
			name: "ashby",
			src:  model.Source{Type: "ashby", Board: "Acme"},
			pages: pages{"https://api.ashbyhq.com/posting-api/job-board/Acme?includeCompensation=true": `{"jobs":[
				{"id":"hidden","title":"Hidden","isListed":false},
				{"id":"b","title":"Engineer","jobUrl":"https://jobs.ashbyhq.com/Acme/b","isListed":true,"isRemote":true,"workplaceType":"Hybrid",
				 "location":"Utrecht","secondaryLocations":[{"location":"Ghent"}],"descriptionHtml":"<p>Go</p>","publishedAt":"2026-12-01T00:00:00.000+00:00",
				 "compensation":{"summaryComponents":[{"compensationType":"EquityPercentage"},
				   {"compensationType":"Salary","minValue":6000,"maxValue":7000,"currencyCode":"EUR","interval":"1 MONTH"}]}}]}`},
			want: []model.RawJob{{Source: "ashby", ExternalID: "b", URL: "https://jobs.ashbyhq.com/Acme/b", Title: "Engineer", Company: "Acme",
				Location: "Utrecht, Ghent", Remote: "hybrid", Description: "Go", SalaryMin: f(6000), SalaryMax: f(7000),
				SalaryCurrency: "EUR", SalaryPeriod: "month", PostedAt: "2026-12-01T00:00:00.000Z"}},
		},
		{
			name: "recruitee",
			src:  model.Source{Type: "recruitee", Board: "acme"},
			pages: pages{"https://acme.recruitee.com/api/offers/": `{"offers":[
				{"id":7,"slug":"engineer","title":"Engineer","company_name":"Acme BV","city":"Delft","country":"Netherlands","hybrid":true,
				 "description":"<p>Build</p>","requirements":"<p>Go</p>","published_at":"2026-12-01 08:30:00 UTC",
				 "salary":{"min":"4500","max":"6000","currency":"EUR","period":"month"}}]}`},
			want: []model.RawJob{{Source: "recruitee", ExternalID: "7", URL: "https://acme.recruitee.com/o/engineer", Title: "Engineer",
				Company: "Acme BV", Location: "Delft, Netherlands", Remote: "hybrid", Description: "Build\n\nGo", SalaryMin: f(4500), SalaryMax: f(6000),
				SalaryCurrency: "EUR", SalaryPeriod: "month", PostedAt: "2026-12-01T08:30:00.000Z"}},
		},
		{
			name: "smartrecruiters keeps postings whose detail page fails",
			src:  model.Source{Type: "smartrecruiters", Board: "Acme1"},
			pages: pages{
				"https://api.smartrecruiters.com/v1/companies/Acme1/postings?limit=100&offset=0": `{"content":[
					{"id":"1","name":"Engineer","company":{"name":"Acme"},"location":{"city":"Delft","country":"nl","remote":true},"releasedDate":"2026-12-01T00:00:00.000Z"},
					{"id":"2","name":"Designer"}]}`,
				"https://api.smartrecruiters.com/v1/companies/Acme1/postings/1": `{"jobAd":{"sections":{
					"qualifications":{"title":"You","text":"<p>Go</p>"},"jobDescription":{"title":"Job","text":"<p>Build</p>"}}}}`,
			},
			want: []model.RawJob{
				{Source: "smartrecruiters", ExternalID: "1", URL: "https://jobs.smartrecruiters.com/Acme1/1", Title: "Engineer", Company: "Acme",
					Location: "Delft, NL", Remote: "remote", Description: "Job\nBuild\n\nYou\nGo", PostedAt: "2026-12-01T00:00:00.000Z"},
				{Source: "smartrecruiters", ExternalID: "2", URL: "https://jobs.smartrecruiters.com/Acme1/2", Title: "Designer", Company: "Acme1", Remote: "unknown"},
			},
		},
		{
			name: "workable",
			src:  model.Source{Type: "workable", Board: "acme"},
			pages: pages{"https://apply.workable.com/api/v1/widget/accounts/acme?details=true": `{"name":"Acme","jobs":[
				{"shortcode":"AB12","title":"Engineer","city":"Delft","state":"","country":"Netherlands","telecommuting":true,
				 "description":"<p>Go</p>","employment_type":"Full-time","published_on":"2026-12-01"}]}`},
			want: []model.RawJob{{Source: "workable", ExternalID: "AB12", URL: "https://apply.workable.com/acme/j/AB12/", Title: "Engineer",
				Company: "Acme", Location: "Delft, Netherlands", Remote: "remote", Description: "Go", EmploymentType: "Full-time",
				PostedAt: "2026-12-01T00:00:00.000Z"}},
		},
		{
			name: "careers page with followed links",
			src:  model.Source{Type: "careers-page", Board: "https://acme.com/careers", Company: "Acme", FollowLinks: `/careers/\d+`, MaxLinks: 2},
			pages: pages{
				"https://acme.com/careers": `<a href="/careers/1">1</a><a href="/careers/1">again</a><a href="/careers/2?a=1&amp;b=2&region=eu">2</a><a href="/careers/3">over the limit</a><a href="/about">x</a>`,
				"https://acme.com/careers/1": `<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":["JobPosting"],
					"title":"Senior Engineer","description":"&lt;p&gt;Go&lt;/p&gt;","datePosted":"2026-12-01","hiringOrganization":{"name":"Acme BV"},
					"identifier":{"value":42},"employmentType":["FULL_TIME","PART_TIME"],
					"jobLocation":[{"address":{"addressLocality":"Delft","addressCountry":{"name":"NL"}}},{"address":"Ghent"}],
					"baseSalary":{"currency":"EUR","value":{"minValue":70000,"maxValue":90000,"unitText":"YEAR"}}}]}</script>
					<script type="application/ld+json">{broken</script>`,
				"https://acme.com/careers/2?a=1&b=2&region=eu": `<script type='application/ld+json'>[{"@type":"JobPosting","title":"SRE","url":"/jobs/sre","jobLocationType":"TELECOMMUTE"}]</script>`,
			},
			want: []model.RawJob{
				{Source: "careers-page", URL: "https://acme.com/careers/1", Title: "Senior Engineer", Company: "Acme BV",
					Location: "Delft, NL / Ghent", Remote: "unknown", Description: "Go", SalaryMin: f(70000), SalaryMax: f(90000),
					SalaryCurrency: "EUR", SalaryPeriod: "year", EmploymentType: "FULL_TIME, PART_TIME", PostedAt: "2026-12-01T00:00:00.000Z"},
				{Source: "careers-page", URL: "https://acme.com/jobs/sre", Title: "SRE", Company: "Acme", Remote: "remote"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := testClient(tc.pages).Fetch(t.Context(), tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d jobs: %+v", len(got), got)
			}
			for i := range got {
				g, w := reflect.ValueOf(got[i]), reflect.ValueOf(tc.want[i])
				for n := range g.NumField() {
					if a, b := g.Field(n).Interface(), w.Field(n).Interface(); !reflect.DeepEqual(a, b) {
						t.Errorf("job %d %s: got %#v, want %#v", i, g.Type().Field(n).Name, reflect.Indirect(g.Field(n)), reflect.Indirect(w.Field(n)))
					}
				}
			}
		})
	}
}

func TestFetchRejectsUnexpectedResponses(t *testing.T) {
	for typ, page := range map[string][2]string{
		"greenhouse":      {"https://boards-api.greenhouse.io/v1/boards/acme/jobs?content=true", `{"error":"down"}`},
		"lever":           {"https://api.lever.co/v0/postings/acme?mode=json", `{"ok":false}`},
		"ashby":           {"https://api.ashbyhq.com/posting-api/job-board/acme?includeCompensation=true", `{}`},
		"recruitee":       {"https://acme.recruitee.com/api/offers/", `[]`},
		"smartrecruiters": {"https://api.smartrecruiters.com/v1/companies/acme/postings?limit=100&offset=0", `{"content":null}`},
		"workable":        {"https://apply.workable.com/api/v1/widget/accounts/acme?details=true", `{"jobs":{}}`},
	} {
		if _, err := testClient(pages{page[0]: page[1]}).Fetch(t.Context(), model.Source{Type: typ, Board: "acme"}); err == nil || !strings.Contains(err.Error(), "unexpected response") {
			t.Errorf("%s: got %v", typ, err)
		}
	}
}

// Postings that share a page, or an identifier with another company's, must stay separate jobs.
func TestCareersPostingsStaySeparate(t *testing.T) {
	st, paths := testWorkspace(t,
		model.Source{Type: "careers-page", Board: "https://a.com/jobs", Company: "A", Enabled: true},
		model.Source{Type: "careers-page", Board: "https://b.com/jobs", Company: "B", Enabled: true},
	)
	client := testClient(pages{
		"https://a.com/jobs": `<script type="application/ld+json">{"@type":"ItemList","itemListElement":[
			{"@type":"ListItem","item":{"@type":"JobPosting","title":"Go Engineer","identifier":"1","baseSalary":{"value":{"minValue":"NaN"}}}},
			{"@type":"ListItem","item":{"@type":"JobPosting","title":"Designer","identifier":"1"}}]}</script>`,
		"https://b.com/jobs": `<script type="application/ld+json">{"@type":"JobPosting","title":"Accountant","identifier":"1"}</script>`,
	})
	res, err := Run(t.Context(), st, paths, Options{Source: "careers", Out: io.Discard, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	stats, err := ingest.IngestFiles(st, paths.RawDir, res.Files)
	if err != nil || stats.Inserted != 3 || stats.Merged != 0 {
		t.Fatalf("got %+v, err %v", stats, err)
	}
}

func TestPartialResultIsNotAFailure(t *testing.T) {
	st, paths := testWorkspace(t, model.Source{Type: "careers-page", Board: "https://a.com/jobs", FollowLinks: "/jobs/", Enabled: true})
	client := testClient(pages{"https://a.com/jobs": `<a href="/jobs/dead">x</a><script type="application/ld+json">{"@type":"JobPosting","title":"Engineer"}</script>`})
	res, err := Run(t.Context(), st, paths, Options{Source: "all", Out: io.Discard, Client: client})
	if err != nil || res.Tried != 1 || res.Failed != 0 || len(res.Files) != 1 {
		t.Fatalf("got %+v, err %v", res, err)
	}
}

func TestDetectBoards(t *testing.T) {
	got := DetectBoards(`
		<a href="https://boards.greenhouse.io/acme/jobs/1">x</a>
		<script src="https://boards.greenhouse.io/embed/job_board/js?for=globex"></script>
		<a href="https://job-boards.eu.greenhouse.io/ACME">dup</a>
		<iframe src="https://jobs.eu.lever.co/foo-bar"></iframe>
		<a href="https://jobs.ashbyhq.com/Big%20Corp/123">x</a> <a href="https://jobs.ashbyhq.com/%1b%5b31mRED">x</a>
		<a href="https://careers.recruitee.com/">x</a> <a href="https://initech.recruitee.com/o/dev">x</a>
		<a href="https://jobs.smartrecruiters.com/Hooli1/99">x</a> <a href="https://apply.workable.com/api/v1">x</a>`)
	want := []model.Source{
		{Type: "greenhouse", Board: "acme", Enabled: true},
		{Type: "greenhouse", Board: "globex", Enabled: true},
		{Type: "lever", Board: "foo-bar", EU: true, Enabled: true},
		{Type: "ashby", Board: "Big Corp", Enabled: true},
		{Type: "recruitee", Board: "initech", Enabled: true},
		{Type: "smartrecruiters", Board: "Hooli1", Enabled: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func testWorkspace(t *testing.T, sources ...model.Source) (*store.Store, config.Paths) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SaveSources(sources); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	return st, config.Paths{Home: home, ConfigDir: filepath.Join(home, "config"), RawDir: filepath.Join(home, "data", "raw")}
}

func TestRunRecordsFailuresAndKeepsGoing(t *testing.T) {
	st, paths := testWorkspace(t,
		model.Source{Type: "ashby", Board: "gone", Enabled: true},
		model.Source{Type: "ashby", Board: "off"},
		model.Source{Type: "workable", Board: "acme", Enabled: true},
	)
	client := testClient(pages{"https://apply.workable.com/api/v1/widget/accounts/acme?details=true": `{"name":"Acme","jobs":[{"shortcode":"A","title":"Engineer"}]}`})
	res, err := Run(t.Context(), st, paths, Options{Source: "all", Out: io.Discard, Client: client})
	if err != nil || res.Tried != 2 || res.Failed != 1 || len(res.Files) != 1 {
		t.Fatalf("got %+v, err %v", res, err)
	}
	stats, err := ingest.IngestFiles(st, paths.RawDir, res.Files)
	if err != nil || stats.Inserted != 1 || stats.Invalid != 0 {
		t.Fatalf("got %+v, err %v", stats, err)
	}
	list, _ := st.ListSources()
	for _, s := range list {
		switch s.Board {
		case "gone":
			if s.LastError == nil || !strings.Contains(*s.LastError, "404") {
				t.Errorf("gone: %+v", s)
			}
		case "off":
			if s.LastScrapedAt != nil {
				t.Errorf("a disabled source was scraped")
			}
		case "acme":
			if s.LastError != nil || s.LastCount == nil || *s.LastCount != 1 {
				t.Errorf("acme: %+v", s)
			}
		}
	}
}

func TestRunKeepsResultsWhenInterrupted(t *testing.T) {
	st, paths := testWorkspace(t,
		model.Source{Type: "workable", Board: "acme", Enabled: true},
		model.Source{Type: "workable", Board: "globex", Enabled: true},
	)
	ctx, cancel := context.WithCancel(t.Context())
	client := testClient(pages{"https://apply.workable.com/api/v1/widget/accounts/acme?details=true": `{"jobs":[{"shortcode":"A","title":"Engineer"}]}`})
	client.Pause = func(ctx context.Context, _, _ time.Duration) error { cancel(); return ctx.Err() }
	res, err := Run(ctx, st, paths, Options{Source: "ats", Out: io.Discard, Client: client})
	if !errors.Is(err, context.Canceled) || len(res.Files) != 1 || res.Failed != 0 {
		t.Fatalf("got %+v, err %v", res, err)
	}
}

func TestRunRejectsUnknownSourceNames(t *testing.T) {
	st, paths := testWorkspace(t)
	if _, err := Run(t.Context(), st, paths, Options{Source: "nope", Out: io.Discard}); err == nil {
		t.Error("no error")
	}
}
