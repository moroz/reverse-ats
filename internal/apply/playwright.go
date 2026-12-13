package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

type Options struct {
	JobIDs         []int64
	CVPath         string
	CVPrefix       string
	ChromiumPath   string
	UseCDP         bool
	CDPURL         string
	BrowserProfile string
	BrowserBin     string
	ExtraAnswers   map[int64]map[string]any
	InstallDriver  bool
	FetchFormOnly  bool
	Out            io.Writer
}

type Result struct {
	Staged    []int64
	Submitted []int64
}

var (
	cookieRejectRE = regexp.MustCompile(`(?i)^(reject all(?: cookies)?|reject optional cookies|decline all(?: non-necessary)?(?: cookies)?|only necessary cookies|necessary cookies only|continue without accepting)$`)
	dismissRE      = regexp.MustCompile(`(?i)^dismiss$`)
	submittedRE    = regexp.MustCompile(`(?i)application\s+(?:was\s+|has\s+been\s+)?(?:successfully\s+)?(?:submitted|received|sent)|thank(?:s|\s+you)\s+for\s+(?:applying|your\s+application|submitting\s+your\s+application)|we(?:'ve|\s+have)\s+received\s+your\s+application|your\s+application\s+is\s+(?:in|complete|submitted)`)
	submittedURLRE = regexp.MustCompile(`(?i)(?:/thanks(?:[/?#]|$)|/thank[-_]?you(?:[/?#]|$)|/confirmation(?:[/?#]|$)|/submitted(?:[/?#]|$)|[?&](?:submitted|thankyou)=1)`)
	hagueRE        = regexp.MustCompile(`(?i)The Hague|Den Haag`)
	locationsRE    = regexp.MustCompile(`(?i)^locations`)
	requiredTagRE  = regexp.MustCompile(`(?i)\s*\*?\s*Required\b`)
	wsCollapseRE   = regexp.MustCompile(`\s+`)
	coverLabelRE   = regexp.MustCompile(`(?i)\b(cover|motivation(?:al)?)\b`)
)

func isCoverLetterLabel(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" {
		return false
	}
	return coverLabelRE.MatchString(low)
}

func isSubmittedConfirmation(currentURL, initialURL, bodyText string) bool {
	if submittedRE.MatchString(bodyText) {
		return true
	}
	cur := strings.TrimSpace(currentURL)
	init := strings.TrimSpace(initialURL)
	if cur != "" && cur != init && submittedURLRE.MatchString(cur) {
		return true
	}
	return false
}

func detectChromium(override string) string {
	candidates := []string{
		strings.TrimSpace(override),
		strings.TrimSpace(os.Getenv("JOBHUNT_CHROMIUM_PATH")),
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	for _, bin := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	return ""
}

func resolveCVSource(paths config.Paths, prof config.ApplicantProfile, override string) (string, error) {
	candidates := []string{}
	if ov := strings.TrimSpace(override); ov != "" {
		candidates = append(candidates, ov)
		if !filepath.IsAbs(ov) {
			candidates = append(candidates, filepath.Join(paths.Home, "cv", ov))
		}
	}
	candidates = append(candidates,
		strings.TrimSpace(prof.CVPath),
		filepath.Join(paths.Home, "cv", "cv-generic.pdf"),
	)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		p := c
		if !filepath.IsAbs(p) {
			p = filepath.Join(paths.Home, p)
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("CV PDF not found (compile cv/cv-generic.typ or pass --cv <path>)")
}

// MaterializeNamedCV copies the resolved source CV PDF to a stable per-job path under
// <dataDir>/cv-copies/<CVFilename> and returns the absolute path and filename.
func MaterializeNamedCV(paths config.Paths, prof config.ApplicantProfile, cvVariant, title, company, cvPrefix string) (absPath string, filename string, err error) {
	prefix := strings.TrimSpace(cvPrefix)
	if prefix == "" || prefix == "CV" {
		if name := strings.TrimSpace(prof.FullName); name != "" {
			prefix = "CV_" + name
		}
	}
	filename = CVFilename(title, company, prefix)
	src, err := resolveCVSource(paths, prof, cvVariant)
	if err != nil {
		return "", filename, err
	}
	dataDir := strings.TrimSpace(paths.DataDir)
	if dataDir == "" {
		dataDir = filepath.Join(paths.Home, "data")
	}
	outDir := filepath.Join(dataDir, "cv-copies")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", filename, fmt.Errorf("create cv-copies dir: %w", err)
	}
	dst := filepath.Join(outDir, filename)
	if err := copyFile(src, dst); err != nil {
		return "", filename, fmt.Errorf("copy named CV: %w", err)
	}
	abs, err := filepath.Abs(dst)
	if err != nil {
		return dst, filename, nil
	}
	return abs, filename, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func truncate(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen])
}

func firstLine(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

// InstallDriver installs the Playwright Go protocol driver (skipping browser download if system Chromium exists).
func InstallDriver(chromiumPath string) error {
	runOpts := &playwright.RunOptions{Verbose: true}
	if detectChromium(chromiumPath) != "" {
		runOpts.SkipInstallBrowsers = true
	} else {
		runOpts.Browsers = []string{"chromium"}
	}
	return playwright.Install(runOpts)
}

// LoadTargets loads job targets from the DB, fetching missing Ashby/Greenhouse schemas into applications.form_schema_json.
func LoadTargets(ctx context.Context, st *store.Store, prof config.ApplicantProfile, cvPrefix string, jobIDs []int64, extraAnswers map[int64]map[string]any, out io.Writer) ([]JobTarget, error) {
	if out == nil {
		out = os.Stdout
	}
	targets := make([]JobTarget, 0, len(jobIDs))
	for _, id := range jobIDs {
		detail, err := st.GetJobDetail(id)
		if err != nil {
			return nil, err
		}
		if detail == nil {
			return nil, fmt.Errorf("job #%d not found in tracker", id)
		}
		app := detail.Application
		applyURL := detail.PrimaryURL
		if app != nil && app.ApplyURL != nil && *app.ApplyURL != "" {
			applyURL = *app.ApplyURL
		}
		ats := ""
		if app != nil && app.ATSType != nil && *app.ATSType != "" {
			ats = strings.ToLower(*app.ATSType)
		}
		if ats == "" || ats == "other" {
			ats = DetectATS(applyURL)
		}
		email := CompanyEmail(detail.Company, prof)
		if app != nil && app.EmailAlias != nil && *app.EmailAlias != "" {
			email = *app.EmailAlias
		}
		salaryAsk := ""
		if app != nil && app.SalaryAsk != nil {
			salaryAsk = *app.SalaryAsk
		}
		coverLetter := ""
		if app != nil && app.CoverLetter != nil {
			coverLetter = strings.TrimSpace(*app.CoverLetter)
		}
		answers := make(map[string]any)
		if app != nil && app.AnswersJSON != nil && strings.TrimSpace(*app.AnswersJSON) != "" {
			_ = json.Unmarshal([]byte(*app.AnswersJSON), &answers)
		}
		if extra, ok := extraAnswers[id]; ok {
			for k, v := range extra {
				answers[k] = v
			}
		}

		var schema *FormSchema
		if app != nil && app.FormSchemaJSON != nil && strings.TrimSpace(*app.FormSchemaJSON) != "" {
			schema, _ = ParseSchemaJSON(*app.FormSchemaJSON)
		}
		if schema == nil && (ats == "ashby" || ats == "greenhouse") {
			if fetched, fErr := FetchFormSchema(ctx, applyURL); fErr == nil && fetched != nil && len(fetched.Fields) > 0 {
				fetched.ID = detail.ID
				fetched.Company = detail.Company
				schema = fetched
				if b, mErr := json.Marshal(fetched); mErr == nil {
					sVal := string(b)
					_, _ = st.UpsertApplication(detail.ID, store.ApplicationPatch{
						ApplyURL:       &applyURL,
						ATSType:        &ats,
						EmailAlias:     &email,
						FormSchemaJSON: &sVal,
					})
					fmt.Fprintf(out, "  fetched & saved %s form schema (%d fields) for #%d\n", ats, len(fetched.Fields), detail.ID)
				}
			}
		}

		scrapedSource := ""
		if len(detail.Sightings) > 0 {
			scrapedSource = detail.Sightings[0].Source
		}
		targets = append(targets, JobTarget{
			ID:             detail.ID,
			Company:        detail.Company,
			Title:          detail.Title,
			Score:          detail.Score,
			URL:            applyURL,
			ATS:            ats,
			ScrapedSource:  scrapedSource,
			EmailAlias:     email,
			SalaryAsk:      salaryAsk,
			CVFilename:     CVFilename(detail.Title, detail.Company, cvPrefix),
			CoverLetter:    coverLetter,
			CurrentCompany: prof.CurrentCompany,
			PreferredLocs:  prof.PreferredLocations,
			CustomAnswers:  answers,
			Schema:         schema,
		})
	}
	return targets, nil
}

// Stage opens visible Chromium via playwright-go and prefills application forms for the given jobs.
// It never clicks Submit, never touches CAPTCHAs, and never fills consent/signature fields.
func Stage(ctx context.Context, st *store.Store, paths config.Paths, prof config.ApplicantProfile, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	if opts.InstallDriver {
		fmt.Fprintln(out, "Installing Playwright Go driver...")
		if err := InstallDriver(opts.ChromiumPath); err != nil {
			return nil, fmt.Errorf("install playwright driver: %w", err)
		}
		if len(opts.JobIDs) == 0 {
			return &Result{}, nil
		}
	}
	if len(opts.JobIDs) == 0 {
		return nil, errors.New("no job IDs specified (pass <id> or 'next')")
	}

	targets, err := LoadTargets(ctx, st, prof, opts.CVPrefix, opts.JobIDs, opts.ExtraAnswers, out)
	if err != nil {
		return nil, err
	}

	if opts.FetchFormOnly {
		for _, t := range targets {
			fmt.Fprintf(out, "\n#%d %s — %s (%s)\n  URL: %s\n", t.ID, t.Company, t.Title, t.ATS, t.URL)
			if t.Schema == nil || len(t.Schema.Fields) == 0 {
				fmt.Fprintln(out, "  (no public form schema available for this ATS)")
				continue
			}
			for _, f := range t.Schema.Fields {
				req := "opt"
				if f.Required {
					req = "REQ"
				}
				ans := ResolveAnswer(prof, t, f)
				status := "NEEDS_ANSWER"
				if ans != nil {
					status = fmt.Sprintf("auto=%v", truncate(fmt.Sprint(ans.Value), 50))
				} else if strings.HasPrefix(f.Path, "_systemfield_") {
					status = "system"
				} else if legalConsentRE.MatchString(strings.ToLower(f.Title)) {
					status = "manual-consent"
				}
				fmt.Fprintf(out, "  [%s] %-14s %-40s (%s) -> %s\n", req, f.Type, truncate(f.Title, 40), f.Path, status)
				if len(f.Options) > 0 && ans == nil {
					fmt.Fprintf(out, "       options: %s\n", strings.Join(f.Options, " | "))
				}
			}
		}
		return &Result{}, nil
	}

	srcCV, err := resolveCVSource(paths, prof, opts.CVPath)
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "jobhunt-cv-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	coverLetterWarnings := make(map[int64]string)
	for i := range targets {
		dst := filepath.Join(tmpDir, targets[i].CVFilename)
		if err := copyFile(srcCV, dst); err != nil {
			return nil, fmt.Errorf("prepare ephemeral CV copy: %w", err)
		}
		targets[i].CVPath = dst

		if HasCoverLetterSource(paths, targets[i].Company, targets[i].CoverLetter) {
			clPath, clFilename, _, clErr := MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
				CoverLetter: targets[i].CoverLetter,
				Title:       targets[i].Title,
				Company:     targets[i].Company,
				EmailAlias:  targets[i].EmailAlias,
			})
			if clErr != nil {
				coverLetterWarnings[targets[i].ID] = firstLine(clErr)
			} else {
				targets[i].CoverLetterPDFPath = clPath
				targets[i].CoverLetterPDFFilename = clFilename
			}
		}
	}

	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		_ = os.Setenv("DISPLAY", ":0")
	}

	pw, err := playwright.Run(&playwright.RunOptions{SkipInstallBrowsers: true})
	if err != nil {
		return nil, fmt.Errorf("start playwright driver (run `jobhunt apply --install` once): %w", err)
	}
	defer pw.Stop()

	var browser playwright.Browser
	var bctx playwright.BrowserContext
	if opts.UseCDP {
		cdpCfg := ResolveCDPConfig(opts.CDPURL, opts.BrowserProfile, opts.BrowserBin)
		if cdpCfg.BrowserBin == "" && strings.TrimSpace(opts.ChromiumPath) != "" {
			cdpCfg.BrowserBin = strings.TrimSpace(opts.ChromiumPath)
		}
		cdpCfg.Out = out
		info, err := EnsureCDPBrowser(ctx, cdpCfg)
		if err != nil {
			return nil, err
		}
		if info.Launched {
			fmt.Fprintf(out, "Connected to launched CDP browser at %s (%s)\n", cdpCfg.CDPURL, info.Browser)
		} else {
			fmt.Fprintf(out, "Connecting to existing CDP browser at %s (%s)\n", cdpCfg.CDPURL, info.Browser)
		}
		browser, err = pw.Chromium.ConnectOverCDP(cdpCfg.CDPURL, playwright.BrowserTypeConnectOverCDPOptions{
			Timeout:    playwright.Float(15000),
			IsLocal:    playwright.Bool(true),
			NoDefaults: playwright.Bool(true),
		})
		if err != nil {
			return nil, fmt.Errorf("connect over CDP (%s): %w", cdpCfg.CDPURL, err)
		}
		// Never call browser.Close() in CDP mode so the user's Brave window stays open.
		if ctxs := browser.Contexts(); len(ctxs) > 0 {
			bctx = ctxs[0]
		} else {
			bctx, err = browser.NewContext(playwright.BrowserNewContextOptions{NoViewport: playwright.Bool(true)})
			if err != nil {
				return nil, err
			}
		}
	} else {
		launchOpts := playwright.BrowserTypeLaunchOptions{
			Headless: playwright.Bool(false),
			Args:     []string{"--start-maximized"},
		}
		if exe := detectChromium(opts.ChromiumPath); exe != "" {
			launchOpts.ExecutablePath = playwright.String(exe)
		}

		fmt.Fprintf(out, "Launching visible Chromium for %d application(s)...\n", len(targets))
		browser, err = pw.Chromium.Launch(launchOpts)
		if err != nil {
			return nil, fmt.Errorf("launch chromium: %w", err)
		}
		defer browser.Close()

		bctx, err = browser.NewContext(playwright.BrowserNewContextOptions{NoViewport: playwright.Bool(true)})
		if err != nil {
			return nil, err
		}
	}

	type stagedTab struct {
		target JobTarget
		page   playwright.Page
	}
	var tabs []stagedTab
	res := &Result{}

	for i, target := range targets {
		var page playwright.Page
		if i == 0 && !opts.UseCDP {
			existing := bctx.Pages()
			if len(existing) > 0 {
				page = existing[0]
			}
		}
		if page == nil {
			page, err = bctx.NewPage()
			if err != nil {
				return res, err
			}
		}
		tabs = append(tabs, stagedTab{target: target, page: page})
		res.Staged = append(res.Staged, target.ID)

		scoreStr := "–"
		if target.Score != nil {
			scoreStr = fmt.Sprintf("%d", *target.Score)
		}
		fmt.Fprintf(out, "\n[%d/%d] Staging #%d [%s] %s — %s (%s)\n", i+1, len(targets), target.ID, scoreStr, target.Company, target.Title, target.ATS)
		fmt.Fprintf(out, "  Email: %s\n  CV:    %s\n", target.EmailAlias, target.CVFilename)
		if target.CoverLetterPDFFilename != "" {
			fmt.Fprintf(out, "  Cover: %s\n", target.CoverLetterPDFFilename)
		}
		if warn, ok := coverLetterWarnings[target.ID]; ok {
			fmt.Fprintf(out, "  MANUAL cover letter PDF (%s)\n", warn)
		}

		report, fillErr := stageTargetOnPage(page, prof, target)
		for _, line := range report {
			fmt.Fprintf(out, "  %s\n", line)
		}
		if fillErr != nil {
			fmt.Fprintf(out, "  ERROR staging #%d: %v\n", target.ID, fillErr)
		}
	}

	if len(tabs) > 0 {
		_ = tabs[0].page.BringToFront()
	}

	fmt.Fprintln(out, "\n=== STAGING FINISHED ===")
	if opts.UseCDP {
		fmt.Fprintln(out, "Review each tab in Brave, solve any CAPTCHA/consent, and click Submit.")
		fmt.Fprintln(out, "Watching staged tabs for submission confirmation... Close the staged tabs or press Ctrl+C when done.")
	} else {
		fmt.Fprintln(out, "Review each tab in Chromium, solve any CAPTCHA/consent, and click Submit.")
		fmt.Fprintln(out, "Watching tabs for submission confirmation... Close Chromium when done.")
	}

	disconnected := make(chan struct{}, 1)
	browser.OnDisconnected(func(playwright.Browser) {
		select {
		case disconnected <- struct{}{}:
		default:
		}
	})

	submitted := make(map[int64]bool)
	ticker := time.NewTicker(2500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return res, nil
		case <-disconnected:
			fmt.Fprintf(out, "\nBrowser closed. Confirmed submissions: %v\n", res.Submitted)
			return res, nil
		case <-ticker.C:
			allClosed := true
			for _, tab := range tabs {
				if tab.page.IsClosed() {
					continue
				}
				allClosed = false
				if submitted[tab.target.ID] {
					continue
				}
				v, err := tab.page.Evaluate(`() => (document.body && document.body.innerText || "").slice(0, 6000)`)
				if err == nil {
					if s, ok := v.(string); ok && isSubmittedConfirmation(tab.page.URL(), tab.target.URL, s) {
						submitted[tab.target.ID] = true
						res.Submitted = append(res.Submitted, tab.target.ID)
						if st != nil {
							if job, jErr := st.GetJob(tab.target.ID); jErr == nil && job != nil && !model.IsAppliedStatus(job.Status) {
								_ = st.SetStatus(tab.target.ID, model.StatusApplied, "apply", "auto-confirmed in browser")
							}
						}
						fmt.Fprintf(out, "[CONFIRMED_SUBMIT] #%d %s — %s\n", tab.target.ID, tab.target.Company, tab.target.Title)
					}
				}
			}
			if allClosed {
				fmt.Fprintf(out, "\nAll tabs closed. Confirmed submissions: %v\n", res.Submitted)
				return res, nil
			}
		}
	}
}

func sameOrigin(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func stageTargetOnPage(page playwright.Page, prof config.ApplicantProfile, target JobTarget) ([]string, error) {
	switch target.ATS {
	case "ashby":
		return fillAshby(page, prof, target)
	case "greenhouse":
		return fillGreenhouse(page, prof, target)
	case "recruitee":
		return fillRecruitee(page, prof, target)
	case "lever":
		return fillLever(page, prof, target)
	case "teamtailor":
		return fillTeamtailor(page, prof, target)
	default:
		var report []string
		if err := openManualApplication(page, target.URL, &report); err != nil {
			return report, err
		}
		report = append(report, fmt.Sprintf("MANUAL opened %s (unsupported ATS %q — fill manually)", target.URL, target.ATS))
		return report, nil
	}
}

func dismissCookieBanner(page playwright.Page, report *[]string) {
	reject := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: cookieRejectRE})
	dismiss := page.Locator("button.cc-dismiss").Filter(playwright.LocatorFilterOptions{HasText: dismissRE})
	banner := reject.Or(dismiss).First()
	if err := banner.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(3500),
	}); err == nil {
		if err := banner.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(4000)}); err == nil {
			*report = append(*report, "OK cookie banner dismissed")
		}
	}
}

func openManualApplication(page playwright.Page, targetURL string, report *[]string) error {
	if _, err := page.Goto(targetURL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   playwright.Float(30000),
	}); err != nil {
		return err
	}
	dismissCookieBanner(page, report)
	return nil
}

func openApplication(page playwright.Page, targetURL string, report *[]string) error {
	if _, err := page.Goto(targetURL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   playwright.Float(30000),
	}); err != nil {
		return err
	}
	if !sameOrigin(page.URL(), targetURL) {
		return fmt.Errorf("application redirected to another origin: %s", page.URL())
	}
	dismissCookieBanner(page, report)
	return nil
}

func fillAshbyLocation(page playwright.Page, input playwright.Locator, value string) bool {
	if err := input.Click(); err != nil {
		return false
	}
	if err := input.Fill(value); err != nil {
		return false
	}
	time.Sleep(900 * time.Millisecond)
	opt := page.Locator(`[role="option"]`).First()
	if vis, _ := opt.IsVisible(); vis {
		if err := opt.Click(); err == nil {
			return true
		}
	}
	return false
}

func fillAshby(page playwright.Page, prof config.ApplicantProfile, job JobTarget) ([]string, error) {
	var report []string
	appURL := job.URL
	if !strings.HasSuffix(appURL, "/application") {
		appURL = strings.TrimRight(appURL, "/") + "/application"
	}
	if err := openApplication(page, appURL, &report); err != nil {
		return report, err
	}
	if err := page.Locator(`#_systemfield_name, input[name="_systemfield_name"]`).First().WaitFor(playwright.LocatorWaitForOptions{
		Timeout: playwright.Float(20000),
	}); err != nil {
		return report, err
	}
	time.Sleep(600 * time.Millisecond)

	// 1. Upload Resume FIRST so any Ashby autofill happens before we set exact values.
	if job.CVPath == "" {
		report = append(report, "MANUAL attach CV (PDF not configured)")
	} else {
		resume := page.Locator("#_systemfield_resume")
		if n, _ := resume.Count(); n == 0 {
			resume = page.Locator(`input[type="file"]`).First()
		} else {
			resume = resume.First()
		}
		if n, _ := resume.Count(); n > 0 {
			if err := resume.SetInputFiles(job.CVPath); err == nil {
				report = append(report, "OK resume -> "+job.CVFilename)
				time.Sleep(1500 * time.Millisecond)
			} else {
				report = append(report, "MANUAL resume ("+firstLine(err)+")")
			}
		} else {
			report = append(report, "MANUAL resume input not found")
		}
	}

	// 2. Name & Email
	wantName := prof.FullName
	if job.Schema != nil {
		for _, f := range job.Schema.Fields {
			if f.Path == "_systemfield_name" {
				tl := strings.ToLower(f.Title)
				if strings.Contains(tl, "legal") && prof.LegalFullName != "" {
					wantName = prof.LegalFullName
				} else if tl == "first name" && prof.FirstName != "" {
					wantName = prof.FirstName
				}
			}
		}
	}
	if el := page.Locator("#_systemfield_name"); hasCount(el) {
		if err := el.Fill(wantName); err == nil {
			report = append(report, "OK name -> "+wantName)
		}
	}
	if el := page.Locator("#_systemfield_email"); hasCount(el) {
		if err := el.Fill(job.EmailAlias); err == nil {
			report = append(report, "OK email -> "+job.EmailAlias)
		}
	}
	if el := page.Locator("#_systemfield_phone"); hasCount(el) && prof.Phone != "" {
		if err := el.Fill(prof.Phone); err == nil {
			report = append(report, "OK phone -> "+prof.Phone)
		}
	}

	// 3. System location if present
	if job.Schema != nil && prof.LocationDisplay != "" {
		for _, f := range job.Schema.Fields {
			if f.Path == "_systemfield_location" {
				locInput := page.Locator(`input[id="_systemfield_location"], input[placeholder*="Start typing"]`).First()
				if hasCount(locInput) && fillAshbyLocation(page, locInput, prof.LocationDisplay) {
					report = append(report, "OK location")
				} else {
					report = append(report, "MANUAL choose candidate city")
				}
				break
			}
		}
	}

	// 4. Custom fields
	coverLetterAttached := false
	if job.Schema != nil {
		for _, field := range job.Schema.Fields {
			if strings.EqualFold(field.Type, "file") && !strings.HasPrefix(field.Path, "_systemfield_") && isCoverLetterLabel(field.Title) {
				if job.CoverLetterPDFPath != "" {
					fid := field.Path
					el := page.Locator(fmt.Sprintf(`input[type="file"][id=%q], input[type="file"][name=%q]`, fid, fid)).First()
					if !hasCount(el) {
						el = page.Locator(fmt.Sprintf(`label[for=%q]`, fid)).Locator("..").Locator(`input[type="file"]`).First()
					}
					if hasCount(el) {
						if err := el.SetInputFiles(job.CoverLetterPDFPath); err == nil {
							report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), job.CoverLetterPDFFilename))
							coverLetterAttached = true
						} else {
							report = append(report, fmt.Sprintf("MANUAL %s (%s)", truncate(field.Title, 38), firstLine(err)))
						}
					} else {
						report = append(report, fmt.Sprintf("MANUAL %s (file input not found)", truncate(field.Title, 38)))
					}
				} else if field.Required {
					report = append(report, "MANUAL "+truncate(field.Title, 55))
				}
				continue
			}

			ans := ResolveAnswer(prof, job, field)
			if ans == nil && job.CoverLetter != "" && isCoverLetterLabel(field.Title) && !strings.HasPrefix(field.Path, "_systemfield_") {
				ft := strings.ToLower(strings.TrimSpace(field.Type))
				if ft == "longtext" || ft == "textarea" || ft == "long_text" || ft == "string" {
					ans = &ResolvedFieldAnswer{Value: job.CoverLetter, Kind: "text"}
					coverLetterAttached = true
				}
			}
			if ans == nil {
				if field.Required && !strings.HasPrefix(field.Path, "_systemfield_") {
					report = append(report, "MANUAL "+truncate(field.Title, 55))
				}
				continue
			}
			fid := field.Path
			switch ans.Kind {
			case "text", "number", "date":
				el := page.Locator(fmt.Sprintf(`[id=%q], [name=%q]`, fid, fid)).First()
				if hasCount(el) {
					val := fmt.Sprint(ans.Value)
					if err := el.Fill(val); err == nil {
						report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(val, 45)))
					} else {
						report = append(report, fmt.Sprintf("MANUAL %s (%s)", truncate(field.Title, 38), firstLine(err)))
					}
				} else {
					report = append(report, fmt.Sprintf("MANUAL %s (input not found)", truncate(field.Title, 38)))
				}

			case "location":
				el := page.Locator(fmt.Sprintf(`[id=%q], [name=%q]`, fid, fid)).First()
				if hasCount(el) && fillAshbyLocation(page, el, fmt.Sprint(ans.Value)) {
					report = append(report, "OK "+truncate(field.Title, 38))
				} else {
					report = append(report, "MANUAL "+truncate(field.Title, 38))
				}

			case "boolean":
				want := "No"
				if b, ok := ans.Value.(bool); ok && b {
					want = "Yes"
				}
				group := page.Locator(fmt.Sprintf(`label[for=%q]`, fid)).Locator("..")
				btn := group.Locator(fmt.Sprintf(`button:has-text(%q)`, want)).First()
				if hasCount(btn) && btn.Click() == nil {
					report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), want))
				} else {
					report = append(report, fmt.Sprintf("MANUAL %s -> want %s", truncate(field.Title, 38), want))
				}

			case "select":
				want := fmt.Sprint(ans.Value)
				scope := page.Locator(fmt.Sprintf(`label[for=%q]`, fid)).Locator("..")
				var radio playwright.Locator
				if hasCount(scope) {
					radio = scope.Locator(fmt.Sprintf(`label:has-text(%q)`, truncate(want, 35))).First()
				} else {
					radio = page.Locator(fmt.Sprintf(`label:has-text(%q)`, truncate(want, 35))).First()
				}
				if vis, _ := radio.IsVisible(); vis && radio.Click() == nil {
					report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(want, 30)))
					continue
				}
				el := page.Locator(fmt.Sprintf(`[id=%q], [name=%q]`, fid, fid)).First()
				if hasCount(el) && el.Click() == nil {
					time.Sleep(350 * time.Millisecond)
					opt := page.Locator(`[role="option"]`).Filter(playwright.LocatorFilterOptions{HasText: truncate(want, 35)}).First()
					if vis, _ := opt.IsVisible(); vis && opt.Click() == nil {
						report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(want, 30)))
					} else {
						_ = page.Keyboard().Press("Escape")
						report = append(report, "MANUAL "+truncate(field.Title, 38))
					}
				} else {
					report = append(report, fmt.Sprintf("MANUAL %s -> want %s", truncate(field.Title, 38), truncate(want, 30)))
				}

			case "multiselect":
				wants, _ := ans.Value.([]string)
				for _, w := range wants {
					scope := page.Locator(fmt.Sprintf(`label[for=%q]`, fid)).Locator("..")
					var chk playwright.Locator
					if hasCount(scope) {
						chk = scope.Locator(fmt.Sprintf(`label:has-text(%q)`, truncate(w, 40))).First()
					} else {
						chk = page.Locator(fmt.Sprintf(`label:has-text(%q)`, truncate(w, 40))).First()
					}
					if vis, _ := chk.IsVisible(); vis && chk.Click() == nil {
						report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(w, 30)))
					} else {
						report = append(report, fmt.Sprintf("MANUAL %s -> want %s", truncate(field.Title, 38), truncate(w, 30)))
					}
				}
			}
		}
	}
	// 5. Fallback scan for cover-letter file inputs (never touching #_systemfield_resume)
	if !coverLetterAttached && job.CoverLetterPDFPath != "" {
		fileInputs := page.Locator(`input[type="file"]`)
		cnt, _ := fileInputs.Count()
		for i := 0; i < cnt; i++ {
			fi := fileInputs.Nth(i)
			metaAny, err := fi.Evaluate(`el => {
				const id = el.id || "";
				const name = el.name || "";
				const aria = el.getAttribute("aria-label") || "";
				const lbl = id ? (document.querySelector('label[for="' + CSS.escape(id) + '"]')?.innerText || "") : "";
				const box = el.closest('[class*="field"], [class*="Field"], fieldset, label, section, div')?.innerText || "";
				return { id, name, text: [id, name, aria, lbl, box.slice(0, 200)].join(" ") };
			}`, nil)
			if err != nil {
				continue
			}
			m, _ := metaAny.(map[string]any)
			id, _ := m["id"].(string)
			name, _ := m["name"].(string)
			text, _ := m["text"].(string)
			if id == "_systemfield_resume" || name == "_systemfield_resume" {
				continue
			}
			if isCoverLetterLabel(text) {
				if err := fi.SetInputFiles(job.CoverLetterPDFPath); err == nil {
					report = append(report, "OK cover_letter -> "+job.CoverLetterPDFFilename)
				} else {
					report = append(report, "MANUAL cover_letter ("+firstLine(err)+")")
				}
				break
			}
		}
	}
	return report, nil
}

func fillGreenhouseSelect(root playwright.Frame, id, optionText string) bool {
	input := root.Locator(fmt.Sprintf(`[id=%q]`, id)).First()
	if vis, _ := input.IsVisible(); !vis {
		return false
	}
	_ = input.ScrollIntoViewIfNeeded()
	if err := input.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(5000)}); err != nil {
		return false
	}
	if tag, err := input.Evaluate(`el => el.tagName`, nil); err == nil && tag == "INPUT" {
		_ = input.Fill(optionText)
	}
	exact := root.GetByRole("option", playwright.FrameGetByRoleOptions{Name: optionText, Exact: playwright.Bool(true)})
	fuzzy := root.GetByRole("option", playwright.FrameGetByRoleOptions{Name: optionText})
	opt := exact.Or(fuzzy).First()
	if err := opt.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(2500),
	}); err == nil {
		if err := opt.Click(); err == nil {
			return true
		}
	}
	_ = input.Press("Escape")
	return false
}

func fillGreenhouse(page playwright.Page, prof config.ApplicantProfile, job JobTarget) ([]string, error) {
	var report []string
	if err := openApplication(page, job.URL, &report); err != nil {
		return report, err
	}

	root := page.MainFrame()
	// Detect embedded Greenhouse iframe if present.
	embed := page.Locator(`iframe[src^="https://job-boards.greenhouse.io/embed/job_app"]`).First()
	if hasCount(embed) {
		if eh, err := embed.ElementHandle(); err == nil && eh != nil {
			if frame, err := eh.ContentFrame(); err == nil && frame != nil {
				root = frame
			}
		}
	}

	if err := root.Locator("#first_name, #apply-first_name").First().WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(20000),
	}); err != nil {
		return report, err
	}

	prefix := ""
	if vis, _ := root.Locator("#apply-first_name").IsVisible(); vis {
		prefix = "apply-"
	}

	// 1. Resume first
	if job.CVPath == "" {
		report = append(report, "MANUAL attach CV (PDF not configured)")
	} else {
		resume := root.Locator(`#resume, #apply-resume, input[type="file"][name*="resume"]`).First()
		if hasCount(resume) {
			if err := resume.SetInputFiles(job.CVPath); err == nil {
				report = append(report, "OK resume -> "+job.CVFilename)
				time.Sleep(1200 * time.Millisecond)
			} else {
				report = append(report, "MANUAL resume ("+firstLine(err)+")")
			}
		} else {
			report = append(report, "MANUAL resume input not found")
		}
	}

	// 1b. Cover letter (file upload preferred, fallback to text area)
	if job.CoverLetterPDFPath != "" || job.CoverLetter != "" {
		clAttached := false
		if job.CoverLetterPDFPath != "" {
			clFile := root.Locator(`#cover_letter, #apply-cover_letter, input[type="file"][name*="cover"]`).First()
			if hasCount(clFile) {
				if err := clFile.SetInputFiles(job.CoverLetterPDFPath); err == nil {
					report = append(report, "OK cover_letter -> "+job.CoverLetterPDFFilename)
					clAttached = true
				} else {
					report = append(report, "MANUAL cover_letter ("+firstLine(err)+")")
				}
			}
		}
		if !clAttached && job.CoverLetter != "" {
			clText := root.Locator(`#cover_letter_text, textarea[name*="cover"]`).First()
			if hasCount(clText) {
				if err := clText.Fill(job.CoverLetter); err == nil {
					report = append(report, "OK cover_letter (text)")
				}
			}
		}
	}

	// 2. Standard fields
	for _, pair := range [][3]string{
		{"first_name", prof.FirstName, "first_name"},
		{"last_name", prof.LastName, "last_name"},
		{"preferred_name", prof.FirstName, "preferred first name"},
		{"email", job.EmailAlias, "email"},
	} {
		if pair[1] == "" {
			continue
		}
		el := root.Locator("#" + prefix + pair[0]).First()
		if hasCount(el) && el.Fill(pair[1]) == nil {
			report = append(report, fmt.Sprintf("OK %s -> %s", pair[2], pair[1]))
		}
	}

	countryID := "country"
	if prefix != "" {
		countryID = "apply-phone-country"
	}
	if hasCount(root.Locator("#"+countryID)) && prof.Country != "" {
		if fillGreenhouseSelect(root, countryID, prof.Country) {
			report = append(report, "OK phone country")
		} else {
			report = append(report, "MANUAL phone country")
		}
	}
	if el := root.Locator("#" + prefix + "phone").First(); hasCount(el) && prof.Phone != "" {
		if el.Fill(prof.Phone) == nil {
			report = append(report, "OK phone -> "+prof.Phone)
		}
	}
	if el := root.Locator("#candidate-location").First(); hasCount(el) && prof.LocationDisplay != "" {
		_ = el.Click()
		_ = el.Fill(prof.LocationDisplay)
		time.Sleep(900 * time.Millisecond)
		opt := root.GetByRole("option", playwright.FrameGetByRoleOptions{Name: hagueRE}).First()
		if vis, _ := opt.IsVisible(); vis && opt.Click() == nil {
			report = append(report, "OK candidate location")
		} else {
			report = append(report, "MANUAL choose candidate city")
		}
	}

	// 3. Custom questions
	if job.Schema != nil {
		for _, field := range job.Schema.Fields {
			ans := ResolveAnswer(prof, job, field)
			if ans == nil {
				if field.Required {
					report = append(report, "MANUAL "+truncate(field.Title, 55))
				}
				continue
			}
			fid := prefix + field.Path
			switch ans.Kind {
			case "text", "number", "date":
				el := root.Locator(fmt.Sprintf(`[id=%q], [name=%q]`, fid, field.Path)).First()
				if hasCount(el) {
					_ = el.ScrollIntoViewIfNeeded()
					val := fmt.Sprint(ans.Value)
					if err := el.Fill(val); err == nil {
						report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(val, 45)))
					} else {
						report = append(report, fmt.Sprintf("MANUAL %s (%s)", truncate(field.Title, 38), firstLine(err)))
					}
				} else {
					report = append(report, fmt.Sprintf("MANUAL %s (input not found)", truncate(field.Title, 38)))
				}
			case "select":
				val := fmt.Sprint(ans.Value)
				if fillGreenhouseSelect(root, fid, val) {
					report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(val, 35)))
				} else {
					report = append(report, fmt.Sprintf("MANUAL %s -> %s", truncate(field.Title, 38), truncate(val, 35)))
				}
			case "multiselect":
				wants, _ := ans.Value.([]string)
				okAll := true
				for _, v := range wants {
					if !fillGreenhouseSelect(root, fid, v) {
						okAll = false
						break
					}
				}
				if okAll {
					report = append(report, "OK "+truncate(field.Title, 38))
				} else {
					report = append(report, "MANUAL "+truncate(field.Title, 38))
				}
			}
		}
	}
	return report, nil
}

func fillRecruitee(page playwright.Page, prof config.ApplicantProfile, job JobTarget) ([]string, error) {
	var report []string
	appURL := job.URL
	if !strings.HasSuffix(appURL, "/c/new") {
		appURL = strings.TrimRight(appURL, "/") + "/c/new"
	}
	if err := openApplication(page, appURL, &report); err != nil {
		return report, err
	}
	if err := page.Locator(`input[name="candidate.name"]`).First().WaitFor(playwright.LocatorWaitForOptions{
		Timeout: playwright.Float(20000),
	}); err != nil {
		return report, err
	}
	time.Sleep(600 * time.Millisecond)

	_ = page.Locator(`input[name="candidate.name"]`).Fill(prof.FullName)
	_ = page.Locator(`input[name="candidate.email"]`).Fill(job.EmailAlias)
	if prof.Phone != "" {
		_ = page.Locator(`input[name="candidate.phone"]`).Fill(prof.Phone)
	}
	if job.CVPath != "" {
		if el := page.Locator(`input[name="candidate.cv"]`); hasCount(el) {
			_ = el.SetInputFiles(job.CVPath)
		}
		report = append(report, fmt.Sprintf("OK name/email/phone/cv -> %s, %s", job.EmailAlias, job.CVFilename))
	} else {
		report = append(report, fmt.Sprintf("OK name/email/phone -> %s", job.EmailAlias))
		report = append(report, "MANUAL attach CV (PDF not configured)")
	}

	if job.CoverLetterPDFPath != "" || job.CoverLetter != "" {
		clAttached := false
		if job.CoverLetterPDFPath != "" {
			if clFile := page.Locator(`input[type="file"][name*="cover"]`).First(); hasCount(clFile) {
				if err := clFile.SetInputFiles(job.CoverLetterPDFPath); err == nil {
					report = append(report, "OK cover_letter -> "+job.CoverLetterPDFFilename)
					clAttached = true
				} else {
					report = append(report, "MANUAL cover_letter ("+firstLine(err)+")")
				}
			}
		}
		if !clAttached && job.CoverLetter != "" {
			if clText := page.Locator(`textarea[name="candidate.cover_letter"], textarea[name*="cover"]`).First(); hasCount(clText) {
				if err := clText.Fill(job.CoverLetter); err == nil {
					report = append(report, "OK cover_letter (text)")
				}
			}
		}
	}

	rawGroups, err := page.Evaluate(`() => {
		const hiddens = [...document.querySelectorAll('input[type="hidden"][name$=".openQuestionId"]')];
		return hiddens.map(h => {
			const m = h.name.match(/^candidate\.openQuestionAnswers\.(\d+)\.openQuestionId$/);
			const domId = m ? m[1] : "";
			const text = (h.parentElement?.innerText || "").replace(/\s+/g, " ").trim();
			return { domId, text };
		}).filter(g => g.domId);
	}`, nil)
	type domGroup struct {
		DomID string
		Text  string
	}
	var groups []domGroup
	if err == nil {
		if arr, ok := rawGroups.([]any); ok {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					did, _ := m["domId"].(string)
					txt, _ := m["text"].(string)
					groups = append(groups, domGroup{DomID: did, Text: txt})
				}
			}
		}
	}

	if job.Schema != nil {
		for _, field := range job.Schema.Fields {
			ans := ResolveAnswer(prof, job, field)
			if ans == nil {
				continue
			}
			needle := strings.ToLower(truncate(field.Title, 32))
			qid := ""
			for _, g := range groups {
				if strings.Contains(strings.ToLower(g.Text), needle) {
					qid = g.DomID
					break
				}
			}
			if qid == "" {
				report = append(report, fmt.Sprintf("MANUAL %s (DOM group not found)", truncate(field.Title, 38)))
				continue
			}
			if ans.Kind == "boolean" {
				idx := 1
				if b, ok := ans.Value.(bool); ok && b {
					idx = 0
				}
				radio := page.Locator(fmt.Sprintf(`input[name="candidate.openQuestionAnswers.%s.flag"]`, qid)).Nth(idx)
				if hasCount(radio) && radio.Check(playwright.LocatorCheckOptions{Force: playwright.Bool(true)}) == nil {
					yn := "No"
					if idx == 0 {
						yn = "Yes"
					}
					report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), yn))
					continue
				}
			}
			if ans.Kind == "select" {
				radios := page.Locator(fmt.Sprintf(`input[type="radio"][name="candidate.openQuestionAnswers.%s.content"]`, qid))
				cnt, _ := radios.Count()
				picked := false
				wantLow := strings.ToLower(fmt.Sprint(ans.Value))
				for i := 0; i < cnt; i++ {
					r := radios.Nth(i)
					lblVal, _ := r.Evaluate(`el => (el.closest("label") || el.parentElement)?.innerText?.trim() || ""`, nil)
					lbl, _ := lblVal.(string)
					if strings.Contains(strings.ToLower(lbl), wantLow) {
						if r.Check(playwright.LocatorCheckOptions{Force: playwright.Bool(true)}) == nil {
							report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), lbl))
							picked = true
							break
						}
					}
				}
				if picked {
					continue
				}
			}
			textEl := page.Locator(fmt.Sprintf(`input[name="candidate.openQuestionAnswers.%s.content"]:not([type="radio"]), textarea[name="candidate.openQuestionAnswers.%s.content"]`, qid, qid)).First()
			if hasCount(textEl) && textEl.Fill(fmt.Sprint(ans.Value)) == nil {
				report = append(report, fmt.Sprintf("OK %s -> %s", truncate(field.Title, 38), truncate(fmt.Sprint(ans.Value), 45)))
			} else {
				report = append(report, fmt.Sprintf("MANUAL %s -> want %v", truncate(field.Title, 38), ans.Value))
			}
		}
	}
	return report, nil
}

func fillLever(page playwright.Page, prof config.ApplicantProfile, job JobTarget) ([]string, error) {
	var report []string
	appURL := job.URL
	if !strings.HasSuffix(appURL, "/apply") {
		appURL = strings.TrimRight(appURL, "/") + "/apply"
	}
	if err := openApplication(page, appURL, &report); err != nil {
		return report, err
	}
	name := page.Locator(`input[name="name"]`).First()
	if err := name.WaitFor(playwright.LocatorWaitForOptions{Timeout: playwright.Float(15000)}); err != nil {
		return report, err
	}
	form := name.Locator(`xpath=ancestor::form[1]`)
	for _, kv := range [][2]string{
		{"name", prof.FullName},
		{"email", job.EmailAlias},
		{"phone", prof.Phone},
		{"location", prof.LocationDisplay},
		{"org", job.CurrentCompany},
		{"urls[LinkedIn]", prof.LinkedIn},
		{"urls[GitHub]", prof.GitHub},
		{"urls[Portfolio]", prof.Website},
	} {
		if kv[1] == "" {
			continue
		}
		in := form.Locator(fmt.Sprintf(`input[name=%q]`, kv[0])).First()
		if vis, _ := in.IsVisible(); vis {
			if in.Fill(kv[1], playwright.LocatorFillOptions{Timeout: playwright.Float(5000)}) == nil {
				report = append(report, "OK "+kv[0])
			}
		}
	}
	if job.CVPath == "" {
		report = append(report, "MANUAL attach CV (PDF not configured)")
	} else if resume := form.Locator(`input[type="file"][name="resume"]`); hasCount(resume) {
		if resume.SetInputFiles(job.CVPath) == nil {
			report = append(report, "OK resume -> "+job.CVFilename)
		} else {
			report = append(report, "MANUAL attach CV")
		}
	} else {
		report = append(report, "MANUAL attach CV")
	}

	if job.CoverLetterPDFPath != "" {
		if clFile := form.Locator(`input[type="file"][name*="cover"]`).First(); hasCount(clFile) {
			if err := clFile.SetInputFiles(job.CoverLetterPDFPath); err == nil {
				report = append(report, "OK cover_letter -> "+job.CoverLetterPDFFilename)
			} else {
				report = append(report, "MANUAL cover_letter ("+firstLine(err)+")")
			}
		}
	}

	questions, _ := form.Locator(".application-question").All()
	for _, q := range questions {
		if vis, _ := q.IsVisible(); !vis {
			continue
		}
		metaAny, err := q.Evaluate(`el => {
			const title = el.querySelector(".application-label")?.innerText || "";
			const controls = [...el.querySelectorAll("input:not([type=hidden]), textarea, select")];
			const required = title.includes("✱") || controls.some(c => c.required || c.getAttribute("aria-required") === "true");
			return { title, field: controls[0]?.name || "", required };
		}`, nil)
		if err != nil {
			continue
		}
		m, _ := metaAny.(map[string]any)
		rawTitle, _ := m["title"].(string)
		fieldName, _ := m["field"].(string)
		required, _ := m["required"].(bool)
		label := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawTitle), "✱"))
		if label == "" {
			continue
		}
		ans := ResolveAnswer(prof, job, FormField{Path: fieldName, Title: label, Type: "text", Required: required})
		if ans == nil {
			if required {
				report = append(report, "MANUAL "+truncate(label, 55))
			}
			continue
		}
		valStr := fmt.Sprint(ans.Value)
		if b, ok := ans.Value.(bool); ok {
			if b {
				valStr = "Yes"
			} else {
				valStr = "No"
			}
		}
		radio := q.GetByRole("radio", playwright.LocatorGetByRoleOptions{Name: valStr, Exact: playwright.Bool(true)})
		ta := q.Locator("textarea").First()
		inp := q.Locator(`input[type="text"], input:not([type])`).First()
		if hasCount(radio) && radio.Check(playwright.LocatorCheckOptions{Timeout: playwright.Float(5000)}) == nil {
			report = append(report, fmt.Sprintf("OK %s -> %s", truncate(label, 38), valStr))
		} else if vis, _ := ta.IsVisible(); vis && ta.Fill(valStr, playwright.LocatorFillOptions{Timeout: playwright.Float(5000)}) == nil {
			report = append(report, fmt.Sprintf("OK %s", truncate(label, 38)))
		} else if vis, _ := inp.IsVisible(); vis && inp.Fill(valStr, playwright.LocatorFillOptions{Timeout: playwright.Float(5000)}) == nil {
			report = append(report, fmt.Sprintf("OK %s -> %s", truncate(label, 38), truncate(valStr, 35)))
		} else if required {
			report = append(report, "MANUAL "+truncate(label, 55))
		}
	}
	return report, nil
}

func fillTeamtailor(page playwright.Page, prof config.ApplicantProfile, job JobTarget) ([]string, error) {
	var report []string
	appURL := job.URL
	if !strings.HasSuffix(appURL, "/applications/new") {
		appURL = strings.TrimRight(appURL, "/") + "/applications/new"
	}
	if err := openApplication(page, appURL, &report); err != nil {
		return report, err
	}

	ttDecline := page.Locator(`dialog[data-controller*="cookies"] button[data-action*="disableAll"]`).First()
	if err := ttDecline.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(6000),
	}); err == nil {
		if ttDecline.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(5000)}) == nil {
			report = append(report, "OK Teamtailor cookie dialog dismissed")
			time.Sleep(400 * time.Millisecond)
		}
	}

	form := page.Locator("#job-application-form").First()
	if err := form.WaitFor(playwright.LocatorWaitForOptions{Timeout: playwright.Float(20000)}); err != nil {
		return report, err
	}
	time.Sleep(500 * time.Millisecond)

	prefs := job.PreferredLocs
	if len(prefs) == 0 {
		prefs = []string{"Rotterdam", "Amsterdam", "Utrecht", "The Hague"}
	}

	// 1. Qualifying fieldsets first (Teamtailor locks Personal Info until answered)
	fieldsets := form.Locator("fieldset")
	fsCount, _ := fieldsets.Count()
	for i := 0; i < fsCount; i++ {
		fsEl := fieldsets.Nth(i)
		rawLegend, _ := fsEl.Locator("legend").First().InnerText()
		legend := strings.TrimSpace(wsCollapseRE.ReplaceAllString(requiredTagRE.ReplaceAllString(rawLegend, ""), " "))
		if legend == "" {
			continue
		}
		if strings.EqualFold(legend, "locations") {
			checked := false
			for _, pref := range prefs {
				lbl := fsEl.Locator("label", playwright.LocatorLocatorOptions{HasText: regexp.MustCompile("(?i)" + regexp.QuoteMeta(pref))}).First()
				if hasCount(lbl) {
					forID, _ := lbl.GetAttribute("for")
					var cb playwright.Locator
					if forID != "" {
						cb = form.Locator("#" + forID)
					} else {
						cb = lbl.Locator(`input[type="checkbox"]`).First()
					}
					if enabled, _ := cb.IsEnabled(); enabled && cb.Click() == nil {
						report = append(report, "OK Locations -> "+pref)
						checked = true
						break
					}
				}
			}
			if !checked {
				report = append(report, "MANUAL Locations")
			}
			continue
		}
		radios := fsEl.Locator(`input[type="radio"]`)
		if n, _ := radios.Count(); n >= 2 {
			ans := ResolveAnswer(prof, job, FormField{Path: fmt.Sprintf("tt_%d", i), Title: legend, Type: "boolean", Options: []string{"Yes", "No"}})
			if ans == nil {
				report = append(report, "MANUAL "+truncate(legend, 65))
				continue
			}
			wantVal := "false"
			if b, ok := ans.Value.(bool); ok && b {
				wantVal = "true"
			} else if strings.EqualFold(fmt.Sprint(ans.Value), "yes") {
				wantVal = "true"
			}
			radio := fsEl.Locator(fmt.Sprintf(`input[type="radio"][value=%q]`, wantVal)).First()
			if hasCount(radio) && radio.Click() == nil {
				yn := "No"
				if wantVal == "true" {
					yn = "Yes"
				}
				report = append(report, fmt.Sprintf("OK %s -> %s", truncate(legend, 50), yn))
				time.Sleep(200 * time.Millisecond)
			} else {
				report = append(report, "MANUAL "+truncate(legend, 65))
			}
		}
	}

	time.Sleep(400 * time.Millisecond)
	firstName := form.Locator("#candidate_first_name").First()
	if enabled, _ := firstName.IsEnabled(); !hasCount(firstName) || !enabled {
		report = append(report, "MANUAL Personal information is locked until qualifying questions are answered")
		return report, nil
	}

	// Re-check Locations inside unlocked section
	locFS := form.Locator("fieldset", playwright.LocatorLocatorOptions{
		Has: form.Locator("legend", playwright.LocatorLocatorOptions{HasText: locationsRE}),
	}).First()
	if hasCount(locFS) {
		if checkedN, _ := locFS.Locator(`input[type="checkbox"]:checked`).Count(); checkedN == 0 {
			for _, pref := range prefs {
				lbl := locFS.Locator("label", playwright.LocatorLocatorOptions{HasText: regexp.MustCompile("(?i)" + regexp.QuoteMeta(pref))}).First()
				if hasCount(lbl) {
					forID, _ := lbl.GetAttribute("for")
					var cb playwright.Locator
					if forID != "" {
						cb = form.Locator("#" + forID)
					} else {
						cb = lbl.Locator(`input[type="checkbox"]`).First()
					}
					if enabled, _ := cb.IsEnabled(); enabled && cb.Click() == nil {
						report = append(report, "OK Locations -> "+pref)
						break
					}
				}
			}
		}
	}

	// 2. Personal info
	for _, triple := range [][3]string{
		{"#candidate_first_name", prof.FirstName, "first_name"},
		{"#candidate_last_name", prof.LastName, "last_name"},
		{"#candidate_email", job.EmailAlias, "email"},
		{"#candidate_phone", prof.Phone, "phone"},
	} {
		if triple[1] == "" {
			continue
		}
		in := form.Locator(triple[0]).First()
		if hasCount(in) && in.Fill(triple[1], playwright.LocatorFillOptions{Timeout: playwright.Float(5000)}) == nil {
			report = append(report, fmt.Sprintf("OK %s -> %s", triple[2], triple[1]))
		}
	}

	// 3. CV upload via Teamtailor Dropzone file chooser
	if job.CVPath == "" {
		report = append(report, "MANUAL attach CV (PDF not configured)")
	} else {
		trigger := form.Locator(`#upload_resume_field [data-forms--inputs--upload-target="trigger"]`).First()
		if hasCount(trigger) {
			fc, err := page.ExpectFileChooser(func() error {
				return trigger.Click()
			}, playwright.PageExpectFileChooserOptions{Timeout: playwright.Float(8000)})
			if err == nil && fc != nil && fc.SetFiles(job.CVPath) == nil {
				report = append(report, "OK resume -> "+job.CVFilename)
				time.Sleep(1500 * time.Millisecond)
			} else {
				report = append(report, "MANUAL attach CV ("+firstLine(err)+")")
			}
		} else {
			report = append(report, "MANUAL attach CV")
		}
	}

	// 3b. Cover letter upload (Teamtailor Dropzone file chooser or file input, fallback textarea)
	clAttached := false
	if job.CoverLetterPDFPath != "" {
		clTrigger := form.Locator(`#upload_cover_letter_field [data-forms--inputs--upload-target="trigger"]`).First()
		if hasCount(clTrigger) {
			fc, err := page.ExpectFileChooser(func() error {
				return clTrigger.Click()
			}, playwright.PageExpectFileChooserOptions{Timeout: playwright.Float(8000)})
			if err == nil && fc != nil && fc.SetFiles(job.CoverLetterPDFPath) == nil {
				report = append(report, "OK cover_letter -> "+job.CoverLetterPDFFilename)
				clAttached = true
				time.Sleep(1000 * time.Millisecond)
			} else {
				report = append(report, "MANUAL cover_letter ("+firstLine(err)+")")
			}
		} else if clFile := form.Locator(`input[type="file"][name*="cover"]`).First(); hasCount(clFile) {
			if err := clFile.SetInputFiles(job.CoverLetterPDFPath); err == nil {
				report = append(report, "OK cover_letter -> "+job.CoverLetterPDFFilename)
				clAttached = true
			} else {
				report = append(report, "MANUAL cover_letter ("+firstLine(err)+")")
			}
		}
	}
	if !clAttached && job.CoverLetter != "" {
		if clText := form.Locator(`textarea[name*="cover_letter"], textarea[name*="cover"]`).First(); hasCount(clText) {
			if clText.Fill(job.CoverLetter, playwright.LocatorFillOptions{Timeout: playwright.Float(5000)}) == nil {
				report = append(report, "OK cover_letter (text)")
				clAttached = true
			}
		}
	}

	// 4. Custom textareas
	tas := form.Locator("textarea")
	taCount, _ := tas.Count()
	for i := 0; i < taCount; i++ {
		ta := tas.Nth(i)
		id, _ := ta.GetAttribute("id")
		name, _ := ta.GetAttribute("name")
		if clAttached && (strings.Contains(strings.ToLower(name), "cover") || strings.Contains(strings.ToLower(id), "cover")) {
			continue
		}
		labelText := ""
		if id != "" {
			labelText, _ = form.Locator(fmt.Sprintf(`label[for=%q]`, id)).First().InnerText()
			labelText = strings.TrimSpace(labelText)
		}
		var val any
		if job.CustomAnswers != nil {
			if v, ok := job.CustomAnswers[name]; ok {
				val = v
			} else if v, ok := job.CustomAnswers[id]; ok {
				val = v
			} else if labelText != "" {
				if v, ok := job.CustomAnswers[labelText]; ok {
					val = v
				}
			}
		}
		if val != nil {
			if ta.Fill(fmt.Sprint(val), playwright.LocatorFillOptions{Timeout: playwright.Float(5000)}) == nil {
				lbl := labelText
				if lbl == "" {
					lbl = name
				}
				report = append(report, "OK "+truncate(lbl, 50))
			}
		} else if labelText != "" {
			report = append(report, "MANUAL (optional/review) "+truncate(labelText, 65))
		}
	}

	report = append(report, "MANUAL Privacy policy consent & Submit")
	return report, nil
}

func hasCount(l playwright.Locator) bool {
	n, err := l.Count()
	return err == nil && n > 0
}
