package apply

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func TestDetectATSAndHelpers(t *testing.T) {
	cases := map[string]string{
		"https://jobs.ashbyhq.com/linear/d3bc1ced-3ce4-4086-a050-555055dbb1ff": "ashby",
		"https://job-boards.greenhouse.io/catawiki/jobs/8404845":              "greenhouse",
		"https://www.storyblok.com/job?gh_jid=5036564101":                     "greenhouse",
		"https://talk360.recruitee.com/o/senior-full-stack-engineer":          "recruitee",
		"https://signicat.teamtailor.com/jobs/8691048-platform-engineer":      "teamtailor",
		"https://jobs.lever.co/insify/076b159a-2824-40fe-b00a-f3648f598093":   "lever",
		"https://example.com/careers/1":                                       "other",
	}
	for u, want := range cases {
		if got := DetectATS(u); got != want {
			t.Errorf("DetectATS(%q) = %q, want %q", u, got, want)
		}
	}

	prof := config.ApplicantProfile{
		EmailDomain: "example.dev",
		EmailMode:   "per-company",
	}
	if got := CompanyEmail("Together AI", prof); got != "togetherai@example.dev" {
		t.Fatalf("CompanyEmail = %q", got)
	}
	if got := CVFilename("Senior / Staff Go Engineer", "vCluster Labs", "CV_Jane_Doe"); got != "CV_Jane_Doe_Senior_Staff_Go_Engineer_vCluster_Labs.pdf" {
		t.Fatalf("CVFilename = %q", got)
	}
}

func TestResolveAnswerAndConsentSafety(t *testing.T) {
	prof := config.ApplicantProfile{
		FirstName:               "Jane",
		LastName:                "Doe",
		FullName:                "Jane Doe",
		LegalFullName:           "Jane M. Doe",
		Country:                 "Netherlands",
		LocationDisplay:         "The Hague, Netherlands",
		EUCitizen:               true,
		AuthorizedInNL:          true,
		RequiresVisaSponsorship: false,
		NoticePeriod:            "One month",
		EarliestStartDate:       "2027-02-01",
		GitHub:                  "https://github.com/janedoe",
		SalaryTierAnnualEur:     config.SalaryTiers{High: 115000, Mid: 95000, NL: 90000},
	}
	job := JobTarget{
		ID:        1,
		Company:   "Linear",
		SalaryAsk: "€120,000 gross/year",
		CustomAnswers: map[string]any{
			"q_custom":             "Saved answer from DB",
			"consent_field":        true,
			"Why do you want this": "By title answer",
		},
	}

	// Consent / privacy / signature fields MUST NEVER be resolved even if present in CustomAnswers.
	for _, title := range []string{
		"I agree to the Privacy Policy",
		"Consent for retaining your data",
		"Type your name to sign your application",
	} {
		if got := ResolveAnswer(prof, job, FormField{Path: "consent_field", Title: title, Type: "boolean"}); got != nil {
			t.Fatalf("expected nil for legal/consent field %q, got %+v", title, got)
		}
	}

	// DB custom answer by path & by title.
	if got := ResolveAnswer(prof, job, FormField{Path: "q_custom", Title: "Tell us more", Type: "String"}); got == nil || got.Value != "Saved answer from DB" {
		t.Fatalf("expected DB path answer, got %+v", got)
	}
	if got := ResolveAnswer(prof, job, FormField{Path: "other_id", Title: "Why do you want this", Type: "String"}); got == nil || got.Value != "By title answer" {
		t.Fatalf("expected DB title answer, got %+v", got)
	}

	// Work auth selects EU citizen option when available.
	if got := ResolveAnswer(prof, job, FormField{
		Path:    "auth",
		Title:   "Are you legally authorized to work in the Netherlands?",
		Type:    "ValueSelect",
		Options: []string{"Yes, EU citizen", "Yes, work permit", "No"},
	}); got == nil || got.Value != "Yes, EU citizen" || got.Kind != "select" {
		t.Fatalf("unexpected work auth resolution: %+v", got)
	}

	// Salary uses job.SalaryAsk for text fields and calibrated number for numeric fields.
	if got := ResolveAnswer(prof, job, FormField{Path: "sal1", Title: "What are your salary expectations?", Type: "String"}); got == nil || got.Value != "€120,000 gross/year" {
		t.Fatalf("unexpected text salary: %+v", got)
	}
	if got := ResolveAnswer(prof, job, FormField{Path: "sal2", Title: "Expected salary", Type: "Number"}); got == nil || got.Value != "115000" || got.Kind != "number" {
		t.Fatalf("unexpected numeric salary: %+v", got)
	}
}

func TestLoadTargetsReadsApplicationFromDB(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "jobicy", URL: "https://jobicy.com/jobs/123", Title: "Backend Engineer", Company: "Acme"},
	})
	direct := "https://jobs.lever.co/acme/abc"
	ats := "lever"
	sal := "€95,000"
	schema := `{"fields":[{"path":"q1","title":"Why Acme?","type":"String","required":true}]}`
	_, err = st.UpsertApplication(1, store.ApplicationPatch{
		ApplyURL:       &direct,
		ATSType:        &ats,
		SalaryAsk:      &sal,
		FormSchemaJSON: &schema,
		Answers:        map[string]any{"q1": "Great Go team"},
	})
	if err != nil {
		t.Fatal(err)
	}

	prof := config.ApplicantProfile{EmailDomain: "example.dev", EmailMode: "per-company"}
	targets, err := LoadTargets(context.Background(), st, prof, "CV_Jane", []int64{1}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].URL != direct || targets[0].ATS != "lever" || targets[0].EmailAlias != "acme@example.dev" || targets[0].SalaryAsk != sal {
		t.Fatalf("unexpected target: %+v", targets)
	}
	if targets[0].Schema == nil || len(targets[0].Schema.Fields) != 1 || targets[0].CustomAnswers["q1"] != "Great Go team" {
		t.Fatalf("expected DB schema and answers loaded: %+v", targets[0])
	}
}

func TestFetchAshbySchemaScalarField(t *testing.T) {
	var seenQuery string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OperationName string         `json:"operationName"`
			Query         string         `json:"query"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode graphql body: %v", err)
			http.Error(w, "bad body", 400)
			return
		}
		seenQuery = body.Query
		// Ashby rejects queries that specify subfields under the `field` JSON! scalar.
		if strings.Contains(body.Query, "field {") || strings.Contains(body.Query, "field{") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"errors":[{"message":"Field \"field\" must not have a selection since type \"JSON!\" has no subfields."}]}`))
			return
		}
		if body.Variables["jobPostingId"] == "00000000-0000-0000-0000-000000000000" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"jobPosting":null}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"jobPosting": {
					"id": "d3bc1ced-3ce4-4086-a050-555055dbb1ff",
					"title": "Senior Backend Engineer",
					"applicationForm": {
						"sections": [{
							"title": "Questions",
							"fieldEntries": [
								{
									"isRequired": true,
									"field": {
										"path": "q_salary",
										"title": "Expected salary",
										"type": "String"
									}
								},
								{
									"isRequired": false,
									"field": "{\"path\":\"q_auth\",\"title\":\"Work authorization\",\"type\":\"ValueSelect\",\"selectableValues\":[{\"label\":\"EU Citizen\",\"value\":\"eu\"}]}"
								}
							]
						}]
					}
				}
			}
		}`))
	}))
	defer ts.Close()

	origURL := AshbyGraphQLURL
	AshbyGraphQLURL = ts.URL
	defer func() { AshbyGraphQLURL = origURL }()

	schema, err := FetchAshbySchemaWithClient(context.Background(), ts.Client(), "https://jobs.ashbyhq.com/linear/d3bc1ced-3ce4-4086-a050-555055dbb1ff")
	if err != nil {
		t.Fatalf("FetchAshbySchemaWithClient failed: %v (query=%s)", err, seenQuery)
	}
	if schema.Title != "Senior Backend Engineer" || len(schema.Fields) != 2 {
		t.Fatalf("unexpected schema: %+v", schema)
	}
	if schema.Fields[0].Path != "q_salary" || !schema.Fields[0].Required {
		t.Fatalf("unexpected field[0]: %+v", schema.Fields[0])
	}
	if schema.Fields[1].Path != "q_auth" || len(schema.Fields[1].Options) != 1 || schema.Fields[1].Options[0] != "EU Citizen" {
		t.Fatalf("unexpected field[1]: %+v", schema.Fields[1])
	}

	// Null jobPosting without GraphQL errors returns ErrPostingClosed.
	_, err = FetchAshbySchemaWithClient(context.Background(), ts.Client(), "https://jobs.ashbyhq.com/linear/00000000-0000-0000-0000-000000000000")
	if !errors.Is(err, ErrPostingClosed) {
		t.Fatalf("expected ErrPostingClosed, got %v", err)
	}
}

func TestFetchFormDetectsClosedAndRedirects(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dead":
			http.NotFound(w, r)
		case "/redir-error":
			http.Redirect(w, r, "/careers?error=true", http.StatusFound)
		case "/careers":
			_, _ = w.Write([]byte("<html><title>Careers</title><body>Error</body></html>"))
		case "/closed-banner":
			_, _ = w.Write([]byte("<html><body><p>The job you are looking for is no longer open.</p></body></html>"))
		case "/live":
			_, _ = w.Write([]byte("<html><title>Backend Engineer</title><body><h1>Apply now</h1><p>Please write your answers in your own words without AI.</p></body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	for _, tc := range []struct {
		path       string
		wantClosed bool
	}{
		{"/dead", true},
		{"/redir-error", true},
		{"/closed-banner", true},
		{"/live", false},
	} {
		res, err := FetchForm(context.Background(), ts.URL+tc.path, ts.Client())
		if err != nil {
			t.Fatalf("FetchForm(%s) unexpected err: %v", tc.path, err)
		}
		if res.Closed != tc.wantClosed {
			t.Fatalf("FetchForm(%s) Closed=%v (reason=%q), want %v", tc.path, res.Closed, res.ClosedReason, tc.wantClosed)
		}
		if tc.path == "/live" && !strings.Contains(res.PageSnippet, "without AI") {
			t.Fatalf("expected page snippet on /live, got %q", res.PageSnippet)
		}
	}
}

func TestExtractCDPPort(t *testing.T) {
	valid := map[string]int{
		"http://127.0.0.1:9222":                         9222,
		"http://localhost:9333/":                        9333,
		"ws://127.0.0.1:9444/devtools/browser/abc-123":  9444,
		"127.0.0.1:9229":                                9229,
		"https://127.0.0.1:19222/json/version":          19222,
	}
	for raw, want := range valid {
		got, err := ExtractCDPPort(raw)
		if err != nil {
			t.Errorf("ExtractCDPPort(%q) unexpected error: %v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("ExtractCDPPort(%q) = %d, want %d", raw, got, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"http://127.0.0.1",
		"http://127.0.0.1:0",
		"http://127.0.0.1:70000",
		"http://127.0.0.1:notaport",
	}
	for _, raw := range invalid {
		if port, err := ExtractCDPPort(raw); err == nil {
			t.Errorf("ExtractCDPPort(%q) expected error, got port %d", raw, port)
		}
	}
}

func TestEnsureCDPBrowserProbesExistingEndpoint(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"Browser": "Brave/131.0",
			"Protocol-Version": "1.3",
			"webSocketDebuggerUrl": "ws://127.0.0.1:9222/devtools/browser/test-id"
		}`))
	}))
	defer ts.Close()

	// Even with a nonexistent BrowserBin and AutoLaunch=true, EnsureCDPBrowser must return
	// immediately when /json/version responds, without attempting to spawn any browser.
	info, err := EnsureCDPBrowser(context.Background(), CDPConfig{
		CDPURL:       ts.URL,
		BrowserBin:   "/nonexistent/should-not-be-launched",
		AutoLaunch:   true,
		ProbeTimeout: 500 * time.Millisecond,
		HTTPClient:   ts.Client(),
	})
	if err != nil {
		t.Fatalf("EnsureCDPBrowser failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly 1 /json/version probe, got %d", hits.Load())
	}
	if info.Launched {
		t.Fatalf("expected Launched=false when CDP endpoint is already reachable")
	}
	if info.Browser != "Brave/131.0" || !strings.Contains(info.WebSocketDebuggerURL, "test-id") {
		t.Fatalf("unexpected CDPVersionInfo: %+v", info)
	}

	// When unreachable and AutoLaunch=false, EnsureCDPBrowser returns a clear error.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer dead.Close()

	if _, err := EnsureCDPBrowser(context.Background(), CDPConfig{
		CDPURL:       dead.URL,
		AutoLaunch:   false,
		ProbeTimeout: 200 * time.Millisecond,
		HTTPClient:   dead.Client(),
	}); err == nil {
		t.Fatalf("expected error when CDP endpoint is unreachable and AutoLaunch=false")
	}
}

func TestBuildStageResult(t *testing.T) {
	target := JobTarget{
		ID:         42,
		Company:    "Linear",
		Title:      "Senior Go Engineer",
		ATS:        "ashby",
		URL:        "https://jobs.ashbyhq.com/linear/abc/application",
		CVFilename: "CV_Jane_Doe_Senior_Go_Engineer_Linear.pdf",
	}
	report := []string{
		"OK cookie banner dismissed",
		"OK resume -> CV_Jane_Doe_Senior_Go_Engineer_Linear.pdf",
		"OK name -> Jane Doe",
		"OK email -> linear@example.dev",
		"MANUAL I agree to the Privacy Policy",
		"MANUAL CAPTCHA & Submit",
		"extra info note",
	}

	res := BuildStageResult(target, report, "http://127.0.0.1:9222", "CV warning")
	if res.JobID != 42 || res.Company != "Linear" || res.ATS != "ashby" {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if res.CVFileName != target.CVFilename || res.CDPURL != "http://127.0.0.1:9222" || res.Warning != "CV warning" {
		t.Fatalf("unexpected CV/CDP/Warning fields: %+v", res)
	}
	if res.FilledCount != 4 || res.ManualCount != 2 {
		t.Fatalf("expected filled=4 manual=2, got filled=%d manual=%d", res.FilledCount, res.ManualCount)
	}
	if len(res.ManualFields) != 2 || res.ManualFields[0] != "I agree to the Privacy Policy" || res.ManualFields[1] != "CAPTCHA & Submit" {
		t.Fatalf("unexpected ManualFields: %+v", res.ManualFields)
	}
	if len(res.Fields) != 7 {
		t.Fatalf("expected 7 field logs, got %d", len(res.Fields))
	}
	if res.Fields[1].Status != "ok" || res.Fields[1].Field != "resume" || res.Fields[1].Value != target.CVFilename {
		t.Fatalf("unexpected parsed OK field[1]: %+v", res.Fields[1])
	}
	if res.Fields[6].Status != "info" || res.Fields[6].Field != "extra info note" {
		t.Fatalf("unexpected parsed info field[6]: %+v", res.Fields[6])
	}
}

func TestResolveCDPConfigPrecedence(t *testing.T) {
	t.Setenv("JOBHUNT_CDP_URL", "http://127.0.0.1:9333/")
	t.Setenv("JOBHUNT_BROWSER_PROFILE", "/tmp/env-profile")
	t.Setenv("JOBHUNT_BROWSER_BIN", "/usr/bin/brave-browser")

	cfg := ResolveCDPConfig("", "", "")
	if cfg.CDPURL != "http://127.0.0.1:9333" || cfg.ProfileDir != "/tmp/env-profile" || cfg.BrowserBin != "/usr/bin/brave-browser" || !cfg.AutoLaunch {
		t.Fatalf("unexpected env-resolved CDPConfig: %+v", cfg)
	}

	override := ResolveCDPConfig("http://127.0.0.1:9444/", "/tmp/flag-profile", "/opt/brave")
	if override.CDPURL != "http://127.0.0.1:9444" || override.ProfileDir != "/tmp/flag-profile" || override.BrowserBin != "/opt/brave" {
		t.Fatalf("unexpected override CDPConfig: %+v", override)
	}
}

func TestSubmittedConfirmationAndBlankTabs(t *testing.T) {
	positives := []struct {
		cur, init, body string
	}{
		{"https://jobs.ashbyhq.com/doctolib/123", "https://jobs.ashbyhq.com/doctolib/123", "Success! Your application has been submitted."},
		{"https://jobs.eu.lever.co/tomtom/123/thanks", "https://jobs.eu.lever.co/tomtom/123/apply", "We appreciate your interest."},
		{"https://jibble-group.breezy.hr/p/abc/apply", "https://jibble-group.breezy.hr/p/abc/apply", "Application Submitted"},
		{"https://job-boards.greenhouse.io/acme/jobs/1", "https://job-boards.greenhouse.io/acme/jobs/1", "Thank you for applying to Acme."},
		{"https://acme.recruitee.com/o/eng/c/new", "https://acme.recruitee.com/o/eng/c/new", "We've received your application!"},
	}
	for _, tc := range positives {
		if !isSubmittedConfirmation(tc.cur, tc.init, tc.body) {
			t.Errorf("expected confirmation match for url=%q body=%q", tc.cur, tc.body)
		}
	}
	if isSubmittedConfirmation("https://jobs.ashbyhq.com/doctolib/123", "https://jobs.ashbyhq.com/doctolib/123", "Submit Application") {
		t.Errorf("unexpected false positive on form page")
	}
	if !isBlankTabURL("about:blank") || !isBlankTabURL("brave://newtab/") || isBlankTabURL("https://jobs.ashbyhq.com/x") {
		t.Errorf("unexpected isBlankTabURL behavior")
	}
}
