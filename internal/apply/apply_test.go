package apply

import (
	"context"
	"testing"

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
