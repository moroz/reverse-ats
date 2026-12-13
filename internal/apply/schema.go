package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ErrPostingClosed indicates the ATS or employer URL confirmed the posting is no longer open.
var ErrPostingClosed = errors.New("job posting is closed or not found")

type FormField struct {
	Path     string   `json:"path"`
	Title    string   `json:"title"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Options  []string `json:"options,omitempty"`
}

type FormSchema struct {
	ID      int64       `json:"id,omitempty"`
	Company string      `json:"company,omitempty"`
	Title   string      `json:"title,omitempty"`
	ATS     string      `json:"ats,omitempty"`
	URL     string      `json:"url,omitempty"`
	Fields  []FormField `json:"fields"`
}

// FormFetchResult captures the outcome of probing a live job/ATS URL and fetching its form schema.
type FormFetchResult struct {
	ResolvedURL  string      `json:"resolvedUrl"`
	ATS          string      `json:"ats"`
	Schema       *FormSchema `json:"schema,omitempty"`
	PageTitle    string      `json:"pageTitle,omitempty"`
	PageSnippet  string      `json:"pageSnippet,omitempty"`
	Closed       bool        `json:"closed"`
	ClosedReason string      `json:"closedReason,omitempty"`
}

// Endpoints overridable in tests.
var (
	AshbyGraphQLURL   = "https://jobs.ashbyhq.com/api/non-user-graphql?op=ApiJobPosting"
	GreenhouseAPIBase = "https://boards-api.greenhouse.io/v1/boards"
)

// DetectATS identifies the ATS platform from an application URL.
func DetectATS(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "other"
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "jobs.ashbyhq.com" || strings.HasSuffix(host, ".ashbyhq.com"):
		return "ashby"
	case host == "greenhouse.io" || strings.HasSuffix(host, ".greenhouse.io") || strings.Contains(u.RawQuery, "gh_jid="):
		return "greenhouse"
	case strings.HasSuffix(host, ".recruitee.com"):
		return "recruitee"
	case strings.HasSuffix(host, ".teamtailor.com"):
		return "teamtailor"
	case host == "jobs.lever.co" || host == "jobs.eu.lever.co":
		return "lever"
	default:
		return "other"
	}
}

type ashbyFieldPayload struct {
	Path             string `json:"path"`
	Title            string `json:"title"`
	Type             string `json:"type"`
	SelectableValues []struct {
		Label string `json:"label"`
		Value string `json:"value"`
	} `json:"selectableValues"`
}

func decodeAshbyField(raw json.RawMessage) (ashbyFieldPayload, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ashbyFieldPayload{}, nil
	}
	// Handle both JSON object and double-encoded JSON string scalars.
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return ashbyFieldPayload{}, err
		}
		trimmed = []byte(s)
	}
	var f ashbyFieldPayload
	if err := json.Unmarshal(trimmed, &f); err != nil {
		return ashbyFieldPayload{}, err
	}
	return f, nil
}

// ParseSchemaJSON decodes either our normalized FormSchema JSON or a raw Ashby GraphQL payload.
func ParseSchemaJSON(raw string) (*FormSchema, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var direct FormSchema
	if err := json.Unmarshal([]byte(raw), &direct); err == nil && len(direct.Fields) > 0 {
		return &direct, nil
	}
	// Fallback: raw Ashby applicationForm structure.
	var ashby struct {
		ApplicationForm struct {
			Sections []struct {
				FieldEntries []struct {
					IsRequired bool            `json:"isRequired"`
					Field      json.RawMessage `json:"field"`
				} `json:"fieldEntries"`
			} `json:"sections"`
		} `json:"applicationForm"`
	}
	if err := json.Unmarshal([]byte(raw), &ashby); err == nil && len(ashby.ApplicationForm.Sections) > 0 {
		out := &FormSchema{ATS: "ashby"}
		for _, sec := range ashby.ApplicationForm.Sections {
			for _, fe := range sec.FieldEntries {
				f, err := decodeAshbyField(fe.Field)
				if err != nil || (f.Path == "" && f.Title == "") {
					continue
				}
				var opts []string
				for _, sv := range f.SelectableValues {
					if sv.Label != "" {
						opts = append(opts, sv.Label)
					}
				}
				out.Fields = append(out.Fields, FormField{
					Path:     f.Path,
					Title:    f.Title,
					Type:     f.Type,
					Required: fe.IsRequired,
					Options:  opts,
				})
			}
		}
		return out, nil
	}
	return nil, nil
}

var (
	ashbyPathRE       = regexp.MustCompile(`^/([^/]+)/([0-9a-fA-F-]{10,})(?:/.*)?$`)
	greenhousePathRE  = regexp.MustCompile(`^/([^/]+)/jobs/(\d+)`)
	titleTagRE        = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	scriptStyleTagRE  = regexp.MustCompile(`(?is)<(script|style|noscript|svg)[^>]*>.*?</(script|style|noscript|svg)>`)
	htmlTagRE         = regexp.MustCompile(`(?s)<[^>]+>`)
	embeddedAshbyRE   = regexp.MustCompile(`https://jobs\.ashbyhq\.com/[A-Za-z0-9._-]+/[0-9a-fA-F-]{10,}`)
	embeddedGHBoardRE = regexp.MustCompile(`https://(?:job-boards|boards)(?:\.eu)?\.greenhouse\.io/(?:embed/job_app\?[^"'\s<>]+|[A-Za-z0-9._-]+/jobs/\d+)`)
	closedBannerRE    = regexp.MustCompile(`(?i)(the job you are looking for is no longer open|this job (posting )?(has expired|is no longer available|is closed)|no longer accepting applications|job posting not found|posting not found|offer not found|position has been filled|sorry, we couldn't find that job)`)
)

func defaultHTTPClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// FetchFormSchema fetches the public application form schema for supported ATS platforms (Ashby, Greenhouse).
func FetchFormSchema(ctx context.Context, rawURL string) (*FormSchema, error) {
	return FetchFormSchemaWithClient(ctx, nil, rawURL)
}

// FetchFormSchemaWithClient fetches the public application form schema using the given HTTP client.
func FetchFormSchemaWithClient(ctx context.Context, client *http.Client, rawURL string) (*FormSchema, error) {
	ats := DetectATS(rawURL)
	switch ats {
	case "ashby":
		return FetchAshbySchemaWithClient(ctx, client, rawURL)
	case "greenhouse":
		return FetchGreenhouseSchemaWithClient(ctx, client, rawURL)
	default:
		return nil, nil
	}
}

// FetchForm probes the live job/application URL, resolves redirects, detects 404/closed postings,
// extracts a cleaned page snippet, and fetches structured ATS form schemas where supported.
func FetchForm(ctx context.Context, rawURL string, client *http.Client) (*FormFetchResult, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("empty application URL")
	}
	httpClient := defaultHTTPClient(client)
	res := &FormFetchResult{
		ResolvedURL: trimmed,
		ATS:         DetectATS(trimmed),
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, trimmed, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; jobhunt/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.Request != nil && resp.Request.URL != nil {
		res.ResolvedURL = resp.Request.URL.String()
	}

	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	bodyStr := string(rawBody)

	// 1. Detect confirmed HTTP 404/410 or redirect to ?error=true / /not-found.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		res.Closed = true
		res.ClosedReason = fmt.Sprintf("HTTP %d at %s", resp.StatusCode, res.ResolvedURL)
		return res, nil
	}
	if u, uErr := url.Parse(res.ResolvedURL); uErr == nil {
		q := u.Query()
		lp := strings.ToLower(u.Path)
		if strings.EqualFold(q.Get("error"), "true") ||
			strings.HasSuffix(lp, "/404") ||
			strings.Contains(lp, "/not-found") ||
			strings.Contains(lp, "/job-not-found") {
			res.Closed = true
			res.ClosedReason = fmt.Sprintf("redirected to error/not-found URL (%s)", res.ResolvedURL)
			return res, nil
		}
	}

	// Extract title and plain-text snippet for prompt grounding and closed/attestation checks.
	if m := titleTagRE.FindStringSubmatch(bodyStr); m != nil {
		res.PageTitle = strings.TrimSpace(html.UnescapeString(wsCollapseRE.ReplaceAllString(m[1], " ")))
	}
	stripped := scriptStyleTagRE.ReplaceAllString(bodyStr, " ")
	stripped = htmlTagRE.ReplaceAllString(stripped, " ")
	stripped = strings.TrimSpace(html.UnescapeString(wsCollapseRE.ReplaceAllString(stripped, " ")))
	if len([]rune(stripped)) > 6000 {
		stripped = string([]rune(stripped)[:6000])
	}
	res.PageSnippet = stripped

	if m := closedBannerRE.FindString(stripped); m != "" {
		res.Closed = true
		res.ClosedReason = fmt.Sprintf("page indicates posting closed (%q)", m)
		return res, nil
	}

	// Update ATS detection from resolved URL or embedded ATS links in HTML.
	if detected := DetectATS(res.ResolvedURL); detected != "other" {
		res.ATS = detected
	}
	if res.ATS == "other" {
		if m := embeddedAshbyRE.FindString(bodyStr); m != "" {
			res.ATS = "ashby"
			res.ResolvedURL = m
		} else if m := embeddedGHBoardRE.FindString(bodyStr); m != "" {
			res.ATS = "greenhouse"
			res.ResolvedURL = m
		}
	}

	// 2. Fetch structured ATS schema when supported.
	if res.ATS == "ashby" || res.ATS == "greenhouse" {
		schema, sErr := FetchFormSchemaWithClient(ctx, httpClient, res.ResolvedURL)
		if sErr != nil {
			if errors.Is(sErr, ErrPostingClosed) {
				res.Closed = true
				res.ClosedReason = sErr.Error()
				return res, nil
			}
			// Fall back to original URL if redirect stripped ATS board path.
			if res.ResolvedURL != trimmed && DetectATS(trimmed) == res.ATS {
				schema, sErr = FetchFormSchemaWithClient(ctx, httpClient, trimmed)
				if errors.Is(sErr, ErrPostingClosed) {
					res.Closed = true
					res.ClosedReason = sErr.Error()
					return res, nil
				}
			}
			if sErr != nil {
				return res, sErr
			}
		}
		res.Schema = schema
	}

	return res, nil
}

// FetchAshbySchema queries Ashby's public non-user GraphQL API for a posting's form fields.
func FetchAshbySchema(ctx context.Context, rawURL string) (*FormSchema, error) {
	return FetchAshbySchemaWithClient(ctx, nil, rawURL)
}

// FetchAshbySchemaWithClient queries Ashby's public non-user GraphQL API using the given HTTP client.
func FetchAshbySchemaWithClient(ctx context.Context, client *http.Client, rawURL string) (*FormSchema, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	m := ashbyPathRE.FindStringSubmatch(u.Path)
	if m == nil {
		return nil, fmt.Errorf("cannot extract Ashby board/job ID from %q", rawURL)
	}
	board, jobID := m[1], m[2]

	// Ashby's GraphQL schema exposes `field` as a JSON! scalar (requesting subfields is rejected).
	payload := map[string]any{
		"operationName": "ApiJobPosting",
		"variables": map[string]any{
			"organizationHostedJobsPageName": board,
			"jobPostingId":                   jobID,
		},
		"query": `query ApiJobPosting($organizationHostedJobsPageName: String!, $jobPostingId: String!) {
			jobPosting(organizationHostedJobsPageName: $organizationHostedJobsPageName, jobPostingId: $jobPostingId) {
				id
				title
				applicationForm {
					sections {
						title
						fieldEntries {
							isRequired
							field
						}
					}
				}
			}
		}`,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, AshbyGraphQLURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := defaultHTTPClient(client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return nil, fmt.Errorf("%w: ashby HTTP %d for %s/%s", ErrPostingClosed, resp.StatusCode, board, jobID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ashby graphql HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data struct {
			JobPosting *struct {
				Title           string `json:"title"`
				ApplicationForm struct {
					Sections []struct {
						FieldEntries []struct {
							IsRequired bool            `json:"isRequired"`
							Field      json.RawMessage `json:"field"`
						} `json:"fieldEntries"`
					} `json:"sections"`
				} `json:"applicationForm"`
			} `json:"jobPosting"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if parsed.Data.JobPosting == nil {
		if len(parsed.Errors) > 0 {
			return nil, fmt.Errorf("ashby graphql error: %s", parsed.Errors[0].Message)
		}
		return nil, fmt.Errorf("%w: ashby posting not found for %s/%s", ErrPostingClosed, board, jobID)
	}
	schema := &FormSchema{
		ATS:   "ashby",
		URL:   rawURL,
		Title: parsed.Data.JobPosting.Title,
	}
	for _, sec := range parsed.Data.JobPosting.ApplicationForm.Sections {
		for _, fe := range sec.FieldEntries {
			f, err := decodeAshbyField(fe.Field)
			if err != nil || (f.Path == "" && f.Title == "") {
				continue
			}
			var opts []string
			for _, sv := range f.SelectableValues {
				if sv.Label != "" {
					opts = append(opts, sv.Label)
				}
			}
			schema.Fields = append(schema.Fields, FormField{
				Path:     f.Path,
				Title:    f.Title,
				Type:     f.Type,
				Required: fe.IsRequired,
				Options:  opts,
			})
		}
	}
	return schema, nil
}

// FetchGreenhouseSchema queries Greenhouse's public Job Board API for posting questions.
func FetchGreenhouseSchema(ctx context.Context, rawURL string) (*FormSchema, error) {
	return FetchGreenhouseSchemaWithClient(ctx, nil, rawURL)
}

// FetchGreenhouseSchemaWithClient queries Greenhouse's public Job Board API using the given HTTP client.
func FetchGreenhouseSchemaWithClient(ctx context.Context, client *http.Client, rawURL string) (*FormSchema, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	board, jobID := extractGreenhouseBoardJob(u)
	if board == "" || jobID == "" {
		return nil, nil
	}
	apiURL := fmt.Sprintf("%s/%s/jobs/%s?questions=true", strings.TrimRight(GreenhouseAPIBase, "/"), url.PathEscape(board), url.PathEscape(jobID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := defaultHTTPClient(client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return nil, fmt.Errorf("%w: greenhouse boards api HTTP %d for %s/%s", ErrPostingClosed, resp.StatusCode, board, jobID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("greenhouse boards api HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Title     string `json:"title"`
		Questions []struct {
			Label    string `json:"label"`
			Required bool   `json:"required"`
			Fields   []struct {
				Name   string `json:"name"`
				Type   string `json:"type"`
				Values []struct {
					Label string `json:"label"`
				} `json:"values"`
			} `json:"fields"`
		} `json:"questions"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed); err != nil {
		return nil, err
	}
	schema := &FormSchema{ATS: "greenhouse", URL: rawURL, Title: parsed.Title}
	for _, q := range parsed.Questions {
		for _, f := range q.Fields {
			switch f.Name {
			case "first_name", "last_name", "email", "phone", "resume", "resume_text", "cover_letter", "cover_letter_text":
				continue
			}
			var opts []string
			for _, v := range f.Values {
				if v.Label != "" {
					opts = append(opts, v.Label)
				}
			}
			schema.Fields = append(schema.Fields, FormField{
				Path:     f.Name,
				Title:    q.Label,
				Type:     f.Type,
				Required: q.Required,
				Options:  opts,
			})
		}
	}
	return schema, nil
}

func extractGreenhouseBoardJob(u *url.URL) (board, jobID string) {
	if m := greenhousePathRE.FindStringSubmatch(u.Path); m != nil {
		return m[1], m[2]
	}
	q := u.Query()
	if forBoard, token := q.Get("for"), q.Get("token"); forBoard != "" && token != "" {
		return forBoard, token
	}
	return "", ""
}
