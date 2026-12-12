package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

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
					IsRequired bool `json:"isRequired"`
					Field      struct {
						Path             string `json:"path"`
						Title            string `json:"title"`
						Type             string `json:"type"`
						SelectableValues []struct {
							Label string `json:"label"`
						} `json:"selectableValues"`
					} `json:"field"`
				} `json:"fieldEntries"`
			} `json:"sections"`
		} `json:"applicationForm"`
	}
	if err := json.Unmarshal([]byte(raw), &ashby); err == nil && len(ashby.ApplicationForm.Sections) > 0 {
		out := &FormSchema{ATS: "ashby"}
		for _, sec := range ashby.ApplicationForm.Sections {
			for _, fe := range sec.FieldEntries {
				var opts []string
				for _, sv := range fe.Field.SelectableValues {
					if sv.Label != "" {
						opts = append(opts, sv.Label)
					}
				}
				out.Fields = append(out.Fields, FormField{
					Path:     fe.Field.Path,
					Title:    fe.Field.Title,
					Type:     fe.Field.Type,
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
	ashbyPathRE      = regexp.MustCompile(`^/([^/]+)/([0-9a-fA-F-]{10,})(?:/.*)?$`)
	greenhousePathRE = regexp.MustCompile(`^/([^/]+)/jobs/(\d+)`)
)

// FetchFormSchema fetches the public application form schema for supported ATS platforms (Ashby, Greenhouse).
func FetchFormSchema(ctx context.Context, rawURL string) (*FormSchema, error) {
	ats := DetectATS(rawURL)
	switch ats {
	case "ashby":
		return FetchAshbySchema(ctx, rawURL)
	case "greenhouse":
		return FetchGreenhouseSchema(ctx, rawURL)
	default:
		return nil, nil
	}
}

// FetchAshbySchema queries Ashby's public non-user GraphQL API for a posting's form fields.
func FetchAshbySchema(ctx context.Context, rawURL string) (*FormSchema, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	m := ashbyPathRE.FindStringSubmatch(u.Path)
	if m == nil {
		return nil, fmt.Errorf("cannot extract Ashby board/job ID from %q", rawURL)
	}
	board, jobID := m[1], m[2]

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
							field {
								path
								title
								type
								selectableValues { label value }
							}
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://jobs.ashbyhq.com/api/non-user-graphql?op=ApiJobPosting", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ashby graphql HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data struct {
			JobPosting *struct {
				Title           string `json:"title"`
				ApplicationForm struct {
					Sections []struct {
						FieldEntries []struct {
							IsRequired bool `json:"isRequired"`
							Field      struct {
								Path             string `json:"path"`
								Title            string `json:"title"`
								Type             string `json:"type"`
								SelectableValues []struct {
									Label string `json:"label"`
								} `json:"selectableValues"`
							} `json:"field"`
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
		return nil, fmt.Errorf("ashby posting not found for %s/%s", board, jobID)
	}
	schema := &FormSchema{
		ATS:   "ashby",
		URL:   rawURL,
		Title: parsed.Data.JobPosting.Title,
	}
	for _, sec := range parsed.Data.JobPosting.ApplicationForm.Sections {
		for _, fe := range sec.FieldEntries {
			var opts []string
			for _, sv := range fe.Field.SelectableValues {
				if sv.Label != "" {
					opts = append(opts, sv.Label)
				}
			}
			schema.Fields = append(schema.Fields, FormField{
				Path:     fe.Field.Path,
				Title:    fe.Field.Title,
				Type:     fe.Field.Type,
				Required: fe.IsRequired,
				Options:  opts,
			})
		}
	}
	return schema, nil
}

// FetchGreenhouseSchema queries Greenhouse's public Job Board API for posting questions.
func FetchGreenhouseSchema(ctx context.Context, rawURL string) (*FormSchema, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	m := greenhousePathRE.FindStringSubmatch(u.Path)
	if m == nil {
		return nil, nil
	}
	board, jobID := m[1], m[2]
	apiURL := fmt.Sprintf("https://boards-api.greenhouse.io/v1/boards/%s/jobs/%s?questions=true", url.PathEscape(board), url.PathEscape(jobID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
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
