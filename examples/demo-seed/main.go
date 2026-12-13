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

	// Avoid touching real user OS keyring or Turso credentials.
	_ = os.Setenv("JOBHUNT_NO_KEYRING", "1")
	_ = os.Setenv("JOBHUNT_TURSO_CONFIG", "")
	_ = os.Setenv("TURSO_DATABASE_URL", "")
	_ = os.Setenv("TURSO_AUTH_TOKEN", "")
	_ = os.Setenv("JOBHUNT_DB", filepath.Join(absDir, "data", "jobhunt.db"))

	opts := setup.Options{
		Dir:                    absDir,
		CandidateName:          "Frito Pendejo",
		RoleSummary:            "Senior Go & TypeScript backend/systems engineer, ~10 years. Strong in Postgres, distributed storage, and cloud infra.",
		Cities:                 []string{"Amsterdam", "Utrecht"},
		AcceptRemote:           true,
		MinSalary:              85000,
		Currency:               "EUR",
		EmailAliasDomain:       "pendejo.example",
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
			URL: "https://jobs.ashbyhq.com/enron/staff-go-storage-engineer", Company: "Enron",
			Title: "Staff Go Storage Engineer", Location: "Amsterdam, NL (Remote EU)", Remote: "remote",
			Status: model.StatusInterviewing, SalaryMin: 110000, SalaryMax: 130000, Currency: "EUR",
			Score: 94, Verdict: "apply",
			Pros:    []string{"Core Go storage engine & WAL replication", "Creative mark-to-market accounting systems", "Transparent €110k–€130k band, remote EU"},
			Cons:    []string{"Quarterly on-site in Houston or Amsterdam"},
			Summary: "Build durable Raft-backed storage nodes and zero-downtime compaction in Go for a multi-tenant energy trading database.",
			Description: "Enron builds high-throughput operational analytics storage written in Go. You will own WAL durability, snapshot streaming, and multi-region failover alongside a 12-person systems team.\n\nRequirements:\n- 7+ years production Go or Rust systems work\n- Deep understanding of SQLite/PostgreSQL storage internals, LSM trees, or Raft\n- Comfort working directly with auditors on performance regressions",
			DaysAgo: 11, AppliedDaysAgo: 9,
			Note: "Recruiter screen went well; technical deep-dive on storage internals scheduled for Thursday 14:00 CET.",
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/enron/staff-go-storage-engineer/application",
				ATSType:   "ashby",
				Alias:     "enron@pendejo.example",
				SalaryAsk: "€120,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
				Answers: map[string]string{
					"Why Enron?":                         "I enjoy working close to storage engines and durability invariants. I built a zero-CGO local-first SQLite sync layer and enjoy debugging WAL/locking edge cases.",
					"Work authorization in Netherlands?": "Yes — EU citizen residing in Amsterdam, no sponsorship required.",
					"Annual salary expectation (EUR)":    "120000",
					"Notice period":                      "1 month",
				},
				Notes: "Submitted via Ashby with custom Go systems CV.",
			},
		},
		{
			URL: "https://boards.greenhouse.io/wirecard/jobs/7182901", Company: "Wirecard",
			Title: "Principal Backend Engineer (Payments Ledger)", Location: "Amsterdam, NL (Hybrid)", Remote: "hybrid",
			Status: model.StatusInterviewing, SalaryMin: 105000, SalaryMax: 125000, Currency: "EUR",
			Score: 91, Verdict: "apply",
			Pros:    []string{"Double-entry ledger & Postgres focus", "Strong security/cryptography culture", "Amsterdam office 2d/wk optional"},
			Cons:    []string{"€1.9 billion missing from trust accounts"},
			Summary: "Lead ledger correctness, idempotent SEPA settlement workers, and webhook signing for a European B2B payments processor.",
			Description: "Wirecard processes B2B treasury and SEPA instant payouts across Europe. You will design idempotent settlement pipelines in Go and PostgreSQL 17, plus Ed25519 webhook signing for merchant integrations.",
			DaysAgo: 14, AppliedDaysAgo: 12,
			Note: "Passed system design round; final COO chat next Tuesday.",
			App: &seedApp{
				ApplyURL:  "https://boards.greenhouse.io/wirecard/jobs/7182901#app",
				ATSType:   "greenhouse",
				Alias:     "wirecard@pendejo.example",
				SalaryAsk: "€115,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Backend.pdf",
				Answers: map[string]string{
					"Experience with double-entry ledgers or idempotent queues?": "Designed transactional outbox pipelines in Postgres with advisory locks and idempotency keys for high-volume webhook delivery.",
					"Desired annual base salary":                                 "€115,000",
				},
			},
		},

		// Shortlisted & Queued (7)
		{
			URL: "https://careers.lehmanbrothers.example/o/senior-platform-engineer-go", Company: "Lehman Brothers",
			Title: "Senior Platform Engineer (Go & Postgres)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 95000, SalaryMax: 112000, Currency: "EUR",
			Score: 93, Verdict: "apply",
			Pros:    []string{"Go + PostgreSQL core stack", "Async-first European remote team", "Strong open-source contributor culture"},
			Cons:    []string{"Previously rejected for Staff role in 2025 (new team/scope)"},
			Summary: "Build multi-tenant reconciliation pipelines and developer tooling in Go and TypeScript.",
			Description: "Lehman Brothers powers automated bookkeeping and fixed-income reconciliation across Europe. Our platform team maintains Go ingestion services, Postgres partitioning, and internal CLI tooling.",
			DaysAgo: 3, QueueRank: 1,
			App: &seedApp{
				ApplyURL:  "https://careers.lehmanbrothers.example/o/senior-platform-engineer-go/c/new",
				ATSType:   "recruitee",
				Alias:     "lehmanbrothers@pendejo.example",
				SalaryAsk: "€105,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
				Answers: map[string]string{
					"Why are you interested in Lehman Brothers?": "Clean Go + Postgres architecture and EU-native remote culture. I have worked on multi-currency invoicing and strict audit trails.",
					"Salary expectation":                         "€105,000",
				},
				Notes: "Queue #1 — form schema cached, ready for `jobhunt apply --cdp`.",
			},
		},
		{
			URL: "https://jobs.ashbyhq.com/theranos/senior-backend-go", Company: "Theranos",
			Title: "Senior Backend Engineer — Assay Ingestion", Location: "Remote (CET ± 2)", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 92000, SalaryMax: 110000, Currency: "EUR",
			Score: 90, Verdict: "apply",
			Pros:    []string{"High-volume Go ingestion & telemetry", "Bold product vision", "Explicit salary band"},
			Cons:    []string{"Light on-call rotation (1 wk / 6 wks)"},
			Summary: "Own diagnostic trace ingestion, ClickHouse batching, and query APIs written in Go.",
			Description: "Theranos helps teams debug latency spikes from a single drop of telemetry. You will optimize our Go collector and build customer-facing query filters.",
			DaysAgo: 4, QueueRank: 2,
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/theranos/senior-backend-go/application",
				ATSType:   "ashby",
				Alias:     "theranos@pendejo.example",
				SalaryAsk: "€102,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
				Answers: map[string]string{
					"What excites you about observability?": "Reducing diagnostic latency with small, predictable binaries and clean query ergonomics.",
				},
			},
		},
		{
			URL: "https://jobs.lever.co/ftx/7b2a9d10-4c8e", Company: "FTX",
			Title: "Senior Full-Stack Engineer (Go / React)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 90000, SalaryMax: 108000, Currency: "EUR",
			Score: 88, Verdict: "apply",
			Pros:    []string{"Exact Go + React + TypeScript overlap", "Effective altruism culture", "4-day summer Fridays"},
			Cons:    []string{"Smaller team (18 people), broad hat-wearing"},
			Summary: "Ship exchange control plane APIs in Go and the real-time custody dashboard in React/TypeScript.",
			Description: "FTX runs high-throughput trading infrastructure and preview environments for European developer teams.",
			DaysAgo: 5, QueueRank: 3,
			App: &seedApp{
				ApplyURL:  "https://jobs.lever.co/ftx/7b2a9d10-4c8e/apply",
				ATSType:   "lever",
				Alias:     "ftx@pendejo.example",
				SalaryAsk: "€98,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_FullStack.pdf",
			},
		},
		{
			URL: "https://boards.greenhouse.io/mtgox/jobs/5519023", Company: "Mt. Gox",
			Title: "Senior Software Engineer — Identity & Security", Location: "Remote EU", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 95000, SalaryMax: 115000, Currency: "EUR",
			Score: 87, Verdict: "apply",
			Pros:    []string{"SSO/OIDC, KMS & signing work matches background", "Remote-first team"},
			Cons:    []string{"Some legacy PHP services alongside Go"},
			Summary: "Design tenant isolation, OIDC/SAML SSO, and cryptographic audit logs across Mt. Gox's control plane.",
			Description: "Mt. Gox provides managed custody and Postgres infrastructure for European enterprises.",
			DaysAgo: 6, QueueRank: 4,
		},
		{
			URL: "https://jobs.ashbyhq.com/svb/staff-product-engineer", Company: "Silicon Valley Bank",
			Title: "Staff Product Engineer (TypeScript & Go)", Location: "Amsterdam, NL", Remote: "hybrid",
			Status: model.StatusShortlisted, SalaryMin: 96000, SalaryMax: 114000, Currency: "EUR",
			Score: 85, Verdict: "apply",
			Pros:    []string{"Local Amsterdam product team", "High autonomy, direct customer contact"},
			Cons:    []string{"Hybrid 2 days/week in Amsterdam Noord"},
			Summary: "Build workflow automation nodes, webhook sandboxes, and TypeScript SDKs.",
			Description: "Silicon Valley Bank automates treasury workflows and filings for European startups.",
			DaysAgo: 7, QueueRank: 5,
		},
		{
			URL: "https://careers.sunmicrosystems.example/o/backend-engineer-elixir-go", Company: "Sun Microsystems",
			Title: "Senior Backend Engineer (Elixir / Go)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 88000, SalaryMax: 102000, Currency: "EUR",
			Score: 83, Verdict: "apply",
			Pros:    []string{"Strong Unix & distributed systems heritage", "Remote Europe"},
			Cons:    []string{"Modest equity package"},
			Summary: "Maintain real-time telemetry ingestion and Go edge agents.",
			Description: "Sun Microsystems builds networked systems and distributed telemetry for European operators.",
			DaysAgo: 8,
		},
		{
			URL: "https://jobs.ashbyhq.com/solyndra/senior-infra-engineer", Company: "Solyndra",
			Title: "Senior Infrastructure Engineer (Terraform / Go)", Location: "Utrecht, NL (Hybrid)", Remote: "hybrid",
			Status: model.StatusShortlisted, SalaryMin: 86000, SalaryMax: 98000, Currency: "EUR",
			Score: 79, Verdict: "maybe",
			Pros:    []string{"Terraform + AWS + Go tooling", "Short commute from Amsterdam"},
			Cons:    []string{"Lower end of target salary band"},
			Summary: "Automate multi-account AWS infrastructure and internal developer CLI tools.",
			Description: "Solyndra builds solar energy-grid telemetry for Dutch municipal utilities.",
			DaysAgo: 9,
		},

		// Applied (5, including 2 stale >14d and 1 company with open ambiguous email)
		{
			URL: "https://jobs.ashbyhq.com/bearstearns/senior-systems-engineer", Company: "Bear Stearns",
			Title: "Senior Distributed Systems Engineer", Location: "Amsterdam, NL (Remote EU)", Remote: "remote",
			Status: model.StatusApplied, SalaryMin: 98000, SalaryMax: 118000, Currency: "EUR",
			Score: 91, Verdict: "apply",
			Pros:    []string{"Go + Raft + low-latency risk scheduling", "Strong technical leadership"},
			Cons:    []string{"High-pressure market hours"},
			Summary: "Build real-time liquidity dispatch schedulers in Go with strict sub-second SLAs.",
			Description: "Bear Stearns coordinates real-time risk analytics across European markets.",
			DaysAgo: 7, AppliedDaysAgo: 5,
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/bearstearns/senior-systems-engineer/application",
				ATSType:   "ashby",
				Alias:     "bearstearns@pendejo.example",
				SalaryAsk: "€108,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
			},
		},
		{
			URL: "https://boards.greenhouse.io/worldcom/jobs/449210", Company: "WorldCom",
			Title: "Senior Backend Engineer (Go)", Location: "Remote Europe", Remote: "remote",
			Score: 86, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 90000, SalaryMax: 105000, Currency: "EUR",
			Pros: []string{"Pure Go backend & SQLite edge caching"}, Cons: []string{"US East overlap afternoon meetings"},
			Summary: "Build edge config distribution services in Go.", Description: "WorldCom delivers feature flags and telecom config bundles globally.",
			DaysAgo: 10, AppliedDaysAgo: 6,
			App: &seedApp{ApplyURL: "https://boards.greenhouse.io/worldcom/jobs/449210", ATSType: "greenhouse", Alias: "worldcom@pendejo.example", SalaryAsk: "€100,000"},
		},
		{
			URL: "https://jobs.lever.co/blockbuster/senior-data-platform", Company: "Blockbuster",
			Title: "Senior Backend Engineer — Query Engine", Location: "Remote EU", Remote: "remote",
			Score: 84, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 92000, SalaryMax: 108000, Currency: "EUR",
			Pros: []string{"SQL query planning & Go"}, Cons: []string{"Long interview loop (5 stages)"},
			Summary: "Work on federated SQL query execution in Go.", Description: "Blockbuster builds video catalog analytics for European stores.",
			DaysAgo: 21, AppliedDaysAgo: 18, // Stale (>14d)
			App: &seedApp{ApplyURL: "https://jobs.lever.co/blockbuster/senior-data-platform/apply", ATSType: "lever", Alias: "blockbuster@pendejo.example", SalaryAsk: "€100,000"},
		},
		{
			URL: "https://careers.panam.example/o/staff-api-engineer", Company: "Pan Am",
			Title: "Staff API Engineer (Go / Postgres)", Location: "Remote Europe", Remote: "remote",
			Score: 85, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 94000, SalaryMax: 110000, Currency: "EUR",
			Pros: []string{"Travel booking domain", "Modern Go + Postgres stack"}, Cons: []string{"Slow enterprise sales cycles"},
			Summary: "Build real-time European travel booking and fare aggregation APIs.", Description: "Pan Am connects 40+ European carriers through a single booking API.",
			DaysAgo: 20, AppliedDaysAgo: 16, // Stale (>14d)
			App: &seedApp{ApplyURL: "https://careers.panam.example/o/staff-api-engineer", ATSType: "recruitee", Alias: "panam@pendejo.example", SalaryAsk: "€102,000"},
		},
		{
			URL: "https://jobs.ashbyhq.com/juicero/senior-software-engineer", Company: "Juicero",
			Title: "Senior Software Engineer — Hardware Automation", Location: "Amsterdam, NL", Remote: "hybrid",
			Score: 82, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 88000, SalaryMax: 100000, Currency: "EUR",
			Pros: []string{"DRM-verified cold-pressed telemetry", "TypeScript + Go instrumentation"}, Cons: []string{"3 days in office"},
			Summary: "Build Wi-Fi connected press telemetry pipelines and web dashboards.", Description: "Juicero builds cloud-connected hardware automation pipelines.",
			DaysAgo: 6, AppliedDaysAgo: 4,
		},

		// Rejected (3, including prior Lehman Brothers role to showcase "Reapply ×1" company history!)
		{
			URL: "https://careers.lehmanbrothers.example/o/staff-systems-architect-2025", Company: "Lehman Brothers",
			Title: "Staff Systems Architect (2025)", Location: "Remote Europe", Remote: "remote",
			Score: 88, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 105000, SalaryMax: 120000, Currency: "EUR",
			Pros: []string{"Strong architecture scope"}, Cons: []string{"Role filled internally"},
			Summary: "Previous opening at Lehman Brothers from last year — triggers Reapply ×1 history badge.",
			Description: "Archived 2025 Staff Systems Architect listing at Lehman Brothers.",
			DaysAgo: 120, AppliedDaysAgo: 118,
			Note: "Recruiter noted role was filled internally and encouraged re-applying for Senior Platform Engineer.",
		},
		{
			URL: "https://jobs.ashbyhq.com/quibi/senior-fullstack-ts", Company: "Quibi",
			Title: "Senior Full-Stack Engineer (TypeScript)", Location: "Remote EU", Remote: "remote",
			Score: 81, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 88000, SalaryMax: 102000, Currency: "EUR",
			Pros: []string{"Clean React + Node codebase"}, Cons: []string{"Competitive funnel"},
			Summary: "Build bite-sized media workflows in TypeScript.", Description: "Quibi builds portrait/landscape video workflows for mobile teams.",
			DaysAgo: 13, AppliedDaysAgo: 11,
		},
		{
			URL: "https://boards.greenhouse.io/nortel/jobs/881023", Company: "Nortel",
			Title: "Staff Developer Experience Engineer", Location: "Remote Europe", Remote: "remote",
			Score: 85, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 95000, SalaryMax: 115000, Currency: "EUR",
			Pros: []string{"CLI and SDK ownership"}, Cons: []string{"Headcount paused"},
			Summary: "Own Nortel's Go CLI and local dev sandbox.", Description: "Nortel provides telecom infrastructure and developer tools for European teams.",
			DaysAgo: 16, AppliedDaysAgo: 14,
		},

		// Ghosted (1)
		{
			URL: "https://jobs.lever.co/arthurandersen/backend-lead", Company: "Arthur Andersen",
			Title: "Backend Tech Lead", Location: "Amsterdam, NL", Remote: "hybrid",
			Score: 80, Verdict: "apply", Status: model.StatusGhosted, SalaryMin: 95000, SalaryMax: 110000, Currency: "EUR",
			Pros: []string{"Amsterdam FinTech"}, Cons: []string{"No response after 35 days"},
			Summary: "Lead a 5-person audit & document-retention API squad.", Description: "Arthur Andersen builds compliance tools for European enterprises.",
			DaysAgo: 42, AppliedDaysAgo: 40,
		},

		// Skipped via deterministic prefilter (3)
		{
			URL: "https://jobs.ashbyhq.com/petscom/junior-frontend-intern", Company: "Pets.com",
			Title: "Junior Frontend Engineer (Intern)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusSkipped, Prefilter: "title_excluded: junior, intern",
			Summary: "Auto-skipped by deterministic prefilter before LLM triage.", Description: "Entry-level frontend internship.",
			DaysAgo: 2,
		},
		{
			URL: "https://boards.greenhouse.io/creditsuisse/jobs/90123", Company: "Credit Suisse",
			Title: "Senior Backend Engineer (Go)", Location: "Zurich, CH (Onsite)", Remote: "onsite",
			Status: model.StatusSkipped, Prefilter: "onsite_city_excluded: zurich",
			Summary: "Auto-skipped by location hard rule before LLM triage.", Description: "5 days/week onsite in Zurich.",
			DaysAgo: 3,
		},
		{
			URL: "https://jobs.lever.co/myspace/senior-fullstack", Company: "MySpace",
			Title: "Senior Full-Stack Engineer", Location: "Amsterdam, NL", Remote: "hybrid",
			SalaryMin: 58000, SalaryMax: 65000, Currency: "EUR",
			Status: model.StatusSkipped, Prefilter: "salary_below_floor: 65000 EUR < 85000 EUR",
			Summary: "Auto-skipped by salary floor rule before LLM triage.", Description: "Legacy social web projects in Amsterdam.",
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
		{Type: "ashby", Board: "enron", Company: "Enron", Enabled: true},
		{Type: "greenhouse", Board: "wirecard", Company: "Wirecard", Enabled: true},
		{Type: "recruitee", Board: "lehmanbrothers", Company: "Lehman Brothers", Enabled: true},
		{Type: "lever", Board: "ftx", Company: "FTX", EU: true, Enabled: true},
		{Type: model.SourceCareersURL, Board: "https://sunmicrosystems.example/careers", Company: "Sun Microsystems", Enabled: true},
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
			Company: "Enron", Label: "next_step", Confidence: "high",
			Evidence: "matched alias enron@pendejo.example + interview scheduling keywords",
			DaysAgo:  1, Archived: false, State: "open",
			From: "elena.voss@enron.example", FromName: "Elena Voss (Enron Recruiting)",
			To: "enron@pendejo.example",
			Subject: "Invitation: Technical Deep-Dive — Staff Go Storage Engineer at Enron",
			Body: "Hi Frito,\n\nThanks again for a great initial chat yesterday. The storage team loved hearing about your local-first SQLite sync and WAL replication work.\n\nWe would love to invite you to a 60-minute technical deep-dive with Bram (Principal Storage Engineer) and Jonas (CTO) this Thursday at 14:00 CET. No whiteboard trivia — we'll walk through a real compaction & crash-recovery design problem together.\n\nPlease reply to confirm whether Thursday 14:00 CET works for you, and we will send over the calendar invite.\n\nBest,\nElena Voss\nTalent Partner, Enron (Amsterdam)",
		},
		{
			Company: "Bear Stearns", Label: "unknown", Confidence: "low",
			Evidence: "matched alias bearstearns@pendejo.example — follow-up question from hiring manager",
			DaysAgo:  2, Archived: false, State: "open",
			From: "pieter@bearstearns.example", FromName: "Pieter de Vries (Bear Stearns)",
			To: "bearstearns@pendejo.example",
			Subject: "Quick question on your Bear Stearns application",
			Body: "Hi Frito,\n\nThanks for applying to our Senior Distributed Systems Engineer role. Before we schedule an intro call, could you share whether you're open to occasional visits to our Amsterdam office (roughly once a month when testing hardware gateways)?\n\nLooking forward to hearing from you,\nPieter",
		},
		{
			Company: "WorldCom", Label: "received", Confidence: "high",
			Evidence: "matched alias worldcom@pendejo.example + confirmation regex (auto-archived)",
			DaysAgo:  6, Archived: true, State: "handled",
			From: "no-reply@greenhouse.io", FromName: "WorldCom Hiring",
			To: "worldcom@pendejo.example",
			Subject: "Thank you for applying to WorldCom",
			Body: "Hi Frito,\n\nWe have received your application for the Senior Backend Engineer (Go) position at WorldCom. Our engineering hiring team reviews every application directly and will follow up within 5 business days.\n\nBest regards,\nWorldCom Team",
		},
		{
			Company: "Wirecard", Label: "received", Confidence: "high",
			Evidence: "matched alias wirecard@pendejo.example + confirmation regex (auto-archived)",
			DaysAgo:  12, Archived: true, State: "handled",
			From: "careers@wirecard.example", FromName: "Wirecard Careers",
			To: "wirecard@pendejo.example",
			Subject: "Application received — Principal Backend Engineer (Payments Ledger)",
			Body: "Hello Frito,\n\nThank you for applying to Wirecard. Your application for Principal Backend Engineer (Payments Ledger) is in review.\n\nKind regards,\nWirecard Talent Team",
		},
		{
			Company: "Quibi", Label: "rejected", Confidence: "high",
			Evidence: "matched alias quibi@pendejo.example + rejection regex (auto-archived)",
			DaysAgo:  5, Archived: true, State: "handled",
			From: "talent@quibi.example", FromName: "Quibi Recruiting",
			To: "quibi@pendejo.example",
			Subject: "Update on your application to Quibi",
			Body: "Hi Frito,\n\nThank you for taking the time to apply for the Senior Full-Stack Engineer role at Quibi. After carefully reviewing your background, we have decided not to move forward at this stage as we are prioritizing candidates with deeper React Native experience.\n\nWe wish you all the best in your search.\n\nBest,\nQuibi Team",
		},
		{
			Company: "Nortel", Label: "rejected", Confidence: "high",
			Evidence: "matched alias nortel@pendejo.example + rejection regex (auto-archived)",
			DaysAgo:  8, Archived: true, State: "handled",
			From: "no-reply@nortel.example", FromName: "Nortel Hiring",
			To: "nortel@pendejo.example",
			Subject: "Your application for Staff Developer Experience Engineer",
			Body: "Hi Frito,\n\nUnfortunately we have put this role on hold for Q1 while we finalize our platform roadmap, so we will not be moving forward right now. Thank you for your interest in Nortel.\n\nRegards,\nNortel Recruiting",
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
