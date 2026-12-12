// Synthetic demo database seeder for the jobhunt portfolio showcase.
// All companies, postings, candidate data, answers, and emails below are
// 100% invented for portfolio demonstration — zero real personal data.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/moroz/reverse-ats/internal/mailcrypto"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/setup"
	"github.com/moroz/reverse-ats/internal/store"
)

const demoSecretKeyBase = "jobhunt-portfolio-demo-secret-key-base-not-for-production-2026"

type seedJob struct {
	URL            string
	Company        string
	Title          string
	Location       string
	Remote         string
	Status         model.Status
	SalaryMin      float64
	SalaryMax      float64
	Currency       string
	Score          int
	Verdict        string
	Pros           []string
	Cons           []string
	Summary        string
	Prefilter      string
	Description    string
	DaysAgo        int
	AppliedDaysAgo int
	QueueRank      int
	Note           string
	App            *seedApp
}

type seedApp struct {
	ApplyURL  string
	ATSType   string
	Alias     string
	SalaryAsk string
	CVVariant string
	Answers   map[string]string
	Notes     string
}

type seedEmail struct {
	Company    string
	Label      string
	Confidence string
	Evidence   string
	DaysAgo    int
	Archived   bool
	State      string
	From       string
	FromName   string
	To         string
	Subject    string
	Body       string
}

func main() {
	outDir := flag.String("out", "", "workspace directory to seed")
	flag.Parse()
	if *outDir == "" {
		fmt.Fprintln(os.Stderr, "usage: seed -out <workspace-dir>")
		os.Exit(2)
	}
	absDir, err := filepath.Abs(*outDir)
	if err != nil {
		panic(err)
	}
	// Reset workspace cleanly.
	_ = os.RemoveAll(absDir)

	// Avoid touching real user secrets.env or Turso credentials.
	_ = os.Setenv("JOBHUNT_SECRETS", filepath.Join(absDir, "demo-secrets.env"))
	_ = os.Setenv("JOBHUNT_TURSO_CONFIG", "")
	_ = os.Setenv("TURSO_DATABASE_URL", "")
	_ = os.Setenv("TURSO_AUTH_TOKEN", "")
	_ = os.Setenv("JOBHUNT_DB", filepath.Join(absDir, "data", "jobhunt.db"))

	opts := setup.Options{
		Dir:                    absDir,
		CandidateName:          "Marek Kowalski",
		RoleSummary:            "Senior Go & TypeScript backend/systems engineer, ~10 years. Strong in Postgres, distributed storage, and cloud infra.",
		Cities:                 []string{"Amsterdam", "Utrecht"},
		AcceptRemote:           true,
		MinSalary:              85000,
		Currency:               "EUR",
		EmailAliasDomain:       "kowalski.dev",
		LLMProvider:            "agent",
		StorageMode:            "sqlite",
		Harnesses:              []setup.Harness{setup.HarnessAgy, setup.HarnessClaude},
		InitGit:                false,
		CreateMiseTOML:         true,
		CreateApplicantProfile: true,
	}
	if _, err := setup.Apply(opts); err != nil {
		panic(err)
	}

	st, err := store.Open(store.OpenOptions{LocalPath: filepath.Join(absDir, "data", "jobhunt.db")})
	if err != nil {
		panic(err)
	}
	defer st.Close()

	cipher, err := mailcrypto.New(demoSecretKeyBase)
	if err != nil {
		panic(err)
	}

	now := time.Now().UTC()
	isoDaysAgo := func(d int) string {
		return now.Add(-time.Duration(d) * 24 * time.Hour).Format(time.RFC3339)
	}

	jobs := []seedJob{
		// Interviewing (2)
		{
			URL: "https://jobs.ashbyhq.com/kestreldb/staff-go-storage-engineer", Company: "KestrelDB",
			Title: "Staff Go Storage Engineer", Location: "Amsterdam, NL (Remote EU)", Remote: "remote",
			Status: model.StatusInterviewing, SalaryMin: 110000, SalaryMax: 130000, Currency: "EUR",
			Score: 94, Verdict: "apply",
			Pros:    []string{"Core Go storage engine & WAL replication", "Strong engineering-led product team", "Transparent €110k–€130k band, remote EU"},
			Cons:    []string{"Quarterly on-site in Amsterdam"},
			Summary: "Build durable Raft-backed storage nodes and zero-downtime compaction in Go for a multi-tenant time-series database.",
			Description: "KestrelDB builds high-throughput operational analytics storage written in Go. You will own WAL durability, snapshot streaming, and multi-region failover alongside a 12-person systems team.\n\nRequirements:\n- 7+ years production Go or Rust systems work\n- Deep understanding of SQLite/PostgreSQL storage internals, LSM trees, or Raft\n- Comfort working directly with customers on performance regressions",
			DaysAgo: 11, AppliedDaysAgo: 9,
			Note: "Recruiter screen went well; technical deep-dive on storage internals scheduled for Thursday 14:00 CET.",
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/kestreldb/staff-go-storage-engineer/application",
				ATSType:   "ashby",
				Alias:     "kestreldb@kowalski.dev",
				SalaryAsk: "€120,000 gross/yr",
				CVVariant: "CV_Marek_Kowalski_Go_Systems.pdf",
				Answers: map[string]string{
					"Why KestrelDB?":                      "I enjoy working close to storage engines and durability invariants. I built a zero-CGO local-first SQLite sync layer and enjoy debugging WAL/locking edge cases.",
					"Work authorization in Netherlands?":  "Yes — EU citizen residing in Amsterdam, no sponsorship required.",
					"Annual salary expectation (EUR)":     "120000",
					"Notice period":                       "1 month",
				},
				Notes: "Submitted via Ashby with custom Go systems CV.",
			},
		},
		{
			URL: "https://boards.greenhouse.io/veldpay/jobs/7182901", Company: "VeldPay",
			Title: "Principal Backend Engineer (Payments Ledger)", Location: "Amsterdam, NL (Hybrid)", Remote: "hybrid",
			Status: model.StatusInterviewing, SalaryMin: 105000, SalaryMax: 125000, Currency: "EUR",
			Score: 91, Verdict: "apply",
			Pros:    []string{"Double-entry ledger & Postgres focus", "Strong security/cryptography culture", "Amsterdam office 2d/wk optional"},
			Cons:    []string{"Regulated fintech compliance overhead"},
			Summary: "Lead ledger correctness, idempotent SEPA settlement workers, and webhook signing for a European B2B payments processor.",
			Description: "VeldPay processes B2B treasury and SEPA instant payouts across the Benelux. You will design idempotent settlement pipelines in Go and PostgreSQL 17, plus Ed25519 webhook signing for merchant integrations.",
			DaysAgo: 14, AppliedDaysAgo: 12,
			Note: "Passed system design round; final founder chat next Tuesday.",
			App: &seedApp{
				ApplyURL:  "https://boards.greenhouse.io/veldpay/jobs/7182901#app",
				ATSType:   "greenhouse",
				Alias:     "veldpay@kowalski.dev",
				SalaryAsk: "€115,000 gross/yr",
				CVVariant: "CV_Marek_Kowalski_Backend.pdf",
				Answers: map[string]string{
					"Experience with double-entry ledgers or idempotent queues?": "Designed transactional outbox pipelines in Postgres with advisory locks and idempotency keys for high-volume webhook delivery.",
					"Desired annual base salary":                                 "€115,000",
				},
			},
		},

		// Shortlisted & Queued (7)
		{
			URL: "https://careers.nordicledger.io/o/senior-platform-engineer-go", Company: "NordicLedger",
			Title: "Senior Platform Engineer (Go & Postgres)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 95000, SalaryMax: 112000, Currency: "EUR",
			Score: 93, Verdict: "apply",
			Pros:    []string{"Go + PostgreSQL core stack", "Async-first European remote team", "Strong open-source contributor culture"},
			Cons:    []string{"Previously rejected for Staff role in 2025 (new team/scope)"},
			Summary: "Build multi-tenant reconciliation pipelines and developer tooling in Go and TypeScript.",
			Description: "NordicLedger powers automated bookkeeping and VAT reconciliation for European SMBs. Our platform team maintains Go ingestion services, Postgres partitioning, and internal CLI tooling.",
			DaysAgo: 3, QueueRank: 1,
			App: &seedApp{
				ApplyURL:  "https://careers.nordicledger.io/o/senior-platform-engineer-go/c/new",
				ATSType:   "recruitee",
				Alias:     "nordicledger@kowalski.dev",
				SalaryAsk: "€105,000 gross/yr",
				CVVariant: "CV_Marek_Kowalski_Go_Systems.pdf",
				Answers: map[string]string{
					"Why are you interested in NordicLedger?": "Clean Go + Postgres architecture and EU-native remote culture. I have worked on multi-currency invoicing and strict audit trails.",
					"Salary expectation":                      "€105,000",
				},
				Notes: "Queue #1 — form schema cached, ready for `jobhunt apply next`.",
			},
		},
		{
			URL: "https://jobs.ashbyhq.com/heliostelemetry/senior-backend-go", Company: "Helios Telemetry",
			Title: "Senior Backend Engineer — Ingestion Pipeline", Location: "Remote (CET ± 2)", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 92000, SalaryMax: 110000, Currency: "EUR",
			Score: 90, Verdict: "apply",
			Pros:    []string{"High-volume Go ingestion & OpenTelemetry", "Zero-fluff product, profitable Series A", "Explicit salary band"},
			Cons:    []string{"Light on-call rotation (1 wk / 6 wks)"},
			Summary: "Own OTLP trace ingestion, ClickHouse batching, and query APIs written in Go.",
			Description: "Helios Telemetry helps engineering teams debug latency spikes without vendor lock-in. You will optimize our Go OTLP collector and build customer-facing query filters.",
			DaysAgo: 4, QueueRank: 2,
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/heliostelemetry/senior-backend-go/application",
				ATSType:   "ashby",
				Alias:     "heliostelemetry@kowalski.dev",
				SalaryAsk: "€102,000 gross/yr",
				CVVariant: "CV_Marek_Kowalski_Go_Systems.pdf",
				Answers: map[string]string{
					"What excites you about observability?": "Reducing diagnostic latency with small, predictable binaries and clean query ergonomics.",
				},
			},
		},
		{
			URL: "https://jobs.lever.co/bramblecloud/7b2a9d10-4c8e", Company: "Bramble Cloud",
			Title: "Senior Full-Stack Engineer (Go / React)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 90000, SalaryMax: 108000, Currency: "EUR",
			Score: 88, Verdict: "apply",
			Pros:    []string{"Exact Go + React + TypeScript overlap", "Developer-tools product", "4-day summer Fridays"},
			Cons:    []string{"Smaller team (18 people), broad hat-wearing"},
			Summary: "Ship deployment control plane APIs in Go and the real-time build dashboard in React/TypeScript.",
			Description: "Bramble Cloud runs preview environments and ephemeral Postgres branches for developer teams across Europe.",
			DaysAgo: 5, QueueRank: 3,
			App: &seedApp{
				ApplyURL:  "https://jobs.lever.co/bramblecloud/7b2a9d10-4c8e/apply",
				ATSType:   "lever",
				Alias:     "bramblecloud@kowalski.dev",
				SalaryAsk: "€98,000 gross/yr",
				CVVariant: "CV_Marek_Kowalski_FullStack.pdf",
			},
		},
		{
			URL: "https://boards.greenhouse.io/fjordstack/jobs/5519023", Company: "FjordStack",
			Title: "Senior Software Engineer — Identity & Security", Location: "Remote EU", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 95000, SalaryMax: 115000, Currency: "EUR",
			Score: 87, Verdict: "apply",
			Pros:    []string{"SSO/OIDC, KMS & signing work matches background", "Remote-first Nordic company"},
			Cons:    []string{"Some legacy Java services alongside Go"},
			Summary: "Design tenant isolation, OIDC/SAML SSO, and cryptographic audit logs across FjordStack's control plane.",
			Description: "FjordStack provides managed Kubernetes and Postgres for regulated European enterprises.",
			DaysAgo: 6, QueueRank: 4,
		},
		{
			URL: "https://jobs.ashbyhq.com/oranjeflow/staff-product-engineer", Company: "OranjeFlow",
			Title: "Staff Product Engineer (TypeScript & Go)", Location: "Amsterdam, NL", Remote: "hybrid",
			Status: model.StatusShortlisted, SalaryMin: 96000, SalaryMax: 114000, Currency: "EUR",
			Score: 85, Verdict: "apply",
			Pros:    []string{"Local Amsterdam product team", "High autonomy, direct customer contact"},
			Cons:    []string{"Hybrid 2 days/week in Amsterdam Noord"},
			Summary: "Build workflow automation nodes, webhook sandboxes, and TypeScript SDKs.",
			Description: "OranjeFlow automates logistics EDI and customs filings for Dutch freight forwarders.",
			DaysAgo: 7, QueueRank: 5,
		},
		{
			URL: "https://careers.tidepoollabs.eu/o/backend-engineer-elixir-go", Company: "Tidepool Labs",
			Title: "Senior Backend Engineer (Elixir / Go)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 88000, SalaryMax: 102000, Currency: "EUR",
			Score: 83, Verdict: "apply",
			Pros:    []string{"Elixir + Go hybrid stack", "Bootstrapped & profitable"},
			Cons:    []string{"Modest equity package"},
			Summary: "Maintain real-time maritime AIS telemetry ingestion in Elixir/OTP and Go edge agents.",
			Description: "Tidepool Labs provides port arrival forecasting for European shipping operators.",
			DaysAgo: 8,
		},
		{
			URL: "https://jobs.ashbyhq.com/koperworks/senior-infra-engineer", Company: "Koperworks",
			Title: "Senior Infrastructure Engineer (Terraform / Go)", Location: "Utrecht, NL (Hybrid)", Remote: "hybrid",
			Status: model.StatusShortlisted, SalaryMin: 86000, SalaryMax: 98000, Currency: "EUR",
			Score: 79, Verdict: "maybe",
			Pros:    []string{"Terraform + AWS + Go tooling", "Short commute from Amsterdam"},
			Cons:    []string{"Lower end of target salary band"},
			Summary: "Automate multi-account AWS infrastructure and internal developer CLI tools.",
			Description: "Koperworks builds energy-grid telemetry for Dutch municipal utilities.",
			DaysAgo: 9,
		},

		// Applied (6, including 2 stale >14d and 1 company with open ambiguous email)
		{
			URL: "https://jobs.ashbyhq.com/canalgrid/senior-systems-engineer", Company: "CanalGrid",
			Title: "Senior Distributed Systems Engineer", Location: "Amsterdam, NL (Remote EU)", Remote: "remote",
			Status: model.StatusApplied, SalaryMin: 98000, SalaryMax: 118000, Currency: "EUR",
			Score: 91, Verdict: "apply",
			Pros:    []string{"Go + Raft + energy grid scheduling", "Strong technical founders"},
			Cons:    []string{"Early-stage seed team"},
			Summary: "Build real-time battery dispatch schedulers in Go with strict sub-second SLAs.",
			Description: "CanalGrid coordinates commercial battery storage across the Dutch imbalance market.",
			DaysAgo: 7, AppliedDaysAgo: 5,
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/canalgrid/senior-systems-engineer/application",
				ATSType:   "ashby",
				Alias:     "canalgrid@kowalski.dev",
				SalaryAsk: "€108,000 gross/yr",
				CVVariant: "CV_Marek_Kowalski_Go_Systems.pdf",
			},
		},
		{
			URL: "https://boards.greenhouse.io/waverlysystems/jobs/449210", Company: "Waverly Systems",
			Title: "Senior Backend Engineer (Go)", Location: "Remote Europe", Remote: "remote",
			Score: 86, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 90000, SalaryMax: 105000, Currency: "EUR",
			Pros: []string{"Pure Go backend & SQLite edge caching"}, Cons: []string{"US East overlap afternoon meetings"},
			Summary: "Build edge config distribution services in Go.", Description: "Waverly Systems delivers feature flags and config bundles globally.",
			DaysAgo: 10, AppliedDaysAgo: 6,
			App: &seedApp{ApplyURL: "https://boards.greenhouse.io/waverlysystems/jobs/449210", ATSType: "greenhouse", Alias: "waverlysystems@kowalski.dev", SalaryAsk: "€100,000"},
		},
		{
			URL: "https://jobs.lever.co/sableanalytics/senior-data-platform", Company: "Sable Analytics",
			Title: "Senior Backend Engineer — Query Engine", Location: "Remote EU", Remote: "remote",
			Score: 84, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 92000, SalaryMax: 108000, Currency: "EUR",
			Pros: []string{"SQL query planning & Go"}, Cons: []string{"Long interview loop (5 stages)"},
			Summary: "Work on federated SQL query execution in Go.", Description: "Sable Analytics builds privacy-first web analytics for European publishers.",
			DaysAgo: 21, AppliedDaysAgo: 18, // Stale (>14d)
			App: &seedApp{ApplyURL: "https://jobs.lever.co/sableanalytics/senior-data-platform/apply", ATSType: "lever", Alias: "sableanalytics@kowalski.dev", SalaryAsk: "€100,000"},
		},
		{
			URL: "https://careers.meridianrail.eu/o/staff-api-engineer", Company: "Meridian Rail",
			Title: "Staff API Engineer (Go / Postgres)", Location: "Remote Europe", Remote: "remote",
			Score: 85, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 94000, SalaryMax: 110000, Currency: "EUR",
			Pros: []string{"Public transit ticketing domain", "Modern Go + Postgres stack"}, Cons: []string{"Slow enterprise sales cycles"},
			Summary: "Build real-time European rail booking and fare aggregation APIs.", Description: "Meridian Rail connects 40+ European rail operators through a single booking API.",
			DaysAgo: 20, AppliedDaysAgo: 16, // Stale (>14d)
			App: &seedApp{ApplyURL: "https://careers.meridianrail.eu/o/staff-api-engineer", ATSType: "recruitee", Alias: "meridianrail@kowalski.dev", SalaryAsk: "€102,000"},
		},
		{
			URL: "https://jobs.ashbyhq.com/lindenbio/senior-software-engineer", Company: "Linden Bio",
			Title: "Senior Software Engineer — Lab Automation", Location: "Amsterdam, NL", Remote: "hybrid",
			Score: 82, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 88000, SalaryMax: 100000, Currency: "EUR",
			Pros: []string{"Meaningful biotech domain", "TypeScript + Go instrumentation"}, Cons: []string{"3 days in office"},
			Summary: "Build instrument telemetry pipelines and web dashboards for automated labs.", Description: "Linden Bio builds cloud-connected assay pipelines.",
			DaysAgo: 6, AppliedDaysAgo: 4,
		},

		// Rejected (3, including prior NordicLedger role to showcase "Reapply ×2" company history!)
		{
			URL: "https://careers.nordicledger.io/o/staff-systems-architect-2025", Company: "NordicLedger",
			Title: "Staff Systems Architect (2025)", Location: "Remote Europe", Remote: "remote",
			Score: 88, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 105000, SalaryMax: 120000, Currency: "EUR",
			Pros: []string{"Strong architecture scope"}, Cons: []string{"Role filled internally"},
			Summary: "Previous opening at NordicLedger from last year — triggers Reapply ×2 history badge.",
			Description: "Archived 2025 Staff Systems Architect listing at NordicLedger.",
			DaysAgo: 120, AppliedDaysAgo: 118,
			Note: "Recruiter noted role was filled internally and encouraged re-applying for Senior Platform Engineer.",
		},
		{
			URL: "https://jobs.ashbyhq.com/cobblestone/senior-fullstack-ts", Company: "Cobblestone",
			Title: "Senior Full-Stack Engineer (TypeScript)", Location: "Remote EU", Remote: "remote",
			Score: 81, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 88000, SalaryMax: 102000, Currency: "EUR",
			Pros: []string{"Clean React + Node codebase"}, Cons: []string{"Competitive funnel"},
			Summary: "Build collaborative document workflows in TypeScript.", Description: "Cobblestone builds contract workflows for European startups.",
			DaysAgo: 13, AppliedDaysAgo: 11,
		},
		{
			URL: "https://boards.greenhouse.io/asteria/jobs/881023", Company: "Asteria Cloud",
			Title: "Staff Developer Experience Engineer", Location: "Remote Europe", Remote: "remote",
			Score: 85, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 95000, SalaryMax: 115000, Currency: "EUR",
			Pros: []string{"CLI and SDK ownership"}, Cons: []string{"Headcount paused"},
			Summary: "Own Asteria's Go CLI and local dev sandbox.", Description: "Asteria Cloud provides managed databases for European teams.",
			DaysAgo: 16, AppliedDaysAgo: 14,
		},

		// Ghosted (1)
		{
			URL: "https://jobs.lever.co/verdigris/backend-lead", Company: "Verdigris Finance",
			Title: "Backend Tech Lead", Location: "Amsterdam, NL", Remote: "hybrid",
			Score: 80, Verdict: "apply", Status: model.StatusGhosted, SalaryMin: 95000, SalaryMax: 110000, Currency: "EUR",
			Pros: []string{"Amsterdam FinTech"}, Cons: []string{"No response after 35 days"},
			Summary: "Lead a 5-person payments API squad.", Description: "Verdigris builds treasury tools for European marketplaces.",
			DaysAgo: 42, AppliedDaysAgo: 40,
		},

		// Skipped via deterministic prefilter (3)
		{
			URL: "https://jobs.ashbyhq.com/hypernova/junior-frontend-intern", Company: "Hypernova AI",
			Title: "Junior Frontend Engineer (Intern)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusSkipped, Prefilter: "title_excluded: junior, intern",
			Summary: "Auto-skipped by deterministic prefilter before LLM triage.", Description: "Entry-level frontend internship.",
			DaysAgo: 2,
		},
		{
			URL: "https://boards.greenhouse.io/alpenbank/jobs/90123", Company: "AlpenBank AG",
			Title: "Senior Backend Engineer (Go)", Location: "Zurich, CH (Onsite)", Remote: "onsite",
			Status: model.StatusSkipped, Prefilter: "onsite_city_excluded: zurich",
			Summary: "Auto-skipped by location hard rule before LLM triage.", Description: "5 days/week onsite in Zurich.",
			DaysAgo: 3,
		},
		{
			URL: "https://jobs.lever.co/solarismedia/senior-fullstack", Company: "Solaris Media",
			Title: "Senior Full-Stack Engineer", Location: "Amsterdam, NL", Remote: "hybrid",
			SalaryMin: 58000, SalaryMax: 65000, Currency: "EUR",
			Status: model.StatusSkipped, Prefilter: "salary_below_floor: 65000 EUR < 85000 EUR",
			Summary: "Auto-skipped by salary floor rule before LLM triage.", Description: "Agency web projects in Amsterdam.",
			DaysAgo: 4,
		},
	}

	companyJobID := map[string]int64{}
	var queueIDs []int64
	queueRankMap := map[int]int64{}

	for _, j := range jobs {
		minSal := j.SalaryMin
		maxSal := j.SalaryMax
		var minPtr, maxPtr *float64
		if minSal > 0 {
			minPtr = &minSal
		}
		if maxSal > 0 {
			maxPtr = &maxSal
		}
		id, _, err := st.CreateManualJob(store.CreateManualJobInput{
			URL:            j.URL,
			Company:        j.Company,
			Title:          j.Title,
			Location:       j.Location,
			Remote:         j.Remote,
			Status:         j.Status,
			SalaryMin:      minPtr,
			SalaryMax:      maxPtr,
			SalaryCurrency: j.Currency,
			SalaryPeriod:   "year",
			Description:    j.Description,
		})
		if err != nil {
			panic(fmt.Errorf("seed %s: %w", j.Company, err))
		}
		// Keep the newest/primary ID per company for inbox attachments.
		if _, exists := companyJobID[j.Company]; !exists {
			companyJobID[j.Company] = id
		}

		// Set realistic timestamps, triage JSON, prefilter, and score directly.
		var triageJSON *string
		var scorePtr *int
		var triagedAt *string
		var triageModel *string
		if j.Score > 0 {
			triageObj := map[string]any{
				"score":   j.Score,
				"verdict": j.Verdict,
				"pros":    j.Pros,
				"cons":    j.Cons,
				"summary": j.Summary,
			}
			b, _ := json.Marshal(triageObj)
			s := string(b)
			triageJSON = &s
			sc := j.Score
			scorePtr = &sc
			ta := isoDaysAgo(max(j.DaysAgo-1, 0))
			triagedAt = &ta
			tm := "agent"
			triageModel = &tm
		}
		var prefPtr *string
		if j.Prefilter != "" {
			p := j.Prefilter
			prefPtr = &p
		}
		var appliedAt *string
		if j.AppliedDaysAgo > 0 {
			a := isoDaysAgo(j.AppliedDaysAgo)
			appliedAt = &a
		}
		postedAt := isoDaysAgo(j.DaysAgo + 2)
		firstSeen := isoDaysAgo(j.DaysAgo)
		if _, err := st.DB.Exec(
			`UPDATE jobs SET posted_at = ?, first_seen = ?, last_seen = ?, score = ?, triage_json = ?, triaged_at = ?, triage_model = ?, prefilter = ?, applied_at = ?, updated_at = ? WHERE id = ?`,
			postedAt, firstSeen, firstSeen, scorePtr, triageJSON, triagedAt, triageModel, prefPtr, appliedAt, firstSeen, id,
		); err != nil {
			panic(err)
		}

		if j.Note != "" {
			if err := st.AddJobNote(id, j.Note, "you"); err != nil {
				panic(err)
			}
		}
		if j.App != nil {
			var ansMap map[string]any
			if len(j.App.Answers) > 0 {
				ansMap = make(map[string]any, len(j.App.Answers))
				for k, v := range j.App.Answers {
					ansMap[k] = v
				}
			}
			patch := store.ApplicationPatch{
				ApplyURL:  strPtr(j.App.ApplyURL),
				ATSType:   strPtr(j.App.ATSType),
				EmailAlias: strPtr(j.App.Alias),
				SalaryAsk: strPtr(j.App.SalaryAsk),
				CVVariant: strPtr(j.App.CVVariant),
				Answers:   ansMap,
				Notes:     strPtr(j.App.Notes),
			}
			if _, err := st.UpsertApplication(id, patch); err != nil {
				panic(err)
			}
		}
		if j.QueueRank > 0 {
			queueRankMap[j.QueueRank] = id
		}
	}

	for r := 1; r <= 5; r++ {
		if id, ok := queueRankMap[r]; ok {
			queueIDs = append(queueIDs, id)
		}
	}
	if len(queueIDs) > 0 {
		if _, err := st.SetQueue(queueIDs); err != nil {
			panic(err)
		}
	}

	// Seed realistic scraped sources.
	sources := []model.Source{
		{Type: "ashby", Board: "kestreldb", Company: "KestrelDB", Enabled: true},
		{Type: "greenhouse", Board: "veldpay", Company: "VeldPay", Enabled: true},
		{Type: "recruitee", Board: "nordicledger", Company: "NordicLedger", Enabled: true},
		{Type: "lever", Board: "bramblecloud", Company: "Bramble Cloud", EU: true, Enabled: true},
		{Type: model.SourceCareersURL, Board: "https://tidepoollabs.eu/careers", Company: "Tidepool Labs", Enabled: true},
	}
	if err := st.SaveSources(sources); err != nil {
		panic(err)
	}
	savedSources, _ := st.ListSources()
	counts := []int{14, 22, 9, 11, 6}
	for i, src := range savedSources {
		if i < len(counts) {
			_ = st.RecordScrape(src.ID, counts[i], nil)
		}
	}

	// Seed inbox items with REAL gzip + BLAKE3 + ChaCha20-Poly1305 encrypted emails!
	emails := []seedEmail{
		{
			Company: "KestrelDB", Label: "next_step", Confidence: "high",
			Evidence: "matched alias kestreldb@kowalski.dev + interview scheduling keywords",
			DaysAgo:  1, Archived: false, State: "open",
			From: "elena.voss@kestreldb.io", FromName: "Elena Voss (KestrelDB Recruiting)",
			To: "kestreldb@kowalski.dev",
			Subject: "Invitation: Technical Deep-Dive — Staff Go Storage Engineer at KestrelDB",
			Body: "Hi Marek,\n\nThanks again for a great initial chat yesterday. The storage team loved hearing about your local-first SQLite sync and WAL replication work.\n\nWe would love to invite you to a 60-minute technical deep-dive with Bram (Principal Storage Engineer) and Jonas (CTO) this Thursday at 14:00 CET. No whiteboard trivia — we'll walk through a real compaction & crash-recovery design problem together.\n\nPlease reply to confirm whether Thursday 14:00 CET works for you, and we will send over the calendar invite.\n\nBest,\nElena Voss\nTalent Partner, KestrelDB (Amsterdam)",
		},
		{
			Company: "CanalGrid", Label: "unknown", Confidence: "low",
			Evidence: "matched alias canalgrid@kowalski.dev — follow-up question from hiring manager",
			DaysAgo:  2, Archived: false, State: "open",
			From: "pieter@canalgrid.nl", FromName: "Pieter de Vries (CanalGrid)",
			To: "canalgrid@kowalski.dev",
			Subject: "Quick question on your CanalGrid application",
			Body: "Hi Marek,\n\nThanks for applying to our Senior Distributed Systems Engineer role. Before we schedule an intro call, could you share whether you're open to occasional visits to our Amsterdam Science Park lab (roughly once a month when testing hardware gateways)?\n\nLooking forward to hearing from you,\nPieter",
		},
		{
			Company: "Waverly Systems", Label: "received", Confidence: "high",
			Evidence: "matched alias waverlysystems@kowalski.dev + confirmation regex (auto-archived)",
			DaysAgo:  6, Archived: true, State: "handled",
			From: "no-reply@greenhouse.io", FromName: "Waverly Systems Hiring",
			To: "waverlysystems@kowalski.dev",
			Subject: "Thank you for applying to Waverly Systems",
			Body: "Hi Marek,\n\nWe have received your application for the Senior Backend Engineer (Go) position at Waverly Systems. Our engineering hiring team reviews every application directly and will follow up within 5 business days.\n\nBest regards,\nWaverly Systems Team",
		},
		{
			Company: "VeldPay", Label: "received", Confidence: "high",
			Evidence: "matched alias veldpay@kowalski.dev + confirmation regex (auto-archived)",
			DaysAgo:  12, Archived: true, State: "handled",
			From: "careers@veldpay.eu", FromName: "VeldPay Careers",
			To: "veldpay@kowalski.dev",
			Subject: "Application received — Principal Backend Engineer (Payments Ledger)",
			Body: "Hello Marek,\n\nThank you for applying to VeldPay. Your application for Principal Backend Engineer (Payments Ledger) is in review.\n\nKind regards,\nVeldPay Talent Team",
		},
		{
			Company: "Cobblestone", Label: "rejected", Confidence: "high",
			Evidence: "matched alias cobblestone@kowalski.dev + rejection regex (auto-archived)",
			DaysAgo:  5, Archived: true, State: "handled",
			From: "talent@cobblestone.dev", FromName: "Cobblestone Recruiting",
			To: "cobblestone@kowalski.dev",
			Subject: "Update on your application to Cobblestone",
			Body: "Hi Marek,\n\nThank you for taking the time to apply for the Senior Full-Stack Engineer role at Cobblestone. After carefully reviewing your background, we have decided not to move forward at this stage as we are prioritizing candidates with deeper React Native experience.\n\nWe wish you all the best in your search.\n\nBest,\nCobblestone Team",
		},
		{
			Company: "Asteria Cloud", Label: "rejected", Confidence: "high",
			Evidence: "matched alias asteria@kowalski.dev + rejection regex (auto-archived)",
			DaysAgo:  8, Archived: true, State: "handled",
			From: "no-reply@asteriacloud.eu", FromName: "Asteria Cloud Hiring",
			To: "asteria@kowalski.dev",
			Subject: "Your application for Staff Developer Experience Engineer",
			Body: "Hi Marek,\n\nUnfortunately we have put this role on hold for Q1 while we finalize our platform roadmap, so we will not be moving forward right now. Thank you for your interest in Asteria Cloud.\n\nRegards,\nAsteria Cloud Recruiting",
		},
	}

	for i, em := range emails {
		jobID := companyJobID[em.Company]
		if jobID == 0 {
			panic("unknown company for email: " + em.Company)
		}
		detail, _ := st.GetJobDetail(jobID)
		msgID := fmt.Sprintf("<demo-%d-%s@example.invalid>", i+1, em.Company)
		sum := sha256.Sum256([]byte(msgID))
		msgHash := hex.EncodeToString(sum[:])
		recvAt := isoDaysAgo(em.DaysAgo)

		sealed, err := cipher.SealEmail(msgHash, mailcrypto.StoredEmail{
			From:      em.From,
			FromName:  em.FromName,
			To:        []string{em.To},
			Subject:   em.Subject,
			Date:      recvAt,
			MessageID: msgID,
			TextBody:  em.Body,
		})
		if err != nil {
			panic(err)
		}
		arch := 0
		if em.Archived {
			arch = 1
		}
		var resolvedAt *string
		if em.State == "handled" {
			resolvedAt = &recvAt
		}
		_, err = st.DB.Exec(
			`INSERT INTO inbox_items (message_hash, job_id, company, title, label, confidence, evidence, received_at, archived, action_state, created_at, resolved_at, encrypted_email, matched_via)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'alias')`,
			msgHash, jobID, detail.Company, detail.Title, em.Label, em.Confidence, em.Evidence, recvAt, arch, em.State, recvAt, resolvedAt, sealed,
		)
		if err != nil {
			panic(err)
		}
	}

	fmt.Printf("Seeded synthetic portfolio workspace at %s (%d jobs, %d sources, %d encrypted emails)\n",
		absDir, len(jobs), len(sources), len(emails))
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
