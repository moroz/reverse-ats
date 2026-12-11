package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/inbox"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
	"github.com/moroz/reverse-ats/internal/store"
)

type Options struct {
	Host         string
	Port         int
	CVNamePrefix string
	Version      string
	Paths        config.Paths
	StaticFS     fs.FS
	TimeZone     *time.Location
}

type Server struct {
	store        *store.Store
	opts         Options
	allowedHosts map[string]bool
	enforceHost  bool
	loc          *time.Location
	mux          *http.ServeMux
}

func New(st *store.Store, opts Options) *Server {
	if opts.Host == "" {
		opts.Host = "127.0.0.1"
	}
	if opts.CVNamePrefix == "" {
		opts.CVNamePrefix = "CV"
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	loc := opts.TimeZone
	if loc == nil {
		loc = time.Local
	}

	s := &Server{
		store:        st,
		opts:         opts,
		allowedHosts: make(map[string]bool),
		loc:          loc,
		mux:          http.NewServeMux(),
	}

	isLoopback := opts.Host == "127.0.0.1" || opts.Host == "localhost" || opts.Host == "::1"
	if isLoopback && opts.Port > 0 {
		s.enforceHost = true
		p := strconv.Itoa(opts.Port)
		s.allowedHosts["127.0.0.1:"+p] = true
		s.allowedHosts["localhost:"+p] = true
		s.allowedHosts["[::1]:"+p] = true
	} else if opts.Port > 0 && opts.Host != "0.0.0.0" && opts.Host != "::" {
		s.enforceHost = true
		p := strconv.Itoa(opts.Port)
		s.allowedHosts[opts.Host+":"+p] = true
		s.allowedHosts["127.0.0.1:"+p] = true
		s.allowedHosts["localhost:"+p] = true
	}

	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")

		if s.enforceHost && !s.allowedHosts[r.Host] {
			http.Error(w, "Misdirected request", http.StatusMisdirectedRequest)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				if u, err := url.Parse(origin); err != nil || (s.enforceHost && !s.allowedHosts[u.Host]) || (!s.enforceHost && u.Host != r.Host) {
					writeJSONError(w, http.StatusForbidden, "Forbidden cross-origin request")
					return
				}
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/meta", s.handleMeta)
	s.mux.HandleFunc("GET /api/stats", s.handleStats)
	s.mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	s.mux.HandleFunc("POST /api/jobs", s.handleCreateJob)
	s.mux.HandleFunc("POST /api/jobs/bulk-status", s.handleBulkStatus)
	s.mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	s.mux.HandleFunc("PATCH /api/jobs/{id}/status", s.handleUpdateStatus)
	s.mux.HandleFunc("POST /api/jobs/{id}/notes", s.handleAddNote)
	s.mux.HandleFunc("GET /api/pipeline", s.handlePipeline)
	s.mux.HandleFunc("GET /api/shortlist.md", s.handleShortlistMD)
	s.mux.HandleFunc("POST /api/ingest", s.handleIngest)
	s.mux.HandleFunc("GET /api/inbox", s.handleInboxDashboard)
	s.mux.HandleFunc("PATCH /api/inbox/{id}", s.handleResolveInboxItem)
	s.mux.HandleFunc("POST /api/inbox/scan", s.handleInboxScan)
	s.mux.HandleFunc("/", s.handleSPA)
}

// --- View models (matching React SPA contract) ---

type JobListView struct {
	ID                int64   `json:"id"`
	Company           string  `json:"company"`
	Title             string  `json:"title"`
	Location          *string `json:"location"`
	Remote            *string `json:"remote"`
	Salary            string  `json:"salary"`
	Status            string  `json:"status"`
	Score             *int    `json:"score"`
	Verdict           *string `json:"verdict"`
	OneLiner          *string `json:"oneLiner"`
	URL               *string `json:"url"`
	Seen              string  `json:"seen"`
	SeenRel           string  `json:"seenRel"`
	Posted            string  `json:"posted"`
	UpdatedRel        string  `json:"updatedRel"`
	Applied           *string `json:"applied"`
	DaysInStage       *int    `json:"daysInStage"`
	PriorApplications int     `json:"priorApplications"`
	OtherOpenRoles    int     `json:"otherOpenRoles"`
}

type RelatedJobView struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Score  *int   `json:"score"`
	When   string `json:"when"`
}

type EventView struct {
	ID     int64  `json:"id"`
	At     string `json:"at"`
	AtRel  string `json:"atRel"`
	Kind   string `json:"kind"`
	Actor  string `json:"actor"`
	Detail string `json:"detail"`
}

type SightingView struct {
	ID     int64   `json:"id"`
	Source string  `json:"source"`
	URL    *string `json:"url"`
	RawURL string  `json:"rawUrl"`
	Seen   string  `json:"seen"`
}

type SalaryRaw struct {
	Min      *float64 `json:"min"`
	Max      *float64 `json:"max"`
	Currency *string  `json:"currency"`
	Period   *string  `json:"period"`
}

type RelatedGroupView struct {
	Prior []RelatedJobView `json:"prior"`
	Open  []RelatedJobView `json:"open"`
}

type JobDetailView struct {
	JobListView
	Description *string             `json:"description"`
	Triage      *model.TriageResult `json:"triage"`
	TriageModel *string             `json:"triageModel"`
	TriagedAt   string              `json:"triagedAt"`
	SalaryRaw   SalaryRaw           `json:"salaryRaw"`
	Events      []EventView         `json:"events"`
	Sightings   []SightingView      `json:"sightings"`
	Related     RelatedGroupView    `json:"related"`
}

func (s *Server) parseTime(iso string) (time.Time, bool) {
	if iso == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, iso); err == nil {
			return t.In(s.loc), true
		}
	}
	return time.Time{}, false
}

func (s *Server) formatDate(iso string) string {
	t, ok := s.parseTime(iso)
	if !ok {
		return "—"
	}
	return t.Format("2006-01-02")
}

func (s *Server) formatDateTime(iso string) string {
	t, ok := s.parseTime(iso)
	if !ok {
		return "—"
	}
	return t.Format("2006-01-02 15:04")
}

func (s *Server) daysSince(iso string) *int {
	t, ok := s.parseTime(iso)
	if !ok {
		return nil
	}
	now := time.Now().In(s.loc)
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC)
	day := time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC)
	days := int(today.Sub(day).Hours() / 24)
	return &days
}

func (s *Server) formatRelativeDay(iso string) string {
	dPtr := s.daysSince(iso)
	if dPtr == nil {
		return "—"
	}
	d := *dPtr
	switch {
	case d <= 0:
		return "today"
	case d == 1:
		return "1d ago"
	default:
		return fmt.Sprintf("%dd ago", d)
	}
}

func strPtrIfNotEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (s *Server) toListViews(rows []model.JobRow) ([]JobListView, error) {
	norms := make([]string, len(rows))
	for i, r := range rows {
		norms[i] = r.CompanyNorm
	}
	flags, err := s.store.GetCompanyFlags(norms)
	if err != nil {
		return nil, err
	}
	out := make([]JobListView, len(rows))
	for i, j := range rows {
		f := flags[j.CompanyNorm]
		selfOpen := 0
		if model.IsOpenStatus(j.Status) {
			selfOpen = 1
		}
		selfPrior := 0
		if model.IsAppliedStatus(j.Status) {
			selfPrior = 1
		}
		tr := store.ParseTriageJSON(j.TriageJSON)
		var verdict, oneLiner *string
		if tr != nil {
			verdict = strPtrIfNotEmpty(tr.Verdict)
			oneLiner = strPtrIfNotEmpty(tr.OneLiner)
		}
		posted := "—"
		if j.PostedAt != nil && *j.PostedAt != "" {
			posted = s.formatDate(*j.PostedAt)
		}
		var applied *string
		if j.AppliedAt != nil && *j.AppliedAt != "" {
			a := s.formatDate(*j.AppliedAt)
			applied = &a
		}
		stageRef := j.UpdatedAt
		if j.Status == model.StatusApplied && j.AppliedAt != nil && *j.AppliedAt != "" {
			stageRef = *j.AppliedAt
		}
		out[i] = JobListView{
			ID:                j.ID,
			Company:           j.Company,
			Title:             j.Title,
			Location:          j.Location,
			Remote:            j.Remote,
			Salary:            model.FormatSalary(j.SalaryMin, j.SalaryMax, j.SalaryCurrency, j.SalaryPeriod),
			Status:            string(j.Status),
			Score:             j.Score,
			Verdict:           verdict,
			OneLiner:          oneLiner,
			URL:               strPtrIfNotEmpty(normalize.SafeHTTPURL(j.PrimaryURL)),
			Seen:              s.formatDate(j.FirstSeen),
			SeenRel:           s.formatRelativeDay(j.FirstSeen),
			Posted:            posted,
			UpdatedRel:        s.formatRelativeDay(j.UpdatedAt),
			Applied:           applied,
			DaysInStage:       s.daysSince(stageRef),
			PriorApplications: max(0, f.Prior-selfPrior),
			OtherOpenRoles:    max(0, f.Open-selfOpen),
		}
	}
	return out, nil
}

func (s *Server) buildDetailView(id int64) (*JobDetailView, error) {
	d, err := s.store.GetJobDetail(id)
	if err != nil || d == nil {
		return nil, err
	}
	baseSlice, err := s.toListViews([]model.JobRow{d.JobRow})
	if err != nil {
		return nil, err
	}
	prior, open, err := s.store.GetRelatedCompanyJobs(d.CompanyNorm, d.ID)
	if err != nil {
		return nil, err
	}
	mapRel := func(list []model.RelatedJob) []RelatedJobView {
		res := make([]RelatedJobView, len(list))
		for i, r := range list {
			when := r.UpdatedAt
			if r.AppliedAt != nil && *r.AppliedAt != "" {
				when = *r.AppliedAt
			} else if when == "" {
				when = r.FirstSeen
			}
			res[i] = RelatedJobView{
				ID: r.ID, Title: r.Title, Status: string(r.Status), Score: r.Score, When: s.formatDate(when),
			}
		}
		return res
	}
	evViews := make([]EventView, len(d.Events))
	for i, e := range d.Events {
		evViews[i] = EventView{
			ID: e.ID, At: s.formatDateTime(e.At), AtRel: s.formatRelativeDay(e.At),
			Kind: e.Kind, Actor: e.Actor, Detail: e.Detail,
		}
	}
	sgViews := make([]SightingView, len(d.Sightings))
	for i, sg := range d.Sightings {
		sgViews[i] = SightingView{
			ID: sg.ID, Source: sg.Source, URL: strPtrIfNotEmpty(normalize.SafeHTTPURL(sg.URL)),
			RawURL: sg.URL, Seen: s.formatDateTime(sg.SeenAt),
		}
	}
	triagedAt := "—"
	if d.TriagedAt != nil && *d.TriagedAt != "" {
		triagedAt = s.formatDateTime(*d.TriagedAt)
	}
	return &JobDetailView{
		JobListView: baseSlice[0],
		Description: d.Description,
		Triage:      d.Triage,
		TriageModel: d.TriageModel,
		TriagedAt:   triagedAt,
		SalaryRaw:   SalaryRaw{Min: d.SalaryMin, Max: d.SalaryMax, Currency: d.SalaryCurrency, Period: d.SalaryPeriod},
		Events:      evViews,
		Sightings:   sgViews,
		Related:     RelatedGroupView{Prior: mapRel(prior), Open: mapRel(open)},
	}, nil
}

// --- Handlers ---

func (s *Server) handleMeta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"cvNamePrefix": s.opts.CVNamePrefix,
		"backend":      string(s.store.Backend),
		"version":      s.opts.Version,
	})
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	stats, err := s.store.GetStats()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tabs, err := s.store.GetTabCounts()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"counts":            stats.Counts,
		"total":             stats.Total,
		"appliedLast7Days":  stats.AppliedLast7Days,
		"addedLast7Days":    stats.AddedLast7Days,
		"triagedCount":      stats.TriagedCount,
		"avgShortlistScore": stats.AvgShortlistScore,
		"actionableInbox":   stats.ActionableInbox,
		"tabs":              tabs,
	})
}

func parseListFilters(q url.Values) store.ListJobsFilter {
	tab := model.TabShortlisted
	if t, ok := model.FindTab(q.Get("tab")); ok {
		tab = t.Key
	}
	var st model.Status
	if sr := q.Get("status"); model.IsValidStatus(sr) {
		st = model.Status(sr)
	}
	minScore, _ := strconv.Atoi(q.Get("minScore"))
	if minScore < 0 {
		minScore = 0
	}
	if minScore > 100 {
		minScore = 100
	}
	remote := q.Get("remote")
	if remote != "all" && remote != "remote" && remote != "hybrid" && remote != "onsite" {
		remote = ""
	}
	sortKey := store.SortKey(q.Get("sort"))
	switch sortKey {
	case store.SortScore, store.SortCompany, store.SortTitle, store.SortStatus,
		store.SortSalary, store.SortUpdated, store.SortPosted, store.SortNewest:
	default:
		sortKey = ""
	}
	dir := store.SortDir(q.Get("dir"))
	if dir != store.DirAsc && dir != store.DirDesc {
		dir = ""
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	offset := (page - 1) * limit
	if offRaw := q.Get("offset"); offRaw != "" {
		if o, err := strconv.Atoi(offRaw); err == nil && o >= 0 {
			offset = o
		}
	}
	search := normalize.TruncateRunes(q.Get("q"), 200)
	return store.ListJobsFilter{
		Tab:      tab,
		Status:   st,
		Query:    search,
		MinScore: minScore,
		Remote:   remote,
		Sort:     sortKey,
		Dir:      dir,
		Limit:    limit,
		Offset:   offset,
	}
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	f := parseListFilters(r.URL.Query())
	rows, total, err := s.store.ListJobsPage(f)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	views, err := s.toListViews(rows)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  views,
		"total":  total,
		"offset": f.Offset,
		"limit":  f.Limit,
	})
}

var curCodeRE = regexp.MustCompile(`^[A-Z]{3}$`)

func parseOptionalFloat(v any) (*float64, bool) {
	if v == nil || v == "" {
		return nil, true
	}
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case json.Number:
		var err error
		f, err = n.Float64()
		if err != nil {
			return nil, false
		}
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return nil, true
		}
		var err error
		f, err = strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, false
		}
	default:
		return nil, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f >= 1e8 {
		return nil, false
	}
	return &f, true
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONMap(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Expected a JSON object")
		return
	}
	strField := func(k string, maxLen int) string {
		v, _ := body[k].(string)
		v = strings.TrimSpace(v)
		if len([]rune(v)) > maxLen {
			v = string([]rune(v)[:maxLen])
		}
		return v
	}
	rawURL := strField("url", 2000)
	company := strField("company", 200)
	title := strField("title", 300)
	if rawURL == "" || company == "" || title == "" {
		writeJSONError(w, http.StatusBadRequest, "url, company and title are required")
		return
	}
	if normalize.SafeHTTPURL(rawURL) == "" {
		writeJSONError(w, http.StatusBadRequest, "url must be an http(s) URL")
		return
	}
	remote := strField("remote", 20)
	if remote != "" && !model.IsValidRemote(remote) {
		writeJSONError(w, http.StatusBadRequest, "Invalid remote mode")
		return
	}
	status := strField("status", 20)
	if status != "" && !model.IsValidStatus(status) {
		writeJSONError(w, http.StatusBadRequest, "Invalid status")
		return
	}
	salMin, ok1 := parseOptionalFloat(body["salaryMin"])
	salMax, ok2 := parseOptionalFloat(body["salaryMax"])
	if !ok1 || !ok2 {
		writeJSONError(w, http.StatusBadRequest, "Salary must be a non-negative number")
		return
	}
	if salMin != nil && salMax != nil && *salMin > *salMax {
		writeJSONError(w, http.StatusBadRequest, "Salary min exceeds max")
		return
	}
	salCur := strings.ToUpper(strField("salaryCurrency", 3))
	if salCur != "" && !curCodeRE.MatchString(salCur) {
		writeJSONError(w, http.StatusBadRequest, "Currency must be a 3-letter code")
		return
	}
	salPeriod := strField("salaryPeriod", 10)
	if salPeriod != "" && salPeriod != "year" && salPeriod != "month" && salPeriod != "hour" {
		writeJSONError(w, http.StatusBadRequest, "Invalid salary period")
		return
	}

	id, merged, err := s.store.CreateManualJob(store.CreateManualJobInput{
		URL:            rawURL,
		Company:        company,
		Title:          title,
		Location:       strField("location", 200),
		Remote:         remote,
		Status:         model.Status(status),
		SalaryMin:      salMin,
		SalaryMax:      salMax,
		SalaryCurrency: salCur,
		SalaryPeriod:   salPeriod,
		Description:    strField("description", 40000),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	code := http.StatusCreated
	if merged {
		code = http.StatusOK
	}
	writeJSON(w, code, map[string]any{"id": id, "merged": merged})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "id must be a positive integer")
		return
	}
	detail, err := s.buildDetailView(id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if detail == nil {
		writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "id must be a positive integer")
		return
	}
	body, err := readJSONMap(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Expected a JSON object")
		return
	}
	st, _ := body["status"].(string)
	if !model.IsValidStatus(st) {
		writeJSONError(w, http.StatusBadRequest, "status must be a valid status")
		return
	}
	var note string
	if rawNote, exists := body["note"]; exists && rawNote != nil {
		strNote, ok := rawNote.(string)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "note must be a string")
			return
		}
		note = normalize.TruncateRunes(strNote, 2000)
	}
	if err := s.store.SetStatus(id, model.Status(st), "you", note); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail, err := s.buildDetailView(id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleAddNote(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "id must be a positive integer")
		return
	}
	body, err := readJSONMap(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Expected a JSON object")
		return
	}
	text, _ := body["text"].(string)
	if strings.TrimSpace(text) == "" {
		writeJSONError(w, http.StatusBadRequest, "text must be a non-empty string")
		return
	}
	if err := s.store.AddJobNote(id, text, "you"); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail, err := s.buildDetailView(id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *Server) handleBulkStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs    []int64 `json:"ids"`
		Status string  `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Expected a JSON object")
		return
	}
	if !model.IsValidStatus(body.Status) {
		writeJSONError(w, http.StatusBadRequest, "status must be a valid status")
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > 1000 {
		writeJSONError(w, http.StatusBadRequest, "ids must be 1–1000 job ids")
		return
	}
	for _, id := range body.IDs {
		if id <= 0 {
			writeJSONError(w, http.StatusBadRequest, "ids must be positive integers")
			return
		}
	}
	updated, err := s.store.BulkUpdateStatus(body.IDs, model.Status(body.Status), "you")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": updated})
}

func (s *Server) handlePipeline(w http.ResponseWriter, r *http.Request) {
	showClosed := r.URL.Query().Get("closed") == "1" || r.URL.Query().Get("closed") == "true"
	stages := []model.Status{model.StatusShortlisted, model.StatusApplied, model.StatusInterviewing, model.StatusOffer}
	if showClosed {
		stages = append(stages, model.StatusRejected, model.StatusGhosted)
	}
	type column struct {
		Status string        `json:"status"`
		Total  int           `json:"total"`
		Items  []JobListView `json:"items"`
	}
	cols := make([]column, 0, len(stages))
	for _, st := range stages {
		sortKey := store.SortUpdated
		if st == model.StatusShortlisted {
			sortKey = store.SortScore
		}
		rows, total, err := s.store.ListJobsPage(store.ListJobsFilter{
			Status: st,
			Sort:   sortKey,
			Dir:    store.DirDesc,
			Limit:  200,
		})
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		views, err := s.toListViews(rows)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		cols = append(cols, column{Status: string(st), Total: total, Items: views})
	}
	writeJSON(w, http.StatusOK, map[string]any{"columns": cols, "showClosed": showClosed})
}

func (s *Server) handleShortlistMD(w http.ResponseWriter, r *http.Request) {
	md, err := s.store.RenderShortlistMarkdown()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Has("download") {
		fname := fmt.Sprintf("shortlist-%s.md", time.Now().In(s.loc).Format("2006-01-02"))
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	}
	_, _ = io.WriteString(w, md)
}

// handleIngest accepts either a JSON array of RawJob objects or NDJSON/JSONL lines,
// enabling external proprietary collectors to push offers directly into the running ATS.
func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	limited := io.LimitReader(r.Body, 32<<20)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "ndjson") || strings.Contains(ct, "jsonl") || strings.Contains(ct, "text/plain") {
		stats, err := ingest.IngestReader(s.store, limited, "http")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, stats)
		return
	}
	rawBytes, err := io.ReadAll(limited)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	trimmed := strings.TrimSpace(string(rawBytes))
	if strings.HasPrefix(trimmed, "[") {
		var items []map[string]any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&items); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON array")
			return
		}
		stats, err := ingest.IngestMaps(s.store, items)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, stats)
		return
	}
	stats, err := ingest.IngestReader(s.store, strings.NewReader(trimmed), "http")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

type InboxItemView struct {
	ID          int64  `json:"id"`
	JobID       int64  `json:"jobId"`
	Company     string `json:"company"`
	Title       string `json:"title"`
	JobStatus   string `json:"jobStatus"`
	Label       string `json:"label"`
	Confidence  string `json:"confidence"`
	Evidence    string `json:"evidence"`
	ReceivedAt  string `json:"receivedAt"`
	ReceivedRel string `json:"receivedRel"`
	Archived    bool   `json:"archived"`
	ActionState string `json:"actionState"`
}

func (s *Server) toInboxViews(items []model.InboxItem) []InboxItemView {
	out := make([]InboxItemView, len(items))
	for i, it := range items {
		out[i] = InboxItemView{
			ID:          it.ID,
			JobID:       it.JobID,
			Company:     it.Company,
			Title:       it.Title,
			JobStatus:   string(it.JobStatus),
			Label:       it.Label,
			Confidence:  it.Confidence,
			Evidence:    it.Evidence,
			ReceivedAt:  s.formatDateTime(it.ReceivedAt),
			ReceivedRel: s.formatRelativeDay(it.ReceivedAt),
			Archived:    it.Archived,
			ActionState: it.ActionState,
		}
	}
	return out
}

func (s *Server) handleInboxDashboard(w http.ResponseWriter, r *http.Request) {
	staleDays, _ := strconv.Atoi(r.URL.Query().Get("staleDays"))
	if staleDays <= 0 {
		staleDays = 14
	}
	openItems, err := s.store.ListInboxItems("open", 200)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	handledItems, err := s.store.ListInboxItems("handled", 200)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	staleRows, err := s.store.ListStaleAppliedJobs(staleDays, 50)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	staleViews, err := s.toListViews(staleRows)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	topRows, err := s.store.ListJobs(store.ListJobsFilter{
		Status: model.StatusShortlisted,
		Sort:   store.SortScore,
		Dir:    store.DirDesc,
		Limit:  8,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	topViews, err := s.toListViews(topRows)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	nextStepCount := 0
	needsReviewCount := 0
	for _, it := range openItems {
		if it.Label == string(inbox.LabelNextStep) {
			nextStepCount++
		} else {
			needsReviewCount++
		}
	}
	archivedCount := 0
	for _, it := range handledItems {
		if it.Archived {
			archivedCount++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"actionable":     s.toInboxViews(openItems),
		"handled":        s.toInboxViews(handledItems),
		"staleApplied":   staleViews,
		"topShortlisted": topViews,
		"counts": map[string]int{
			"open":         len(openItems),
			"nextStep":     nextStepCount,
			"needsReview":  needsReviewCount,
			"handled":      len(handledItems),
			"archived":     archivedCount,
			"staleApplied": len(staleViews),
		},
	})
}

func (s *Server) handleResolveInboxItem(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "id must be a positive integer")
		return
	}
	body, err := readJSONMap(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Expected a JSON object")
		return
	}
	state, _ := body["actionState"].(string)
	if state == "" {
		state = "done"
	}
	var jobStatus model.Status
	if rawSt, ok := body["jobStatus"].(string); ok && rawSt != "" {
		if !model.IsValidStatus(rawSt) {
			writeJSONError(w, http.StatusBadRequest, "jobStatus must be a valid status")
			return
		}
		jobStatus = model.Status(rawSt)
	}
	item, err := s.store.ResolveInboxItem(id, state, jobStatus)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Inbox item #%d not found", id))
			return
		}
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	views := s.toInboxViews([]model.InboxItem{*item})
	writeJSON(w, http.StatusOK, views[0])
}

func (s *Server) handleInboxScan(w http.ResponseWriter, r *http.Request) {
	paths := s.opts.Paths
	if paths.Home == "" {
		paths = config.ResolvePaths()
	}
	cfg, err := config.LoadInbox(paths)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sinceDays := 60
	dryRun := false
	if r.Body != nil {
		if body, err := readJSONMap(r); err == nil {
			if sd, ok := parseOptionalFloat(body["sinceDays"]); ok && sd != nil && *sd >= 1 && *sd <= 365 {
				sinceDays = int(*sd)
			}
			if dr, ok := body["dryRun"].(bool); ok {
				dryRun = dr
			}
			if arch, ok := body["archive"].(bool); ok {
				cfg.ArchiveHandled = arch
			}
		}
	}
	res, err := inbox.Scan(r.Context(), s.store, inbox.ScanOptions{
		InboxConfig: cfg,
		SinceDays:   sinceDays,
		DryRun:      dryRun,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONError(w, http.StatusNotFound, "Not found")
		return
	}
	if s.opts.StaticFS == nil {
		http.NotFound(w, r)
		return
	}
	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath != "" {
		if info, err := fs.Stat(s.opts.StaticFS, cleanPath); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleanPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.FileServer(http.FS(s.opts.StaticFS)).ServeHTTP(w, r)
			return
		}
	}
	// SPA client-route fallback -> index.html
	idx, err := fs.ReadFile(s.opts.StaticFS, "index.html")
	if err != nil {
		http.Error(w, "Web UI not built", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(idx)
}

// --- Helpers ---

func parseID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0
}

func readJSONMap(r *http.Request) (map[string]any, error) {
	var m map[string]any
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("null body")
	}
	return m, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
