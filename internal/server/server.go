package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/inbox"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/mailcrypto"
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
	Logger       *slog.Logger
	MailCipher   *mailcrypto.Cipher
}

type Server struct {
	store        *store.Store
	opts         Options
	allowedHosts map[string]bool
	enforceHost  bool
	loc          *time.Location
	logger       *slog.Logger
	mailCipher   *mailcrypto.Cipher
	echo         *echo.Echo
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
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	e := echo.New()
	e.Logger = logger

	s := &Server{
		store:        st,
		opts:         opts,
		allowedHosts: make(map[string]bool),
		loc:          loc,
		logger:       logger,
		mailCipher:   opts.MailCipher,
		echo:         e,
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

	e.HTTPErrorHandler = s.errorHandler
	e.Pre(s.securityGuardMiddleware)
	e.Use(middleware.Recover())
	e.Use(s.requestLoggerMiddleware())

	s.registerRoutes()
	return s
}

func (s *Server) Echo() *echo.Echo {
	return s.echo
}

func (s *Server) Handler() http.Handler {
	return s.echo
}

func (s *Server) securityGuardMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		h := c.Response().Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")

		r := c.Request()
		if s.enforceHost && !s.allowedHosts[r.Host] {
			s.logger.Warn("rejected foreign host header",
				slog.String("host", r.Host),
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
			)
			return c.String(http.StatusMisdirectedRequest, "Misdirected request\n")
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				if u, err := url.Parse(origin); err != nil || (s.enforceHost && !s.allowedHosts[u.Host]) || (!s.enforceHost && u.Host != r.Host) {
					s.logger.Warn("rejected cross-origin mutation",
						slog.String("origin", origin),
						slog.String("host", r.Host),
						slog.String("method", r.Method),
						slog.String("path", r.URL.Path),
					)
					return echo.NewHTTPError(http.StatusForbidden, "Forbidden cross-origin request")
				}
			}
		}
		return next(c)
	}
}

func (s *Server) requestLoggerMiddleware() echo.MiddlewareFunc {
	mw, err := middleware.RequestLoggerConfig{
		LogMethod:   true,
		LogURIPath:  true,
		LogStatus:   true,
		LogLatency:  true,
		LogRemoteIP: true,
		HandleError: true,
		LogValuesFunc: func(c *echo.Context, v middleware.RequestLoggerValues) error {
			level := slog.LevelInfo
			if v.Status >= http.StatusInternalServerError {
				level = slog.LevelError
			} else if v.Status >= http.StatusBadRequest {
				level = slog.LevelWarn
			} else if strings.HasPrefix(v.URIPath, "/assets/") {
				level = slog.LevelDebug
			}

			attrs := []slog.Attr{
				slog.String("method", v.Method),
				slog.String("path", v.URIPath),
				slog.Int("status", v.Status),
				slog.Duration("latency", v.Latency),
				slog.String("remote_ip", v.RemoteIP),
			}
			if v.Error != nil {
				attrs = append(attrs, slog.Any("err", v.Error))
			}

			msg := "http request"
			if v.Error != nil && v.Status >= http.StatusInternalServerError {
				msg = "http request error"
			}
			c.Logger().LogAttrs(context.Background(), level, msg, attrs...)
			return nil
		},
	}.ToMiddleware()
	if err != nil {
		panic(fmt.Sprintf("invalid request logger config: %v", err))
	}
	return mw
}

func (s *Server) errorHandler(c *echo.Context, err error) {
	if resp, uErr := echo.UnwrapResponse(c.Response()); uErr == nil && resp.Committed {
		return
	}

	code := http.StatusInternalServerError
	msg := http.StatusText(code)

	var he *echo.HTTPError
	if errors.As(err, &he) {
		code = he.Code
		if he.Message != "" {
			msg = he.Message
		} else {
			msg = http.StatusText(code)
		}
	} else {
		var sc echo.HTTPStatusCoder
		if errors.As(err, &sc) {
			code = sc.StatusCode()
			msg = http.StatusText(code)
		}
	}

	if code >= http.StatusInternalServerError {
		c.Logger().Error("internal server error",
			slog.String("method", c.Request().Method),
			slog.String("path", c.Request().URL.Path),
			slog.Int("status", code),
			slog.Any("err", err),
		)
	}

	c.Response().Header().Set("Cache-Control", "no-store")
	if c.Request().Method == http.MethodHead {
		_ = c.NoContent(code)
		return
	}
	_ = c.JSON(code, map[string]string{"error": msg})
}

func noStoreMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		return next(c)
	}
}

func (s *Server) registerRoutes() {
	api := s.echo.Group("/api", noStoreMiddleware)
	api.GET("/meta", s.handleMeta)
	api.GET("/stats", s.handleStats)
	api.GET("/next", s.handleNextQueue)
	api.GET("/jobs", s.handleListJobs)
	api.POST("/jobs", s.handleCreateJob)
	api.POST("/jobs/bulk-status", s.handleBulkStatus)
	api.GET("/jobs/:id", s.handleGetJob)
	api.PUT("/jobs/:id/application", s.handleUpsertApplication)
	api.PATCH("/jobs/:id/application", s.handleUpsertApplication)
	api.PATCH("/jobs/:id/status", s.handleUpdateStatus)
	api.POST("/jobs/:id/notes", s.handleAddNote)
	api.GET("/pipeline", s.handlePipeline)
	api.GET("/shortlist.md", s.handleShortlistMD)
	api.POST("/ingest", s.handleIngest)
	api.GET("/inbox", s.handleInboxDashboard)
	api.GET("/inbox/:id/email", s.handleGetInboxEmail)
	api.PATCH("/inbox/:id", s.handleResolveInboxItem)
	api.POST("/inbox/scan", s.handleInboxScan)
	api.POST("/inbox/reclassify", s.handleInboxReclassify)
	api.POST("/sync", s.handleSync)

	s.echo.RouteNotFound("/api/*", func(c *echo.Context) error {
		return echo.NewHTTPError(http.StatusNotFound, "Not found")
	})

	s.echo.GET("/", s.handleSPA)
	s.echo.HEAD("/", s.handleSPA)
	s.echo.GET("/*", s.handleSPA)
	s.echo.HEAD("/*", s.handleSPA)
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

type ApplicationView struct {
	ApplyURL    *string                `json:"applyUrl"`
	ATSType     *string                `json:"atsType"`
	EmailAlias  *string                `json:"emailAlias"`
	SalaryAsk   *string                `json:"salaryAsk"`
	CVVariant   *string                `json:"cvVariant"`
	CoverLetter *string                `json:"coverLetter"`
	Notes       *string                `json:"notes"`
	Answers     []model.ResolvedAnswer `json:"answers"`
	AnswersRaw  map[string]any         `json:"answersRaw,omitempty"`
	UpdatedAt   string                 `json:"updatedAt"`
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
	Emails      []InboxItemView     `json:"emails"`
	Application *ApplicationView    `json:"application"`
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
	jobEmails, err := s.store.ListJobInboxItems(d.ID)
	if err != nil {
		return nil, err
	}
	var appView *ApplicationView
	if d.Application != nil {
		resolved, rawAns := model.ResolveApplicationAnswers(d.Application.FormSchemaJSON, d.Application.AnswersJSON)
		if resolved == nil {
			resolved = []model.ResolvedAnswer{}
		}
		var safeApplyURL *string
		if d.Application.ApplyURL != nil {
			safeApplyURL = strPtrIfNotEmpty(normalize.SafeHTTPURL(*d.Application.ApplyURL))
		}
		appView = &ApplicationView{
			ApplyURL:    safeApplyURL,
			ATSType:     d.Application.ATSType,
			EmailAlias:  d.Application.EmailAlias,
			SalaryAsk:   d.Application.SalaryAsk,
			CVVariant:   d.Application.CVVariant,
			CoverLetter: d.Application.CoverLetter,
			Notes:       d.Application.Notes,
			Answers:     resolved,
			AnswersRaw:  rawAns,
			UpdatedAt:   s.formatDateTime(d.Application.UpdatedAt),
		}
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
		Emails:      s.toInboxViews(jobEmails),
		Application: appView,
		Related:     RelatedGroupView{Prior: mapRel(prior), Open: mapRel(open)},
	}, nil
}

// --- Handlers ---

func (s *Server) handleMeta(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]any{
		"cvNamePrefix": s.opts.CVNamePrefix,
		"backend":      string(s.store.Backend),
		"syncCapable":  s.store.SyncCapable(),
		"version":      s.opts.Version,
	})
}

func (s *Server) handleNextQueue(c *echo.Context) error {
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	if limit <= 0 {
		limit = 20
	}
	includeDups := c.QueryParam("includeDuplicates") == "1" || c.QueryParam("includeDuplicates") == "true"
	rows, err := s.store.ListNextQueue(limit, includeDups)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	views, err := s.toListViews(rows)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"items": views, "total": len(views)})
}

func (s *Server) handleSync(c *echo.Context) error {
	if !s.store.SyncCapable() {
		return echo.NewHTTPError(http.StatusBadRequest, "Turso local sync is not active for this store")
	}
	res, err := s.store.Sync(c.Request().Context(), true, true)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadGateway, err.Error()).Wrap(err)
	}
	c.Logger().Info("manual turso sync completed",
		slog.Bool("pulled", res.Pulled),
		slog.Bool("pushed", res.Pushed),
		slog.Int64("pending_ops", res.PendingOps),
	)
	return c.JSON(http.StatusOK, res)
}

func (s *Server) handleStats(c *echo.Context) error {
	stats, err := s.store.GetStats()
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	tabs, err := s.store.GetTabCounts()
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusOK, map[string]any{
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

func (s *Server) handleListJobs(c *echo.Context) error {
	f := parseListFilters(c.QueryParams())
	rows, total, err := s.store.ListJobsPage(f)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	views, err := s.toListViews(rows)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusOK, map[string]any{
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

func (s *Server) handleCreateJob(c *echo.Context) error {
	body, err := readJSONMap(c.Request())
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a JSON object")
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
		return echo.NewHTTPError(http.StatusBadRequest, "url, company and title are required")
	}
	if normalize.SafeHTTPURL(rawURL) == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "url must be an http(s) URL")
	}
	remote := strField("remote", 20)
	if remote != "" && !model.IsValidRemote(remote) {
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid remote mode")
	}
	status := strField("status", 20)
	if status != "" && !model.IsValidStatus(status) {
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid status")
	}
	salMin, ok1 := parseOptionalFloat(body["salaryMin"])
	salMax, ok2 := parseOptionalFloat(body["salaryMax"])
	if !ok1 || !ok2 {
		return echo.NewHTTPError(http.StatusBadRequest, "Salary must be a non-negative number")
	}
	if salMin != nil && salMax != nil && *salMin > *salMax {
		return echo.NewHTTPError(http.StatusBadRequest, "Salary min exceeds max")
	}
	salCur := strings.ToUpper(strField("salaryCurrency", 3))
	if salCur != "" && !curCodeRE.MatchString(salCur) {
		return echo.NewHTTPError(http.StatusBadRequest, "Currency must be a 3-letter code")
	}
	salPeriod := strField("salaryPeriod", 10)
	if salPeriod != "" && salPeriod != "year" && salPeriod != "month" && salPeriod != "hour" {
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid salary period")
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
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	c.Logger().Info("created manual job",
		slog.Int64("job_id", id),
		slog.String("company", company),
		slog.Bool("merged", merged),
	)
	code := http.StatusCreated
	if merged {
		code = http.StatusOK
	}
	return c.JSON(code, map[string]any{"id": id, "merged": merged})
}

func (s *Server) handleGetJob(c *echo.Context) error {
	id, ok := parseID(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, "id must be a positive integer")
	}
	detail, err := s.buildDetailView(id)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	if detail == nil {
		return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
	}
	return c.JSON(http.StatusOK, detail)
}

func (s *Server) handleUpsertApplication(c *echo.Context) error {
	id, ok := parseID(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, "id must be a positive integer")
	}
	body, err := readJSONMap(c.Request())
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a JSON object")
	}
	var patch store.ApplicationPatch
	optStr := func(key string, maxLen int) *string {
		raw, exists := body[key]
		if !exists {
			return nil
		}
		if raw == nil {
			empty := ""
			return &empty
		}
		v, ok := raw.(string)
		if !ok {
			return nil
		}
		v = normalize.TruncateRunes(v, maxLen)
		return &v
	}
	if u := optStr("applyUrl", 2000); u != nil {
		if *u != "" && normalize.SafeHTTPURL(*u) == "" {
			return echo.NewHTTPError(http.StatusBadRequest, "applyUrl must be an http(s) URL")
		}
		patch.ApplyURL = u
	}
	patch.ATSType = optStr("atsType", 64)
	patch.EmailAlias = optStr("emailAlias", 200)
	patch.SalaryAsk = optStr("salaryAsk", 200)
	patch.CVVariant = optStr("cvVariant", 200)
	patch.CoverLetter = optStr("coverLetter", 50000)
	patch.Notes = optStr("notes", 20000)
	if rawAns, exists := body["answers"]; exists && rawAns != nil {
		if m, ok := rawAns.(map[string]any); ok {
			patch.Answers = m
		} else {
			return echo.NewHTTPError(http.StatusBadRequest, "answers must be a JSON object")
		}
	}
	if rep, ok := body["replaceAnswers"].(bool); ok {
		patch.ReplaceAnswers = rep
	}
	if _, err := s.store.UpsertApplication(id, patch); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
		}
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	detail, err := s.buildDetailView(id)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusOK, detail)
}

func (s *Server) handleUpdateStatus(c *echo.Context) error {
	id, ok := parseID(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, "id must be a positive integer")
	}
	body, err := readJSONMap(c.Request())
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a JSON object")
	}
	st, _ := body["status"].(string)
	if !model.IsValidStatus(st) {
		return echo.NewHTTPError(http.StatusBadRequest, "status must be a valid status")
	}
	var note string
	if rawNote, exists := body["note"]; exists && rawNote != nil {
		strNote, ok := rawNote.(string)
		if !ok {
			return echo.NewHTTPError(http.StatusBadRequest, "note must be a string")
		}
		note = normalize.TruncateRunes(strNote, 2000)
	}
	if err := s.store.SetStatus(id, model.Status(st), "you", note); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
		}
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	c.Logger().Info("updated job status",
		slog.Int64("job_id", id),
		slog.String("status", st),
	)
	detail, err := s.buildDetailView(id)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusOK, detail)
}

func (s *Server) handleAddNote(c *echo.Context) error {
	id, ok := parseID(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, "id must be a positive integer")
	}
	body, err := readJSONMap(c.Request())
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a JSON object")
	}
	text, _ := body["text"].(string)
	if strings.TrimSpace(text) == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "text must be a non-empty string")
	}
	if err := s.store.AddJobNote(id, text, "you"); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("Job #%d not found", id))
		}
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	detail, err := s.buildDetailView(id)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusCreated, detail)
}

func (s *Server) handleBulkStatus(c *echo.Context) error {
	var body struct {
		IDs    []int64 `json:"ids"`
		Status string  `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(c.Request().Body, 1<<20)).Decode(&body); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a JSON object")
	}
	if !model.IsValidStatus(body.Status) {
		return echo.NewHTTPError(http.StatusBadRequest, "status must be a valid status")
	}
	if len(body.IDs) == 0 || len(body.IDs) > 1000 {
		return echo.NewHTTPError(http.StatusBadRequest, "ids must be 1–1000 job ids")
	}
	for _, id := range body.IDs {
		if id <= 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "ids must be positive integers")
		}
	}
	updated, err := s.store.BulkUpdateStatus(body.IDs, model.Status(body.Status), "you")
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	c.Logger().Info("bulk updated job status",
		slog.Int("count", updated),
		slog.String("status", body.Status),
	)
	return c.JSON(http.StatusOK, map[string]any{"updated": updated})
}

func (s *Server) handlePipeline(c *echo.Context) error {
	showClosed := c.QueryParam("closed") == "1" || c.QueryParam("closed") == "true"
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
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
		}
		views, err := s.toListViews(rows)
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
		}
		cols = append(cols, column{Status: string(st), Total: total, Items: views})
	}
	return c.JSON(http.StatusOK, map[string]any{"columns": cols, "showClosed": showClosed})
}

func (s *Server) handleShortlistMD(c *echo.Context) error {
	md, err := s.store.RenderShortlistMarkdown()
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	if c.QueryParams().Has("download") {
		fname := fmt.Sprintf("shortlist-%s.md", time.Now().In(s.loc).Format("2006-01-02"))
		c.Response().Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	}
	return c.Blob(http.StatusOK, "text/markdown; charset=utf-8", []byte(md))
}

// handleIngest accepts either a JSON array of RawJob objects or NDJSON/JSONL lines,
// enabling external proprietary collectors to push offers directly into the running ATS.
func (s *Server) handleIngest(c *echo.Context) error {
	r := c.Request()
	limited := io.LimitReader(r.Body, 32<<20)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "ndjson") || strings.Contains(ct, "jsonl") || strings.Contains(ct, "text/plain") {
		stats, err := ingest.IngestReader(s.store, limited, "http")
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		c.Logger().Info("ingested jobs over HTTP",
			slog.Int("inserted", stats.Inserted),
			slog.Int("merged", stats.Merged),
			slog.Int("invalid", stats.Invalid),
		)
		return c.JSON(http.StatusOK, stats)
	}
	rawBytes, err := io.ReadAll(limited)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "failed to read body")
	}
	trimmed := strings.TrimSpace(string(rawBytes))
	if strings.HasPrefix(trimmed, "[") {
		var items []map[string]any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&items); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON array")
		}
		stats, err := ingest.IngestMaps(s.store, items)
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
		}
		c.Logger().Info("ingested jobs over HTTP",
			slog.Int("inserted", stats.Inserted),
			slog.Int("merged", stats.Merged),
			slog.Int("invalid", stats.Invalid),
		)
		return c.JSON(http.StatusOK, stats)
	}
	stats, err := ingest.IngestReader(s.store, strings.NewReader(trimmed), "http")
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	c.Logger().Info("ingested jobs over HTTP",
		slog.Int("inserted", stats.Inserted),
		slog.Int("merged", stats.Merged),
		slog.Int("invalid", stats.Invalid),
	)
	return c.JSON(http.StatusOK, stats)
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
	HasEmail    bool   `json:"hasEmail"`
	ActionState string `json:"actionState"`
}

type InboxEmailView struct {
	ID         int64    `json:"id"`
	JobID      int64    `json:"jobId"`
	Company    string   `json:"company"`
	Title      string   `json:"title"`
	JobStatus  string   `json:"jobStatus"`
	Label      string   `json:"label"`
	Confidence string   `json:"confidence"`
	Evidence   string   `json:"evidence"`
	ReceivedAt string   `json:"receivedAt"`
	Archived   bool     `json:"archived"`
	From       string   `json:"from"`
	FromName   string   `json:"fromName,omitempty"`
	To         []string `json:"to,omitempty"`
	Subject    string   `json:"subject"`
	Date       string   `json:"date"`
	TextBody   string   `json:"textBody"`
	HTMLBody   string   `json:"htmlBody,omitempty"`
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
			HasEmail:    it.HasEmail,
			ActionState: it.ActionState,
		}
	}
	return out
}

func (s *Server) handleInboxDashboard(c *echo.Context) error {
	staleDays, _ := strconv.Atoi(c.QueryParam("staleDays"))
	if staleDays <= 0 {
		staleDays = 14
	}
	openItems, err := s.store.ListInboxItems("open", 200)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	handledItems, err := s.store.ListInboxItems("handled", 200)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	staleRows, err := s.store.ListStaleAppliedJobs(staleDays, 50)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	staleViews, err := s.toListViews(staleRows)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	topRows, err := s.store.ListJobs(store.ListJobsFilter{
		Status: model.StatusShortlisted,
		Sort:   store.SortScore,
		Dir:    store.DirDesc,
		Limit:  8,
	})
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	topViews, err := s.toListViews(topRows)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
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

	return c.JSON(http.StatusOK, map[string]any{
		"actionable":            s.toInboxViews(openItems),
		"handled":               s.toInboxViews(handledItems),
		"staleApplied":          staleViews,
		"topShortlisted":        topViews,
		"mailEncryptionEnabled": s.mailCipher != nil,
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

func (s *Server) handleGetInboxEmail(c *echo.Context) error {
	id, ok := parseID(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, "id must be a positive integer")
	}
	rec, err := s.store.GetInboxItemEmail(id)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	if rec == nil {
		return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("Inbox item #%d not found", id))
	}
	if len(rec.EncryptedEmail) == 0 {
		return echo.NewHTTPError(http.StatusNotFound, "No email body stored for this item — run inbox scan with JOBHUNT_SECRET_KEY_BASE configured to backfill")
	}
	if s.mailCipher == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Email decryption key (JOBHUNT_SECRET_KEY_BASE) is not configured")
	}
	email, err := s.mailCipher.OpenEmail(rec.Item.MessageHash, rec.EncryptedEmail)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	return c.JSON(http.StatusOK, InboxEmailView{
		ID:         rec.Item.ID,
		JobID:      rec.Item.JobID,
		Company:    rec.Item.Company,
		Title:      rec.Item.Title,
		JobStatus:  string(rec.Item.JobStatus),
		Label:      rec.Item.Label,
		Confidence: rec.Item.Confidence,
		Evidence:   rec.Item.Evidence,
		ReceivedAt: s.formatDateTime(rec.Item.ReceivedAt),
		Archived:   rec.Item.Archived,
		From:       email.From,
		FromName:   email.FromName,
		To:         email.To,
		Subject:    email.Subject,
		Date:       email.Date,
		TextBody:   email.TextBody,
		HTMLBody:   email.HTMLBody,
	})
}

func (s *Server) handleInboxReclassify(c *echo.Context) error {
	if s.mailCipher == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Email decryption key (JOBHUNT_SECRET_KEY_BASE) is not configured")
	}
	res, err := inbox.ReclassifyStored(s.store, s.mailCipher, false)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error()).Wrap(err)
	}
	c.Logger().Info("reclassified stored inbox emails",
		slog.Int("checked", res.Checked),
		slog.Int("updated", res.Updated),
	)
	return c.JSON(http.StatusOK, res)
}

func (s *Server) handleResolveInboxItem(c *echo.Context) error {
	id, ok := parseID(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, "id must be a positive integer")
	}
	body, err := readJSONMap(c.Request())
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a JSON object")
	}
	state, _ := body["actionState"].(string)
	if state == "" {
		state = "done"
	}
	var jobStatus model.Status
	if rawSt, ok := body["jobStatus"].(string); ok && rawSt != "" {
		if !model.IsValidStatus(rawSt) {
			return echo.NewHTTPError(http.StatusBadRequest, "jobStatus must be a valid status")
		}
		jobStatus = model.Status(rawSt)
	}
	item, err := s.store.ResolveInboxItem(id, state, jobStatus)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("Inbox item #%d not found", id))
		}
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	c.Logger().Info("resolved inbox item",
		slog.Int64("inbox_item_id", id),
		slog.String("action_state", state),
		slog.String("job_status", string(jobStatus)),
	)
	views := s.toInboxViews([]model.InboxItem{*item})
	return c.JSON(http.StatusOK, views[0])
}

func (s *Server) handleInboxScan(c *echo.Context) error {
	paths := s.opts.Paths
	if paths.Home == "" {
		paths = config.ResolvePaths()
	}
	cfg, err := config.LoadInbox(paths)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	sinceDays := 60
	dryRun := false
	if c.Request().Body != nil {
		if body, err := readJSONMap(c.Request()); err == nil {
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
	var llmCfg *config.LLMConfig
	if strings.EqualFold(strings.TrimSpace(cfg.TriageMode), "llm") {
		if l, lErr := config.LoadLLM(s.opts.Paths); lErr == nil {
			if strings.EqualFold(strings.TrimSpace(l.Provider), "agent") {
				cfg.TriageMode = "agent"
			} else {
				llmCfg = &l
			}
		}
	}
	res, err := inbox.Scan(c.Request().Context(), s.store, inbox.ScanOptions{
		InboxConfig: cfg,
		SinceDays:   sinceDays,
		DryRun:      dryRun,
		LLM:         llmCfg,
		Cipher:      s.mailCipher,
	})
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	c.Logger().Info("inbox scan completed",
		slog.String("provider", res.Provider),
		slog.Int("scanned", res.Scanned),
		slog.Int("related", res.Related),
		slog.Int("actionable", res.Actionable),
		slog.Int("archived", res.Archived),
		slog.Bool("dry_run", dryRun),
	)
	return c.JSON(http.StatusOK, res)
}

func (s *Server) handleSPA(c *echo.Context) error {
	r := c.Request()
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return echo.NewHTTPError(http.StatusNotFound, "Not found")
	}
	if s.opts.StaticFS == nil {
		return echo.NewHTTPError(http.StatusNotFound, "Not found")
	}
	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath != "" {
		if info, err := fs.Stat(s.opts.StaticFS, cleanPath); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleanPath, "assets/") {
				c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.FileServer(http.FS(s.opts.StaticFS)).ServeHTTP(c.Response(), r)
			return nil
		}
	}
	// SPA client-route fallback -> index.html
	idx, err := fs.ReadFile(s.opts.StaticFS, "index.html")
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "Web UI not built")
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.HTMLBlob(http.StatusOK, idx)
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
