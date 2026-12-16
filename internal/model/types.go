package model

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

type RemoteMode string

const (
	RemoteRemote  RemoteMode = "remote"
	RemoteHybrid  RemoteMode = "hybrid"
	RemoteOnsite  RemoteMode = "onsite"
	RemoteUnknown RemoteMode = "unknown"
)

func IsValidRemote(s string) bool {
	switch RemoteMode(s) {
	case RemoteRemote, RemoteHybrid, RemoteOnsite, RemoteUnknown:
		return true
	}
	return false
}

type Status string

const (
	StatusNew          Status = "new"
	StatusSkipped      Status = "skipped"
	StatusShortlisted  Status = "shortlisted"
	StatusApplied      Status = "applied"
	StatusInterviewing Status = "interviewing"
	StatusOffer        Status = "offer"
	StatusRejected     Status = "rejected"
	StatusGhosted      Status = "ghosted"
	StatusWithdrawn    Status = "withdrawn"
	StatusClosed       Status = "closed"
)

var AllStatuses = []Status{
	StatusNew,
	StatusSkipped,
	StatusShortlisted,
	StatusApplied,
	StatusInterviewing,
	StatusOffer,
	StatusRejected,
	StatusGhosted,
	StatusWithdrawn,
	StatusClosed,
}

func IsValidStatus(s string) bool {
	for _, st := range AllStatuses {
		if string(st) == s {
			return true
		}
	}
	return false
}

// ActiveApplicationStatuses are statuses indicating an ongoing application process at a company.
var ActiveApplicationStatuses = []Status{
	StatusApplied,
	StatusInterviewing,
	StatusOffer,
}

// AppliedStatuses are statuses indicating the user has actually submitted an application.
var AppliedStatuses = []Status{
	StatusApplied,
	StatusInterviewing,
	StatusOffer,
	StatusRejected,
	StatusGhosted,
	StatusWithdrawn,
}

// OpenStatuses are statuses indicating a role is still active to consider.
var OpenStatuses = []Status{
	StatusNew,
	StatusShortlisted,
}

func IsActiveApplicationStatus(s Status) bool {
	for _, st := range ActiveApplicationStatuses {
		if st == s {
			return true
		}
	}
	return false
}

func IsAppliedStatus(s Status) bool {
	for _, st := range AppliedStatuses {
		if st == s {
			return true
		}
	}
	return false
}

func IsOpenStatus(s Status) bool {
	return s == StatusNew || s == StatusShortlisted
}

// StatusRank orders CRM progress when merging duplicate jobs.
func StatusRank(s Status) int {
	switch s {
	case StatusClosed:
		return 0
	case StatusNew:
		return 1
	case StatusSkipped:
		return 2
	case StatusShortlisted:
		return 3
	case StatusApplied:
		return 4
	case StatusGhosted:
		return 5
	case StatusWithdrawn:
		return 6
	case StatusRejected:
		return 7
	case StatusInterviewing:
		return 8
	case StatusOffer:
		return 9
	default:
		return -1
	}
}

type TabKey string

const (
	TabShortlisted TabKey = "shortlisted"
	TabReview      TabKey = "review"
	TabActive      TabKey = "active"
	TabRejected    TabKey = "rejected"
	TabSkipped     TabKey = "skipped"
	TabAll         TabKey = "all"
)

type TabDef struct {
	Key      TabKey   `json:"key"`
	Label    string   `json:"label"`
	Statuses []Status `json:"statuses"`
}

var Tabs = []TabDef{
	{Key: TabShortlisted, Label: "Shortlisted", Statuses: []Status{StatusShortlisted}},
	{Key: TabReview, Label: "To review", Statuses: []Status{StatusNew, StatusShortlisted}},
	{Key: TabActive, Label: "In progress", Statuses: []Status{StatusApplied, StatusInterviewing, StatusOffer}},
	{Key: TabRejected, Label: "Rejected / Ghosted", Statuses: []Status{StatusRejected, StatusGhosted, StatusWithdrawn, StatusClosed}},
	{Key: TabSkipped, Label: "Skipped", Statuses: []Status{StatusSkipped}},
	{Key: TabAll, Label: "All", Statuses: AllStatuses},
}

func FindTab(key string) (TabDef, bool) {
	for _, t := range Tabs {
		if string(t.Key) == key {
			return t, true
		}
	}
	return TabDef{}, false
}

// SourceCareersURL is the type of a Source whose Board is the URL of a careers page.
const SourceCareersURL = "careers-page"

// Source is a job board or careers page that `jobhunt scrape` reads.
type Source struct {
	ID            int64   `json:"id,omitempty"`
	Type          string  `json:"type"`
	Board         string  `json:"board"` // the company's name on its ATS, or a careers page URL
	Company       string  `json:"company,omitempty"`
	EU            bool    `json:"eu,omitempty"`          // Lever's EU instance
	FollowLinks   string  `json:"followLinks,omitempty"` // careers pages: regexp for links to read too
	MaxLinks      int     `json:"maxLinks,omitempty"`
	CompanyDomain string  `json:"companyDomain,omitempty"`
	Enabled       bool    `json:"enabled"`
	LastScrapedAt *string `json:"lastScrapedAt,omitempty"`
	LastCount     *int    `json:"lastCount,omitempty"`
	LastError     *string `json:"lastError,omitempty"`
}

// Key identifies a source. Boards are matched without regard to case.
func (s Source) Key() string { return s.Type + "/" + strings.ToLower(s.Board) }

// RawJob is the JSONL ingestion contract honored by all external collectors.
type RawJob struct {
	Source         string   `json:"source"`
	URL            string   `json:"url"`
	Title          string   `json:"title"`
	Company        string   `json:"company"`
	ExternalID     string   `json:"externalId,omitempty"`
	Location       string   `json:"location,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	Description    string   `json:"description,omitempty"`
	SalaryMin      *float64 `json:"salaryMin,omitempty"`
	SalaryMax      *float64 `json:"salaryMax,omitempty"`
	SalaryCurrency string   `json:"salaryCurrency,omitempty"`
	SalaryPeriod   string   `json:"salaryPeriod,omitempty"`
	PostedAt       string   `json:"postedAt,omitempty"`
	CompanyDomain  string   `json:"companyDomain,omitempty"`
	EmploymentType string   `json:"employmentType,omitempty"`
	ScrapedAt      string   `json:"scrapedAt,omitempty"`
}

type TriageResult struct {
	Score     int            `json:"score"`
	Verdict   string         `json:"verdict"`
	OneLiner  string         `json:"oneLiner"`
	Subscores map[string]int `json:"subscores,omitempty"`
	Pros      []string       `json:"pros,omitempty"`
	Cons      []string       `json:"cons,omitempty"`
	RedFlags  []string       `json:"redFlags,omitempty"`
}

type JobRow struct {
	ID             int64   `json:"id"`
	Fingerprint    string  `json:"fingerprint"`
	Company        string  `json:"company"`
	CompanyNorm    string  `json:"company_norm"`
	Title          string  `json:"title"`
	TitleNorm      string  `json:"title_norm"`
	Location       *string `json:"location"`
	LocationNorm   *string `json:"location_norm"`
	Remote         *string `json:"remote"`
	Description    *string `json:"description,omitempty"`
	SalaryMin      *float64 `json:"salary_min"`
	SalaryMax      *float64 `json:"salary_max"`
	SalaryCurrency *string  `json:"salary_currency"`
	SalaryPeriod   *string  `json:"salary_period"`
	CompanyDomain  *string  `json:"company_domain"`
	PrimaryURL     string   `json:"primary_url"`
	PostedAt       *string  `json:"posted_at"`
	FirstSeen      string   `json:"first_seen"`
	LastSeen       string   `json:"last_seen"`
	Status         Status   `json:"status"`
	Prefilter      *string  `json:"prefilter"`
	Score          *int     `json:"score"`
	TriageJSON     *string  `json:"triage_json,omitempty"`
	TriagedAt      *string  `json:"triaged_at"`
	TriageModel    *string  `json:"triage_model"`
	AppliedAt      *string  `json:"applied_at"`
	QueueRank      *int     `json:"queue_rank,omitempty"`
	UpdatedAt      string   `json:"updated_at"`
}

type JobEvent struct {
	ID     int64  `json:"id"`
	JobID  int64  `json:"job_id"`
	At     string `json:"at"`
	Kind   string `json:"kind"`
	Actor  string `json:"actor"`
	Detail string `json:"detail"`
}

type Sighting struct {
	ID         int64   `json:"id"`
	JobID      int64   `json:"job_id"`
	Source     string  `json:"source"`
	URL        string  `json:"url"`
	ExternalID *string `json:"external_id"`
	SeenAt     string  `json:"seen_at"`
}

type ApplicationRecord struct {
	JobID          int64   `json:"job_id"`
	ApplyURL       *string `json:"apply_url,omitempty"`
	ATSType        *string `json:"ats_type,omitempty"`
	EmailAlias     *string `json:"email_alias,omitempty"`
	SalaryAsk      *string `json:"salary_ask,omitempty"`
	CVVariant      *string `json:"cv_variant,omitempty"`
	FormSchemaJSON *string `json:"form_schema_json,omitempty"`
	AnswersJSON    *string `json:"answers_json,omitempty"`
	CoverLetter    *string `json:"cover_letter,omitempty"`
	Notes          *string `json:"notes,omitempty"`
	UpdatedAt      string  `json:"updated_at"`
}

type JobDetail struct {
	JobRow
	Triage      *TriageResult      `json:"triage"`
	Events      []JobEvent         `json:"events"`
	Sightings   []Sighting         `json:"sightings"`
	Application *ApplicationRecord `json:"application,omitempty"`
}

type RelatedJob struct {
	ID        int64   `json:"id"`
	Title     string  `json:"title"`
	Status    Status  `json:"status"`
	Score     *int    `json:"score"`
	AppliedAt *string `json:"applied_at"`
	UpdatedAt string  `json:"updated_at"`
	FirstSeen string  `json:"first_seen"`
}

type CompanyFlags struct {
	Prior  int `json:"prior"`
	Active int `json:"active"`
	Open   int `json:"open"`
}

type PipelineStats struct {
	Counts             map[Status]int `json:"counts"`
	Total              int            `json:"total"`
	AppliedLast7Days   int            `json:"appliedLast7Days"`
	AddedLast7Days     int            `json:"addedLast7Days"`
	TriagedCount       int            `json:"triagedCount"`
	AvgShortlistScore  *int           `json:"avgShortlistScore"`
	ActionableInbox    int            `json:"actionableInbox"`
	QueueCount         int            `json:"queueCount"`
	ExplicitQueueCount int            `json:"explicitQueueCount"`
}

type InboxItem struct {
	ID          int64   `json:"id"`
	MessageHash string  `json:"-"`
	JobID       int64   `json:"jobId"`
	Company     string  `json:"company"`
	Title       string  `json:"title"`
	JobStatus   Status  `json:"jobStatus"`
	Label       string  `json:"label"`       // next_step | rejected | received | unknown
	Confidence  string  `json:"confidence"`  // high | low
	Evidence    string  `json:"evidence"`    // <= 80 chars, never raw subject/body
	ReceivedAt  string  `json:"receivedAt"`
	Archived    bool    `json:"archived"`
	HasEmail    bool    `json:"hasEmail"`
	MatchedVia  string  `json:"matchedVia,omitempty"` // alias | company | platform
	ActionState string  `json:"actionState"`          // open | done | dismissed
	CreatedAt   string  `json:"createdAt"`
	ResolvedAt  *string `json:"resolvedAt"`
}

type ResolvedAnswer struct {
	Key      string `json:"key"`
	Question string `json:"question"`
	Value    any    `json:"value"`
}

// ResolveApplicationAnswers maps answers_json entries to human-readable questions using form_schema_json
// when available (supports Ashby sections, flat fields arrays, or direct key->question maps).
func ResolveApplicationAnswers(schemaJSON, answersJSON *string) ([]ResolvedAnswer, map[string]any) {
	if answersJSON == nil || strings.TrimSpace(*answersJSON) == "" {
		return nil, nil
	}
	var rawAnswers map[string]any
	if err := json.Unmarshal([]byte(*answersJSON), &rawAnswers); err != nil || len(rawAnswers) == 0 {
		return nil, nil
	}
	titles := make(map[string]string)
	order := make(map[string]int)
	seq := 0
	recordField := func(path, title string) {
		path = strings.TrimSpace(path)
		title = strings.TrimSpace(title)
		if path == "" {
			return
		}
		if _, seen := order[path]; !seen {
			order[path] = seq
			seq++
		}
		if title != "" {
			titles[path] = title
		}
	}
	if schemaJSON != nil && strings.TrimSpace(*schemaJSON) != "" {
		var raw any
		if err := json.Unmarshal([]byte(*schemaJSON), &raw); err == nil {
			var walk func(v any)
			walk = func(v any) {
				switch node := v.(type) {
				case map[string]any:
					if f, ok := node["field"].(map[string]any); ok {
						p, _ := f["path"].(string)
						t, _ := f["title"].(string)
						recordField(p, t)
					}
					if p, ok := node["path"].(string); ok {
						t, _ := node["title"].(string)
						if t == "" {
							t, _ = node["label"].(string)
						}
						recordField(p, t)
					}
					if id, ok := node["id"].(string); ok {
						if t, ok := node["label"].(string); ok && t != "" {
							recordField(id, t)
						} else if t, ok := node["title"].(string); ok && t != "" {
							recordField(id, t)
						}
					}
					for _, key := range []string{"sections", "fieldEntries", "fields", "questions", "applicationForm"} {
						if child, exists := node[key]; exists {
							walk(child)
						}
					}
				case []any:
					for _, item := range node {
						walk(item)
					}
				}
			}
			walk(raw)
		}
	}

	keys := make([]string, 0, len(rawAnswers))
	for k := range rawAnswers {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		oi, okI := order[keys[i]]
		oj, okJ := order[keys[j]]
		if okI && okJ && oi != oj {
			return oi < oj
		}
		if okI != okJ {
			return okI
		}
		return keys[i] < keys[j]
	})

	resolved := make([]ResolvedAnswer, 0, len(keys))
	for _, k := range keys {
		q := titles[k]
		if q == "" {
			q = k
		}
		resolved = append(resolved, ResolvedAnswer{Key: k, Question: q, Value: rawAnswers[k]})
	}
	return resolved, rawAnswers
}

func FormatSalary(min, max *float64, currency, period *string) string {
	if min == nil && max == nil {
		return ""
	}
	cur := ""
	if currency != nil {
		switch *currency {
		case "EUR":
			cur = "€"
		case "USD":
			cur = "$"
		case "GBP":
			cur = "£"
		case "":
			cur = ""
		default:
			cur = *currency + " "
		}
	}
	fmtVal := func(n *float64) string {
		if n == nil {
			return "?"
		}
		if *n >= 1000 {
			return fmt.Sprintf("%dk", int(math.Round(*n/1000)))
		}
		return fmt.Sprintf("%d", int(math.Round(*n)))
	}
	suffix := ""
	if period != nil {
		switch *period {
		case "year":
			suffix = "/yr"
		case "month":
			suffix = "/mo"
		case "hour":
			suffix = "/hr"
		}
	}
	if min != nil && max != nil && *min == *max {
		return cur + fmtVal(min) + suffix
	}
	return cur + fmtVal(min) + "–" + fmtVal(max) + suffix
}
