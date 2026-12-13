package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

const (
	// DefaultCDPURL is the default Chrome DevTools Protocol HTTP endpoint.
	DefaultCDPURL = "http://127.0.0.1:9222"

	defaultCDPProbeTimeout = 500 * time.Millisecond
	defaultCDPReadyTimeout = 10 * time.Second
	defaultCDPReadyPoll    = 200 * time.Millisecond
	defaultWatchInterval   = 2500 * time.Millisecond
)

// CDPConfig configures connecting to (and optionally auto-launching) a dedicated Brave/Chromium CDP instance.
type CDPConfig struct {
	CDPURL       string
	BrowserBin   string
	ProfileDir   string
	AutoLaunch   bool
	ProbeTimeout time.Duration
	ReadyTimeout time.Duration
	HTTPClient   *http.Client
	Out          io.Writer
}

// CDPVersionInfo is the subset of Chromium's /json/version payload we inspect.
type CDPVersionInfo struct {
	Browser              string `json:"Browser"`
	ProtocolVersion      string `json:"Protocol-Version"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	Launched             bool   `json:"launched"`
}

// FieldLog is a structured per-field log entry produced while staging an application form.
type FieldLog struct {
	Status string `json:"status"` // "ok" | "manual" | "info"
	Field  string `json:"field"`
	Value  string `json:"value,omitempty"`
	Raw    string `json:"raw"`
}

// StageResult describes the outcome of staging a single job application tab in Brave/Chromium.
type StageResult struct {
	JobID                  int64      `json:"jobId"`
	Company                string     `json:"company"`
	Title                  string     `json:"title"`
	ATS                    string     `json:"ats"`
	ApplyURL               string     `json:"applyUrl"`
	CVFileName             string     `json:"cvFileName"`
	CVPath                 string     `json:"cvPath,omitempty"`
	CoverLetter            string     `json:"coverLetter,omitempty"`
	CoverLetterPDFPath     string     `json:"coverLetterPdfPath,omitempty"`
	CoverLetterPDFFilename string     `json:"coverLetterPdfFilename,omitempty"`
	FilledCount            int        `json:"filledCount"`
	ManualCount            int        `json:"manualCount"`
	ManualFields           []string   `json:"manualFields"`
	Fields                 []FieldLog `json:"fields"`
	Warning                string     `json:"warning,omitempty"`
	CDPURL                 string     `json:"cdpUrl"`
}

// ApplyRequest contains the inputs needed to stage one job application tab.
type ApplyRequest struct {
	JobID                  int64
	Profile                config.ApplicantProfile
	CVPath                 string
	CVPrefix               string
	CoverLetter            string
	CoverLetterPDFPath     string
	CoverLetterPDFFilename string
	ExtraAnswers           map[string]any
}

// Applier stages job applications in a browser. Implemented by CDPApplier and mockable in server tests.
type Applier interface {
	ApplyJob(ctx context.Context, req ApplyRequest) (*StageResult, error)
	CDPURL() string
	BrowserProfile() string
	Close() error
}

// DefaultBrowserProfileDir returns the dedicated jobhunt Brave profile directory
// (~/.config/jobhunt/brave-profile, honoring XDG_CONFIG_HOME when set).
func DefaultBrowserProfileDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "jobhunt", "brave-profile")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".config", "jobhunt", "brave-profile")
	}
	return filepath.Join(home, ".config", "jobhunt", "brave-profile")
}

// ExpandHome expands a leading "~/" using the current user's home directory.
func ExpandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ResolveCDPConfig resolves CDP settings from explicit flags, environment variables, and defaults.
func ResolveCDPConfig(cdpURL, profileDir, browserBin string) CDPConfig {
	u := strings.TrimSpace(cdpURL)
	if u == "" {
		u = strings.TrimSpace(os.Getenv("JOBHUNT_CDP_URL"))
	}
	if u == "" {
		u = DefaultCDPURL
	}
	u = strings.TrimRight(u, "/")

	prof := strings.TrimSpace(profileDir)
	if prof == "" {
		prof = strings.TrimSpace(os.Getenv("JOBHUNT_BROWSER_PROFILE"))
	}
	if prof == "" {
		prof = DefaultBrowserProfileDir()
	}
	prof = ExpandHome(prof)

	bin := strings.TrimSpace(browserBin)
	if bin == "" {
		bin = strings.TrimSpace(os.Getenv("JOBHUNT_BROWSER_BIN"))
	}
	bin = ExpandHome(bin)

	return CDPConfig{
		CDPURL:       u,
		BrowserBin:   bin,
		ProfileDir:   prof,
		AutoLaunch:   true,
		ProbeTimeout: defaultCDPProbeTimeout,
		ReadyTimeout: defaultCDPReadyTimeout,
	}
}

// ExtractCDPPort parses the numeric TCP port from a CDP endpoint URL (e.g. "http://127.0.0.1:9222").
func ExtractCDPPort(cdpURL string) (int, error) {
	raw := strings.TrimSpace(cdpURL)
	if raw == "" {
		return 0, errors.New("CDP URL is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return 0, fmt.Errorf("parse CDP URL %q: %w", cdpURL, err)
	}
	portStr := u.Port()
	if portStr == "" {
		return 0, fmt.Errorf("CDP URL %q must include an explicit port (e.g. %s)", cdpURL, DefaultCDPURL)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid CDP port %q in %q", portStr, cdpURL)
	}
	return port, nil
}

// ResolveBrowserBinary resolves the browser binary for CDP launching, preferring Brave.
func ResolveBrowserBinary(override string) (string, error) {
	explicit := strings.TrimSpace(override)
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv("JOBHUNT_BROWSER_BIN"))
	}
	explicit = ExpandHome(explicit)
	if explicit != "" {
		if strings.ContainsRune(explicit, filepath.Separator) || strings.ContainsRune(explicit, '/') {
			info, err := os.Stat(explicit)
			if err != nil || info.IsDir() {
				return "", fmt.Errorf("configured browser binary not found: %s", explicit)
			}
			return explicit, nil
		}
		p, err := exec.LookPath(explicit)
		if err != nil {
			return "", fmt.Errorf("configured browser binary %q not found in PATH: %w", explicit, err)
		}
		return p, nil
	}

	names := []string{"brave-browser", "brave-browser-stable", "brave", "chromium", "google-chrome"}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}

	absCandidates := []string{
		"/usr/bin/brave-browser",
		"/usr/bin/brave-browser-stable",
		"/usr/bin/brave",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	for _, c := range absCandidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}

	return "", errors.New("no Brave/Chromium browser found in PATH (tried brave-browser, brave-browser-stable, brave, chromium, google-chrome; set JOBHUNT_BROWSER_BIN or --browser-bin)")
}

func cdpVersionEndpoint(cdpURL string) string {
	base := strings.TrimRight(strings.TrimSpace(cdpURL), "/")
	if base == "" {
		base = DefaultCDPURL
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	return base + "/json/version"
}

func probeCDP(ctx context.Context, client *http.Client, cdpURL string, timeout time.Duration) (*CDPVersionInfo, error) {
	if timeout <= 0 {
		timeout = defaultCDPProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, cdpVersionEndpoint(cdpURL), nil)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CDP probe %s returned HTTP %d", req.URL.String(), resp.StatusCode)
	}
	var info CDPVersionInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return nil, fmt.Errorf("decode CDP /json/version: %w", err)
	}
	return &info, nil
}

// EnsureCDPBrowser probes <cdpURL>/json/version and, if unreachable and AutoLaunch is enabled,
// spawns a detached Brave/Chromium browser with a dedicated user-data-dir and polls until ready.
func EnsureCDPBrowser(ctx context.Context, cfg CDPConfig) (*CDPVersionInfo, error) {
	cdpURL := strings.TrimRight(strings.TrimSpace(cfg.CDPURL), "/")
	if cdpURL == "" {
		cdpURL = DefaultCDPURL
	}
	probeTimeout := cfg.ProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = defaultCDPProbeTimeout
	}
	readyTimeout := cfg.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = defaultCDPReadyTimeout
	}

	if info, err := probeCDP(ctx, cfg.HTTPClient, cdpURL, probeTimeout); err == nil {
		info.Launched = false
		return info, nil
	}

	if !cfg.AutoLaunch {
		return nil, fmt.Errorf("CDP browser not reachable at %s (auto-launch disabled)", cdpURL)
	}

	port, err := ExtractCDPPort(cdpURL)
	if err != nil {
		return nil, err
	}
	bin, err := ResolveBrowserBinary(cfg.BrowserBin)
	if err != nil {
		return nil, err
	}
	profileDir := ExpandHome(cfg.ProfileDir)
	if profileDir == "" {
		profileDir = DefaultBrowserProfileDir()
	}
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return nil, fmt.Errorf("create browser profile dir %s: %w", profileDir, err)
	}

	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		_ = os.Setenv("DISPLAY", ":0")
	}

	// Intentionally omit --enable-automation so navigator.webdriver remains false.
	args := []string{
		"--user-data-dir=" + profileDir,
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--no-first-run",
		"--no-default-browser-check",
	}
	cmd := exec.Command(bin, args...)
	detachProcess(cmd)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil

	if cfg.Out != nil {
		fmt.Fprintf(cfg.Out, "Launching %s (profile %s, CDP %s)...\n", filepath.Base(bin), profileDir, cdpURL)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch browser %s: %w", bin, err)
	}
	// Reap the detached process in the background if the user later closes Brave, avoiding zombies
	// while never sending signals to it when jobhunt exits.
	go func() {
		_ = cmd.Wait()
	}()

	deadline := time.Now().Add(readyTimeout)
	ticker := time.NewTicker(defaultCDPReadyPoll)
	defer ticker.Stop()

	var lastErr error
	for {
		info, err := probeCDP(ctx, cfg.HTTPClient, cdpURL, probeTimeout)
		if err == nil {
			info.Launched = true
			return info, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("browser launched (%s) but CDP did not become ready at %s within %s: %w", filepath.Base(bin), cdpURL, readyTimeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// BuildStageResult parses ATS fill report lines into a structured StageResult.
func BuildStageResult(target JobTarget, report []string, cdpURL string, warning string) *StageResult {
	res := &StageResult{
		JobID:                  target.ID,
		Company:                target.Company,
		Title:                  target.Title,
		ATS:                    target.ATS,
		ApplyURL:               target.URL,
		CVFileName:             target.CVFilename,
		CVPath:                 target.CVPath,
		CoverLetter:            target.CoverLetter,
		CoverLetterPDFPath:     target.CoverLetterPDFPath,
		CoverLetterPDFFilename: target.CoverLetterPDFFilename,
		ManualFields:           []string{},
		Fields:                 make([]FieldLog, 0, len(report)),
		Warning:                strings.TrimSpace(warning),
		CDPURL:                 cdpURL,
	}

	for _, raw := range report {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "OK "):
			body := strings.TrimSpace(strings.TrimPrefix(line, "OK "))
			field, val := splitFieldValue(body)
			res.FilledCount++
			res.Fields = append(res.Fields, FieldLog{
				Status: "ok",
				Field:  field,
				Value:  val,
				Raw:    line,
			})
		case strings.HasPrefix(line, "MANUAL "):
			body := strings.TrimSpace(strings.TrimPrefix(line, "MANUAL "))
			field, val := splitFieldValue(body)
			res.ManualCount++
			res.ManualFields = append(res.ManualFields, body)
			res.Fields = append(res.Fields, FieldLog{
				Status: "manual",
				Field:  field,
				Value:  val,
				Raw:    line,
			})
		default:
			res.Fields = append(res.Fields, FieldLog{
				Status: "info",
				Field:  line,
				Raw:    line,
			})
		}
	}
	return res
}

func splitFieldValue(s string) (string, string) {
	if idx := strings.Index(s, " -> "); idx >= 0 {
		return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+4:])
	}
	return s, ""
}

type watchedTab struct {
	seq        int64
	jobID      int64
	company    string
	title      string
	initialURL string
	pages      []playwright.Page
	tmpDir     string
	submitted  bool
}

func isBlankTabURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	switch u {
	case "", "about:blank", "chrome://newtab/", "chrome://newtab", "brave://newtab/", "brave://newtab", "edge://newtab/", "edge://newtab":
		return true
	}
	return false
}

// CDPApplier manages a lazy Playwright CDP connection to a dedicated Brave/Chromium window,
// stages application tabs without submitting, and watches opened tabs in the background to
// auto-mark confirmed submissions as `applied`.
type CDPApplier struct {
	cfg      CDPConfig
	store    *store.Store
	paths    config.Paths
	cvPrefix string
	logger   *slog.Logger

	// mu serializes all Playwright Go driver RPC calls and protects connection/watcher state.
	mu          sync.Mutex
	pw          *playwright.Playwright
	browser     playwright.Browser
	watched     map[int64]*watchedTab
	watchSeq    int64
	watchCancel context.CancelFunc
	watchDone   chan struct{}
	closed      bool
}

// NewCDPApplier constructs a reusable CDPApplier backed by Store and CDPConfig.
func NewCDPApplier(st *store.Store, paths config.Paths, cfg CDPConfig, cvPrefix string, logger *slog.Logger) *CDPApplier {
	if cfg.CDPURL == "" {
		cfg.CDPURL = DefaultCDPURL
	}
	if cfg.ProfileDir == "" {
		cfg.ProfileDir = DefaultBrowserProfileDir()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &CDPApplier{
		cfg:      cfg,
		store:    st,
		paths:    paths,
		cvPrefix: cvPrefix,
		logger:   logger,
		watched:  make(map[int64]*watchedTab),
	}
}

func (a *CDPApplier) CDPURL() string {
	return a.cfg.CDPURL
}

func (a *CDPApplier) BrowserProfile() string {
	return a.cfg.ProfileDir
}

// ApplyJob ensures Brave is running over CDP, opens a new tab in its default profile context,
// fills the form and uploads the named CV PDF (never clicking Submit), and begins watching
// the tab in the background for a submission confirmation page.
func (a *CDPApplier) ApplyJob(ctx context.Context, req ApplyRequest) (*StageResult, error) {
	if a == nil || a.store == nil {
		return nil, errors.New("applier store is not initialized")
	}

	cvPrefix := strings.TrimSpace(req.CVPrefix)
	if cvPrefix == "" {
		cvPrefix = a.cvPrefix
	}
	var extra map[int64]map[string]any
	if len(req.ExtraAnswers) > 0 {
		extra = map[int64]map[string]any{req.JobID: req.ExtraAnswers}
	}

	targets, err := LoadTargets(ctx, a.store, req.Profile, cvPrefix, []int64{req.JobID}, extra, io.Discard)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("job #%d not found", req.JobID)
	}
	target := targets[0]
	if strings.TrimSpace(target.URL) == "" {
		return nil, fmt.Errorf("job #%d has no apply URL", req.JobID)
	}

	var warnings []string
	var preReport []string
	var tmpDir string
	if dst, filename, cvErr := MaterializeNamedCV(a.paths, req.Profile, req.CVPath, target.Title, target.Company, req.CVPrefix); cvErr != nil {
		warnings = append(warnings, cvErr.Error())
	} else {
		target.CVFilename = filename
		target.CVPath = dst
	}

	if strings.TrimSpace(req.CoverLetter) != "" && strings.TrimSpace(target.CoverLetter) == "" {
		target.CoverLetter = strings.TrimSpace(req.CoverLetter)
	}
	if strings.TrimSpace(req.CoverLetterPDFPath) != "" {
		target.CoverLetterPDFPath = strings.TrimSpace(req.CoverLetterPDFPath)
		target.CoverLetterPDFFilename = strings.TrimSpace(req.CoverLetterPDFFilename)
		if target.CoverLetterPDFFilename == "" {
			target.CoverLetterPDFFilename = filepath.Base(target.CoverLetterPDFPath)
		}
	} else if HasCoverLetterSource(a.paths, target.Company, target.CoverLetter) {
		clPath, clFilename, _, clErr := MaterializeCoverLetterPDF(a.paths, req.Profile, CoverLetterPDFRequest{
			CoverLetter: target.CoverLetter,
			Title:       target.Title,
			Company:     target.Company,
			EmailAlias:  target.EmailAlias,
		})
		if clErr != nil {
			warnings = append(warnings, "cover letter PDF: "+firstLine(clErr))
			preReport = append(preReport, "MANUAL cover letter PDF ("+firstLine(clErr)+")")
		} else {
			target.CoverLetterPDFPath = clPath
			target.CoverLetterPDFFilename = clFilename
		}
	}

	cleanupTempOnErr := true
	defer func() {
		if cleanupTempOnErr && tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if _, err := EnsureCDPBrowser(ctx, a.cfg); err != nil {
		return nil, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.closed {
		return nil, errors.New("applier is closed")
	}

	page, err := a.openNewTabLocked(ctx)
	if err != nil {
		return nil, err
	}

	_ = page.BringToFront()
	report, fillErr := stageTargetOnPage(page, req.Profile, target)
	if len(preReport) > 0 {
		report = append(preReport, report...)
	}
	if fillErr != nil {
		if page.IsClosed() {
			return nil, fmt.Errorf("stage #%d (%s): %w", target.ID, target.ATS, fillErr)
		}
		warnings = append(warnings, firstLine(fillErr))
		report = append(report, "MANUAL finish form in Brave ("+firstLine(fillErr)+")")
	}
	_ = page.BringToFront()

	a.watchSeq++
	seq := a.watchSeq
	wt := &watchedTab{
		seq:        seq,
		jobID:      target.ID,
		company:    target.Company,
		title:      target.Title,
		initialURL: page.URL(),
		pages:      []playwright.Page{page},
		tmpDir:     tmpDir,
	}
	a.attachPopupWatcher(seq, page)
	a.watched[seq] = wt
	cleanupTempOnErr = false
	a.ensureWatcherLocked()

	res := BuildStageResult(target, report, a.cfg.CDPURL, strings.Join(warnings, "; "))
	a.logger.Info("staged application tab in CDP browser",
		slog.Int64("job_id", target.ID),
		slog.String("company", target.Company),
		slog.String("ats", target.ATS),
		slog.Int("filled", res.FilledCount),
		slog.Int("manual", res.ManualCount),
		slog.String("cdp_url", a.cfg.CDPURL),
	)
	return res, nil
}

func (a *CDPApplier) ensureConnectedLocked() error {
	if a.pw == nil {
		if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			_ = os.Setenv("DISPLAY", ":0")
		}
		pw, err := playwright.Run(&playwright.RunOptions{SkipInstallBrowsers: true})
		if err != nil {
			return fmt.Errorf("start playwright driver (run `jobhunt apply --install` once): %w", err)
		}
		a.pw = pw
	}

	if a.browser != nil && a.browser.IsConnected() {
		return nil
	}

	browser, err := a.pw.Chromium.ConnectOverCDP(a.cfg.CDPURL, playwright.BrowserTypeConnectOverCDPOptions{
		Timeout:    playwright.Float(15000),
		IsLocal:    playwright.Bool(true),
		NoDefaults: playwright.Bool(true),
	})
	if err != nil {
		return fmt.Errorf("connect Playwright over CDP (%s): %w", a.cfg.CDPURL, err)
	}
	a.browser = browser
	browser.OnDisconnected(func(b playwright.Browser) {
		// Never acquire a.mu synchronously inside Playwright's callback goroutine to avoid deadlocks.
		go func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.browser == b {
				a.browser = nil
			}
		}()
	})
	return nil
}

func (a *CDPApplier) defaultContextLocked() (playwright.BrowserContext, error) {
	if a.browser == nil {
		return nil, errors.New("CDP browser is not connected")
	}
	if ctxs := a.browser.Contexts(); len(ctxs) > 0 {
		return ctxs[0], nil
	}
	return a.browser.NewContext(playwright.BrowserNewContextOptions{NoViewport: playwright.Bool(true)})
}

func (a *CDPApplier) attachPopupWatcher(seq int64, page playwright.Page) {
	page.OnPopup(func(popup playwright.Page) {
		go func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.closed {
				return
			}
			wt, ok := a.watched[seq]
			if !ok || wt.submitted {
				return
			}
			for _, existing := range wt.pages {
				if existing == popup {
					return
				}
			}
			wt.pages = append(wt.pages, popup)
			a.attachPopupWatcher(seq, popup)
		}()
	})
}

func (a *CDPApplier) isWatchedPageLocked(page playwright.Page) bool {
	for _, wt := range a.watched {
		for _, p := range wt.pages {
			if p == page {
				return true
			}
		}
	}
	return false
}

func (a *CDPApplier) openOrReuseBlankTabLocked(bctx playwright.BrowserContext) (playwright.Page, error) {
	for _, p := range bctx.Pages() {
		if p.IsClosed() || a.isWatchedPageLocked(p) {
			continue
		}
		if isBlankTabURL(p.URL()) {
			return p, nil
		}
	}
	return bctx.NewPage()
}

func (a *CDPApplier) openNewTabLocked(ctx context.Context) (playwright.Page, error) {
	if err := a.ensureConnectedLocked(); err != nil {
		return nil, err
	}
	bctx, err := a.defaultContextLocked()
	if err == nil {
		if page, pErr := a.openOrReuseBlankTabLocked(bctx); pErr == nil {
			return page, nil
		}
	}

	// Browser may have just closed between probe and NewPage; re-ensure and reconnect once.
	a.browser = nil
	if _, err := EnsureCDPBrowser(ctx, a.cfg); err != nil {
		return nil, err
	}
	if err := a.ensureConnectedLocked(); err != nil {
		return nil, err
	}
	bctx, err = a.defaultContextLocked()
	if err != nil {
		return nil, fmt.Errorf("obtain CDP browser context: %w", err)
	}
	page, err := a.openOrReuseBlankTabLocked(bctx)
	if err != nil {
		return nil, fmt.Errorf("open new tab in CDP browser: %w", err)
	}
	return page, nil
}

func (a *CDPApplier) ensureWatcherLocked() {
	if a.watchDone != nil {
		return
	}
	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.watchCancel = cancel
	a.watchDone = done
	go a.runWatcher(wctx, done)
}

func (a *CDPApplier) runWatcher(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(defaultWatchInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if a.pollWatchedTabs() {
				return
			}
		}
	}
}

// pollWatchedTabs checks all open staged tabs under a.mu and returns true when the watcher can stop.
func (a *CDPApplier) pollWatchedTabs() bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.closed || len(a.watched) == 0 {
		a.watchCancel = nil
		a.watchDone = nil
		return true
	}

	if a.browser == nil || !a.browser.IsConnected() {
		for k, tab := range a.watched {
			if tab.tmpDir != "" {
				_ = os.RemoveAll(tab.tmpDir)
			}
			delete(a.watched, k)
		}
		a.browser = nil
		a.watchCancel = nil
		a.watchDone = nil
		return true
	}

	for k, tab := range a.watched {
		if tab.submitted {
			continue
		}
		openPages := tab.pages[:0]
		for _, p := range tab.pages {
			if p != nil && !p.IsClosed() {
				openPages = append(openPages, p)
			}
		}
		tab.pages = openPages
		if len(tab.pages) == 0 {
			if tab.tmpDir != "" {
				_ = os.RemoveAll(tab.tmpDir)
			}
			delete(a.watched, k)
			continue
		}
		confirmed := false
		for _, p := range tab.pages {
			curURL := p.URL()
			if isSubmittedConfirmation(curURL, tab.initialURL, "") {
				confirmed = true
				break
			}
			v, err := p.Evaluate(`() => (document.body && document.body.innerText || "").slice(0, 6000)`)
			if err != nil {
				continue
			}
			if s, ok := v.(string); ok && isSubmittedConfirmation(curURL, tab.initialURL, s) {
				confirmed = true
				break
			}
		}
		if !confirmed {
			continue
		}
		tab.submitted = true
		a.markJobApplied(tab.jobID, tab.company, tab.title)
		if tab.tmpDir != "" {
			_ = os.RemoveAll(tab.tmpDir)
		}
		delete(a.watched, k)
	}

	if len(a.watched) == 0 {
		a.watchCancel = nil
		a.watchDone = nil
		return true
	}
	return false
}

func (a *CDPApplier) markJobApplied(jobID int64, company, title string) {
	if a.store == nil {
		return
	}
	job, err := a.store.GetJob(jobID)
	if err != nil {
		a.logger.Warn("failed to check job status after browser submission confirmation",
			slog.Int64("job_id", jobID), slog.Any("err", err))
		return
	}
	if job == nil || model.IsAppliedStatus(job.Status) {
		return
	}
	if err := a.store.SetStatus(jobID, model.StatusApplied, "apply", "auto-confirmed in browser"); err != nil {
		a.logger.Warn("failed to auto-mark job applied after browser submission confirmation",
			slog.Int64("job_id", jobID), slog.Any("err", err))
		return
	}
	a.logger.Info("auto-marked job applied from browser confirmation",
		slog.Int64("job_id", jobID),
		slog.String("company", company),
		slog.String("title", title),
	)
}

// Close stops background watchers and disconnects Playwright cleanly without ever closing the user's Brave window.
func (a *CDPApplier) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	a.closed = true
	cancel := a.watchCancel
	done := a.watchDone
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	for k, tab := range a.watched {
		if tab.tmpDir != "" {
			_ = os.RemoveAll(tab.tmpDir)
		}
		delete(a.watched, k)
	}
	// Do NOT close a.browser or any pages/contexts — only stop the Playwright driver so
	// the user's Brave window and staged tabs stay open.
	a.browser = nil
	if a.pw != nil {
		err := a.pw.Stop()
		a.pw = nil
		return err
	}
	return nil
}
