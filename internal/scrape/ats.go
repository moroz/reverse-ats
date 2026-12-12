package scrape

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
)

type fetcher func(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error)

// These are public, unauthenticated job-board APIs.
var fetchers = map[string]fetcher{
	"greenhouse":           fetchGreenhouse,
	"lever":                fetchLever,
	"ashby":                fetchAshby,
	"recruitee":            fetchRecruitee,
	"smartrecruiters":      fetchSmartRecruiters,
	"workable":             fetchWorkable,
	model.SourceCareersURL: fetchCareersPage,
}

// Types lists the source types that can be added to the tracker.
func Types() []string {
	out := make([]string, 0, len(fetchers))
	for t := range fetchers {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// Fetch returns all open postings from one job board or careers page.
func (c *Client) Fetch(ctx context.Context, s model.Source) ([]model.RawJob, error) {
	f, ok := fetchers[s.Type]
	if !ok {
		return nil, fmt.Errorf("unknown source type %q", s.Type)
	}
	jobs, err := f(ctx, c, s)
	for i := range jobs {
		if jobs[i].CompanyDomain == "" {
			jobs[i].CompanyDomain = s.CompanyDomain
		}
	}
	return jobs, err
}

func companyName(s model.Source) string { return firstOf(s.Company, s.Board) }

func detectRemote(texts ...string) string { return string(normalize.DetectRemote(texts...)) }

// salaryPeriod maps a board's own name for an interval to ours, or "" when it is unknown.
func salaryPeriod(v, year, month, hour string) string {
	switch {
	case v == "":
		return ""
	case strings.EqualFold(v, year):
		return "year"
	case strings.EqualFold(v, month):
		return "month"
	case strings.EqualFold(v, hour):
		return "hour"
	}
	return ""
}

func fetchGreenhouse(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	data, err := c.fetchJSON(ctx, "https://boards-api.greenhouse.io/v1/boards/"+url.PathEscape(s.Board)+"/jobs?content=true")
	if err != nil {
		return nil, err
	}
	postings, err := asObject(data).list("jobs")
	if err != nil {
		return nil, err
	}
	var out []model.RawJob
	for _, j := range postings {
		location := j.obj("location").str("name")
		out = append(out, model.RawJob{
			Source:      "greenhouse",
			ExternalID:  j.str("id"),
			URL:         j.str("absolute_url"),
			Title:       j.str("title"),
			Company:     firstOf(j.str("company_name"), companyName(s)),
			Location:    location,
			Remote:      detectRemote(location),
			Description: normalize.HTMLToText(j.str("content")),
			PostedAt:    j.date("first_published", "updated_at"),
		})
	}
	return out, nil
}

func fetchLever(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	host := "api.lever.co"
	if s.EU {
		host = "api.eu.lever.co"
	}
	data, err := c.fetchJSON(ctx, "https://"+host+"/v0/postings/"+url.PathEscape(s.Board)+"?mode=json")
	if err != nil {
		return nil, err
	}
	postings, err := (object{"jobs": data}).list("jobs")
	if err != nil {
		return nil, err
	}
	var out []model.RawJob
	for _, j := range postings {
		cat, salary := j.obj("categories"), j.obj("salaryRange")
		location := cat.str("location")
		if location == "" {
			all, _ := cat["allLocations"].([]any)
			names := make([]string, len(all))
			for i, l := range all {
				names[i], _ = l.(string)
			}
			location = joinNonEmpty(", ", names...)
		}
		remote := strings.ToLower(j.str("workplaceType"))
		if remote != "remote" && remote != "hybrid" && remote != "onsite" {
			remote = detectRemote(location)
		}
		description := []string{j.str("descriptionPlain")}
		for _, l := range j.objects("lists") {
			description = append(description, l.str("text")+"\n"+normalize.HTMLToText(l.str("content")))
		}
		out = append(out, model.RawJob{
			Source:         "lever",
			ExternalID:     j.str("id"),
			URL:            j.str("hostedUrl"),
			Title:          j.str("text"),
			Company:        companyName(s),
			Location:       location,
			Remote:         remote,
			Description:    joinNonEmpty("\n\n", append(description, j.str("additionalPlain"))...),
			SalaryMin:      salary.num("min"),
			SalaryMax:      salary.num("max"),
			SalaryCurrency: salary.str("currency"),
			SalaryPeriod:   salaryPeriod(salary.str("interval"), "per-year-salary", "per-month-salary", "per-hour-wage"),
			EmploymentType: cat.str("commitment"),
			PostedAt:       j.date("createdAt"),
		})
	}
	return out, nil
}

func fetchAshby(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	data, err := c.fetchJSON(ctx, "https://api.ashbyhq.com/posting-api/job-board/"+url.PathEscape(s.Board)+"?includeCompensation=true")
	if err != nil {
		return nil, err
	}
	postings, err := asObject(data).list("jobs")
	if err != nil {
		return nil, err
	}
	var out []model.RawJob
	for _, j := range postings {
		if listed, ok := j["isListed"].(bool); ok && !listed {
			continue
		}
		var salary object
		for _, comp := range j.obj("compensation").objects("summaryComponents") {
			if comp.str("compensationType") == "Salary" {
				salary = comp
				break
			}
		}
		locations := []string{j.str("location")}
		for _, l := range j.objects("secondaryLocations") {
			locations = append(locations, l.str("location"))
		}
		remote := string(model.RemoteUnknown)
		// isRemote is also true for hybrid jobs, so it only counts without a workplace type.
		switch workplace := j.str("workplaceType"); {
		case workplace == "Hybrid":
			remote = string(model.RemoteHybrid)
		case workplace == "OnSite":
			remote = string(model.RemoteOnsite)
		case workplace == "Remote", j.bool("isRemote"):
			remote = string(model.RemoteRemote)
		}
		out = append(out, model.RawJob{
			Source:         "ashby",
			ExternalID:     j.str("id"),
			URL:            j.str("jobUrl"),
			Title:          j.str("title"),
			Company:        companyName(s),
			Location:       joinNonEmpty(", ", locations...),
			Remote:         remote,
			Description:    firstOf(j.str("descriptionPlain"), normalize.HTMLToText(j.str("descriptionHtml"))),
			SalaryMin:      salary.num("minValue"),
			SalaryMax:      salary.num("maxValue"),
			SalaryCurrency: salary.str("currencyCode"),
			SalaryPeriod:   salaryPeriod(salary.str("interval"), "1 YEAR", "1 MONTH", "1 HOUR"),
			EmploymentType: j.str("employmentType"),
			PostedAt:       j.date("publishedAt"),
		})
	}
	return out, nil
}

func fetchRecruitee(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	base := "https://" + url.PathEscape(s.Board) + ".recruitee.com"
	data, err := c.fetchJSON(ctx, base+"/api/offers/")
	if err != nil {
		return nil, err
	}
	postings, err := asObject(data).list("offers")
	if err != nil {
		return nil, err
	}
	var out []model.RawJob
	for _, j := range postings {
		salary := j.obj("salary")
		location := firstOf(j.str("location"), joinNonEmpty(", ", j.str("city"), j.str("country")))
		remote := detectRemote(location)
		switch {
		case j.bool("remote"):
			remote = string(model.RemoteRemote)
		case j.bool("hybrid"):
			remote = string(model.RemoteHybrid)
		case j.bool("on_site"):
			remote = string(model.RemoteOnsite)
		}
		out = append(out, model.RawJob{
			Source:         "recruitee",
			ExternalID:     j.str("id"),
			URL:            firstOf(j.str("careers_url"), base+"/o/"+j.str("slug")),
			Title:          j.str("title"),
			Company:        firstOf(j.str("company_name"), companyName(s)),
			Location:       location,
			Remote:         remote,
			Description:    normalize.HTMLToText(j.str("description") + "\n" + j.str("requirements")),
			SalaryMin:      salary.num("min"),
			SalaryMax:      salary.num("max"),
			SalaryCurrency: salary.str("currency"),
			SalaryPeriod:   salaryPeriod(salary.str("period"), "year", "month", "hour"),
			EmploymentType: j.str("employment_type_code"),
			PostedAt:       j.date("published_at", "created_at"),
		})
	}
	return out, nil
}

func fetchSmartRecruiters(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	const pageSize, maxPostings = 100, 1000
	board := url.PathEscape(s.Board)
	base := "https://api.smartrecruiters.com/v1/companies/" + board + "/postings"
	var out []model.RawJob
	for offset := 0; offset < maxPostings; offset += pageSize {
		data, err := c.fetchJSON(ctx, fmt.Sprintf("%s?limit=%d&offset=%d", base, pageSize, offset))
		if err != nil {
			return out, err
		}
		page, err := asObject(data).list("content")
		if err != nil {
			return out, err
		}
		for _, j := range page {
			loc, id := j.obj("location"), j.str("id")
			remote := string(model.RemoteUnknown)
			switch {
			case loc.bool("remote"):
				remote = string(model.RemoteRemote)
			case loc.bool("hybrid"):
				remote = string(model.RemoteHybrid)
			}
			job := model.RawJob{
				Source:     "smartrecruiters",
				ExternalID: id,
				URL:        "https://jobs.smartrecruiters.com/" + board + "/" + url.PathEscape(id),
				Title:      j.str("name"),
				Company:    firstOf(j.obj("company").str("name"), companyName(s)),
				Location:   joinNonEmpty(", ", loc.str("city"), strings.ToUpper(loc.str("country"))),
				Remote:     remote,
				PostedAt:   j.date("releasedDate"),
			}
			// The listing has no description. A posting without one is still worth keeping.
			if detail, err := c.fetchJSON(ctx, base+"/"+url.PathEscape(id)); err == nil {
				job.Description = smartRecruitersDescription(asObject(detail).obj("jobAd").obj("sections"))
			}
			out = append(out, job)
			if err := c.pause(ctx, 200*time.Millisecond, 600*time.Millisecond); err != nil {
				return out, err
			}
		}
		if len(page) < pageSize {
			return out, nil
		}
	}
	return out, fmt.Errorf("stopped after %d postings", maxPostings)
}

func smartRecruitersDescription(sections object) string {
	var parts []string
	for _, key := range []string{"companyDescription", "jobDescription", "qualifications", "additionalInformation"} {
		if text := sections.obj(key).str("text"); text != "" {
			parts = append(parts, strings.TrimSpace(sections.obj(key).str("title")+"\n"+normalize.HTMLToText(text)))
		}
	}
	return strings.Join(parts, "\n\n")
}

func fetchWorkable(ctx context.Context, c *Client, s model.Source) ([]model.RawJob, error) {
	board := url.PathEscape(s.Board)
	data, err := c.fetchJSON(ctx, "https://apply.workable.com/api/v1/widget/accounts/"+board+"?details=true")
	if err != nil {
		return nil, err
	}
	account := asObject(data)
	postings, err := account.list("jobs")
	if err != nil {
		return nil, err
	}
	var out []model.RawJob
	for _, j := range postings {
		remote := detectRemote(j.str("city"))
		if j.bool("telecommuting") {
			remote = string(model.RemoteRemote)
		}
		out = append(out, model.RawJob{
			Source:         "workable",
			ExternalID:     j.str("shortcode"),
			URL:            firstOf(j.str("url"), j.str("shortlink"), "https://apply.workable.com/"+board+"/j/"+url.PathEscape(j.str("shortcode"))+"/"),
			Title:          j.str("title"),
			Company:        firstOf(account.str("name"), companyName(s)),
			Location:       joinNonEmpty(", ", j.str("city"), j.str("state"), j.str("country")),
			Remote:         remote,
			Description:    normalize.HTMLToText(j.str("description")),
			EmploymentType: j.str("employment_type"),
			PostedAt:       j.date("published_on", "created_at"),
		})
	}
	return out, nil
}
