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
			Title: "Staff Go Engineer — Off-Balance-Sheet Storage", Location: "Houston, TX (Remote EU)", Remote: "remote",
			Status: model.StatusInterviewing, SalaryMin: 110000, SalaryMax: 130000, Currency: "EUR",
			Score: 94, Verdict: "apply",
			Pros:    []string{"Mark-to-market revenue booking in Go", "Special-purpose-entity (SPE) sharding", "\"Ask Why\" culture + unlimited shredder access"},
			Cons:    []string{"CFO insists losses are \"eventually consistent\"", "SEC inquiry pending; Arthur Andersen won't return calls"},
			Summary: "Own append-only (and delete-immediately) ledger replication for off-balance-sheet Cayman special purpose entities.",
			Description: "Enron is the World's Leading Company. You will build high-throughput mark-to-market revenue projections in Go, automate Cayman SPE consolidation, and maintain rolling-blackout feature flags for the California energy grid.\n\nRequirements:\n- 7+ years production Go or creative accounting\n- Deep understanding of SQLite WAL durability and irreversible compaction before audits\n- Comfort explaining 20-year projected broadband earnings to skeptical analysts",
			DaysAgo: 11, AppliedDaysAgo: 9,
			Note: "Recruiter screen went well; technical deep-dive on shredder throughput with Ken & Andy scheduled for Thursday 14:00 CET.",
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/enron/staff-go-storage-engineer/application",
				ATSType:   "ashby",
				Alias:     "enron@pendejo.example",
				SalaryAsk: "€120,000 gross/yr (cash only, no stock)",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
				Answers: map[string]string{
					"Why Enron?":                         "I enjoy working close to storage engines and durability invariants—especially moving inconvenient liabilities into off-balance-sheet replicas.",
					"Work authorization in Netherlands?": "Yes — EU citizen residing in Amsterdam, no extradition—er, sponsorship—required.",
					"Annual salary expectation (EUR)":    "120000 (cash, definitely not Enron stock options)",
					"Notice period":                      "1 month (or immediately if Arthur Andersen shreds the contract)",
				},
				Notes: "Submitted via Ashby with custom Go systems CV. Asked to be paid strictly in cash.",
			},
		},
		{
			URL: "https://boards.greenhouse.io/wirecard/jobs/7182901", Company: "Wirecard",
			Title: "Principal Backend Engineer (Escrow & Payments)", Location: "Aschheim, DE (Hybrid)", Remote: "hybrid",
			Status: model.StatusInterviewing, SalaryMin: 105000, SalaryMax: 125000, Currency: "EUR",
			Score: 91, Verdict: "apply",
			Pros:    []string{"Double-entry ledger & Postgres focus", "Creative third-party acquirer reconciliation", "BaFin-approved short-selling ban"},
			Cons:    []string{"€1.9 billion missing from Philippine escrow accounts"},
			Summary: "Lead ledger reconciliation across imaginary Manila trustee accounts and webhook signing for a DAX 30 payments giant.",
			Description: "Wirecard processes global treasury and third-party acquirer settlements. You will design idempotent settlement pipelines in Go and PostgreSQL 17, plus Ed25519 signing for balance confirmations from Manila.",
			DaysAgo: 14, AppliedDaysAgo: 12,
			Note: "Passed system design round; COO Jan Marsalek dialed in from an undisclosed Moscow IP.",
			App: &seedApp{
				ApplyURL:  "https://boards.greenhouse.io/wirecard/jobs/7182901#app",
				ATSType:   "greenhouse",
				Alias:     "wirecard@pendejo.example",
				SalaryAsk: "€115,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Backend.pdf",
				Answers: map[string]string{
					"Experience with double-entry ledgers or idempotent queues?": "Designed transactional outbox pipelines in Postgres where every euro is accounted for—at least on paper.",
					"Desired annual base salary":                                 "€115,000",
				},
			},
		},

		// Shortlisted & Queued (7)
		{
			URL: "https://careers.lehmanbrothers.example/o/senior-platform-engineer-go", Company: "Lehman Brothers",
			Title: "Senior Platform Engineer (Repo 105 & Postgres)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 95000, SalaryMax: 112000, Currency: "EUR",
			Score: 93, Verdict: "apply",
			Pros:    []string{"Go + PostgreSQL + 31:1 leverage ratio", "Quarter-end Repo 105 balance-sheet scrubbing", "AAA-rated staging DB backed by NINJA loans"},
			Cons:    []string{"Rejected for CDO Architect in 2025; Fed declined bailout"},
			Summary: "Build quarter-end Repo 105 asset-hiding pipelines and subprime MBS tranche reconciliation in Go and Postgres.",
			Description: "Lehman Brothers powers fixed-income underwriting and creative quarter-end liquidity reporting across London and New York. Our platform team maintains Go Repo 105 ingestion services, Postgres partitioning, and AAA-rating generators.",
			DaysAgo: 3, QueueRank: 1,
			App: &seedApp{
				ApplyURL:  "https://careers.lehmanbrothers.example/o/senior-platform-engineer-go/c/new",
				ATSType:   "recruitee",
				Alias:     "lehmanbrothers@pendejo.example",
				SalaryAsk: "€105,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
				Answers: map[string]string{
					"Why are you interested in Lehman Brothers?": "Clean Go + Postgres architecture and rock-solid liquidity. I have worked on multi-currency ledgers that temporarily shed $50B of leverage before earnings calls.",
					"Salary expectation":                         "€105,000 (cash before Sunday night)",
				},
				Notes: "Queue #1 — form schema cached; liquidity looks totally fine as of Friday 17:00.",
			},
		},
		{
			URL: "https://jobs.ashbyhq.com/theranos/senior-backend-go", Company: "Theranos",
			Title: "Senior Backend Engineer — Single-Drop Telemetry", Location: "Remote (CET ± 2)", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 92000, SalaryMax: 110000, Currency: "EUR",
			Score: 90, Verdict: "apply",
			Pros:    []string{"Go wrapper around a hidden Siemens analyzer", "Mandatory black turtleneck dress code", "Star-studded board (zero doctors)"},
			Cons:    []string{"NDAs enforced by private investigators"},
			Summary: "Own diagnostic trace ingestion, Edison demo-mode hardcoding, and query APIs written in Go.",
			Description: "Theranos runs 200+ lab tests from a single drop of telemetry (forwarded overnight to a commercial Siemens machine in the basement). You will optimize our Go collector and fake progress bars.",
			DaysAgo: 4, QueueRank: 2,
			App: &seedApp{
				ApplyURL:  "https://jobs.ashbyhq.com/theranos/senior-backend-go/application",
				ATSType:   "ashby",
				Alias:     "theranos@pendejo.example",
				SalaryAsk: "€102,000 gross/yr",
				CVVariant: "CV_Frito_Pendejo_Go_Systems.pdf",
				Answers: map[string]string{
					"What excites you about observability?": "Making tiny, mysterious black boxes look rock-solid during Walgreens demos.",
				},
			},
		},
		{
			URL: "https://jobs.lever.co/ftx/7b2a9d10-4c8e", Company: "FTX",
			Title: "Senior Full-Stack Engineer (QuickBooks / React)", Location: "Nassau / Remote EU", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 90000, SalaryMax: 108000, Currency: "EUR",
			Score: 88, Verdict: "apply",
			Pros:    []string{"Exact Go + React + QuickBooks overlap", "Expense approvals via Slack emoji in Nassau", "Effective altruism beanbag culture"},
			Cons:    []string{"Customer deposits commingled in Alameda staging DB"},
			Summary: "Ship exchange control plane APIs in Go, QuickBooks accounting sync, and secret backdoor flags for Alameda.",
			Description: "FTX runs high-throughput crypto custody backed by FTT tokens printed in-house and managed via group chat.",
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
			Title: "Senior Software Engineer — Hot Wallet Security", Location: "Tokyo / Remote EU", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 95000, SalaryMax: 115000, Currency: "EUR",
			Score: 87, Verdict: "apply",
			Pros:    []string{"Found 200,000 BTC in an old wallet.dat", "Originally built for Magic: The Gathering cards"},
			Cons:    []string{"850,000 BTC missing due to transaction malleability"},
			Summary: "Design hot-wallet isolation, PHP-to-Go migration, and cold-storage audits across Mt. Gox's exchange.",
			Description: "Mt. Gox handles 70% of global Bitcoin volume on a battle-tested PHP monolith with no version control.",
			DaysAgo: 6, QueueRank: 4,
		},
		{
			URL: "https://jobs.ashbyhq.com/svb/staff-product-engineer", Company: "Silicon Valley Bank",
			Title: "Staff Product Engineer (Duration Risk & Go)", Location: "Amsterdam, NL", Remote: "hybrid",
			Status: model.StatusShortlisted, SalaryMin: 96000, SalaryMax: 114000, Currency: "EUR",
			Score: 85, Verdict: "apply",
			Pros:    []string{"Long-dated 1.5% Treasuries locked until 2032", "Zero interest-rate hedging overhead"},
			Cons:    []string{"48-hour VC group-chat bank-run risk on Thursdays"},
			Summary: "Build startup treasury dashboards and high-concurrency wire-withdrawal queues.",
			Description: "Silicon Valley Bank automates unhedged held-to-maturity bond portfolios for European startups.",
			DaysAgo: 7, QueueRank: 5,
		},
		{
			URL: "https://careers.sunmicrosystems.example/o/backend-engineer-elixir-go", Company: "Sun Microsystems",
			Title: "Senior Backend Engineer (SPARC / Solaris)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusShortlisted, SalaryMin: 88000, SalaryMax: 102000, Currency: "EUR",
			Score: 83, Verdict: "apply",
			Pros:    []string{"The Network Is The Computer", "ZFS & DTrace heritage"},
			Cons:    []string{"Larry Ellison keeps circling the parking lot"},
			Summary: "Maintain SPARC telemetry ingestion and Solaris edge agents.",
			Description: "Sun Microsystems builds workstations and dot-com era servers at 10x price-to-sales.",
			DaysAgo: 8,
		},
		{
			URL: "https://jobs.ashbyhq.com/solyndra/senior-infra-engineer", Company: "Solyndra",
			Title: "Senior Infrastructure Engineer (Cylindrical Solar)", Location: "Utrecht, NL (Hybrid)", Remote: "hybrid",
			Status: model.StatusShortlisted, SalaryMin: 86000, SalaryMax: 98000, Currency: "EUR",
			Score: 79, Verdict: "maybe",
			Pros:    []string{"$535M federal loan guarantee runway", "Terraform + AWS + Go tooling"},
			Cons:    []string{"Polysilicon prices dropped 80% overnight"},
			Summary: "Automate multi-account AWS infrastructure for cylindrical CIGS solar tubes.",
			Description: "Solyndra builds glass-tube solar telemetry for municipal utilities.",
			DaysAgo: 9,
		},

		// Applied (5, including 2 stale >14d and 1 company with open ambiguous email)
		{
			URL: "https://jobs.ashbyhq.com/bearstearns/senior-systems-engineer", Company: "Bear Stearns",
			Title: "Senior Distributed Systems Engineer — Subprime", Location: "Amsterdam, NL (Remote EU)", Remote: "remote",
			Status: model.StatusApplied, SalaryMin: 98000, SalaryMax: 118000, Currency: "EUR",
			Score: 91, Verdict: "apply",
			Pros:    []string{"Go + Raft + high-grade structured credit funds", "CEO plays competitive bridge on Fridays"},
			Cons:    []string{"JPMorgan rumored to offer $2/share over the weekend"},
			Summary: "Build real-time liquidity dispatch schedulers in Go for High-Grade Structured Credit Enhanced Leveraged Funds.",
			Description: "Bear Stearns coordinates real-time mortgage-backed risk analytics across European markets.",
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
			Title: "Senior Backend Engineer (CapEx Classification)", Location: "Remote Europe", Remote: "remote",
			Score: 86, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 90000, SalaryMax: 105000, Currency: "EUR",
			Pros: []string{"Pure Go backend & creative $11B EBITDA reporting"}, Cons: []string{"Routine line costs reclassified as capital assets"},
			Summary: "Build automated OpEx-to-CapEx reclassification pipelines in Go.", Description: "WorldCom delivers telecom billing and imaginative balance sheets globally.",
			DaysAgo: 10, AppliedDaysAgo: 6,
			App: &seedApp{ApplyURL: "https://boards.greenhouse.io/worldcom/jobs/449210", ATSType: "greenhouse", Alias: "worldcom@pendejo.example", SalaryAsk: "€100,000"},
		},
		{
			URL: "https://jobs.lever.co/blockbuster/senior-data-platform", Company: "Blockbuster",
			Title: "Senior Backend Engineer — Late-Fee Engine", Location: "Remote EU", Remote: "remote",
			Score: 84, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 92000, SalaryMax: 108000, Currency: "EUR",
			Pros: []string{"SQL query planning & VHS rewind tracking"}, Cons: []string{"Passed on buying Netflix for $50M"},
			Summary: "Work on federated SQL late-fee calculation in Go.", Description: "Blockbuster builds brick-and-mortar VHS rental analytics for European stores.",
			DaysAgo: 21, AppliedDaysAgo: 18, // Stale (>14d)
			App: &seedApp{ApplyURL: "https://jobs.lever.co/blockbuster/senior-data-platform/apply", ATSType: "lever", Alias: "blockbuster@pendejo.example", SalaryAsk: "€100,000"},
		},
		{
			URL: "https://careers.panam.example/o/staff-api-engineer", Company: "Pan Am",
			Title: "Staff API Engineer (Clipper Class Booking)", Location: "Remote Europe", Remote: "remote",
			Score: 85, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 94000, SalaryMax: 110000, Currency: "EUR",
			Pros: []string{"Iconic blue globe branding", "Modern Go + Postgres stack"}, Cons: []string{"Chapter 11 restructuring underway"},
			Summary: "Build real-time transatlantic fare aggregation APIs.", Description: "Pan Am connects 40+ European hubs through a single booking API.",
			DaysAgo: 20, AppliedDaysAgo: 16, // Stale (>14d)
			App: &seedApp{ApplyURL: "https://careers.panam.example/o/staff-api-engineer", ATSType: "recruitee", Alias: "panam@pendejo.example", SalaryAsk: "€102,000"},
		},
		{
			URL: "https://jobs.ashbyhq.com/juicero/senior-software-engineer", Company: "Juicero",
			Title: "Senior Software Engineer — QR-Locked Juice Press", Location: "Amsterdam, NL", Remote: "hybrid",
			Score: 82, Verdict: "apply", Status: model.StatusApplied, SalaryMin: 88000, SalaryMax: 100000, Currency: "EUR",
			Pros: []string{"$400 Wi-Fi DRM press for hand-squeezable bags", "TypeScript + Go instrumentation"}, Cons: []string{"Bloomberg reporter squeezed pouch with bare hands"},
			Summary: "Build Wi-Fi connected QR-pack validation and 4-ton press telemetry.", Description: "Juicero prevents unauthorized offline kale squeezing via cloud-connected DRM.",
			DaysAgo: 6, AppliedDaysAgo: 4,
		},

		// Rejected (3, including prior Lehman Brothers role to showcase "Reapply ×1" company history!)
		{
			URL: "https://careers.lehmanbrothers.example/o/staff-cdo-architect-2025", Company: "Lehman Brothers",
			Title: "Staff CDO Tranche Architect (2025)", Location: "Remote Europe", Remote: "remote",
			Score: 88, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 105000, SalaryMax: 120000, Currency: "EUR",
			Pros: []string{"Strong synthetic CDO scope"}, Cons: []string{"Repackaged subprime mortgages into AAA tranches"},
			Summary: "Previous opening at Lehman Brothers from last year — triggers Reapply ×1 history badge.",
			Description: "Archived 2025 Staff CDO Tranche Architect listing at Lehman Brothers.",
			DaysAgo: 120, AppliedDaysAgo: 118,
			Note: "Recruiter noted Dick Fuld filled the role internally and encouraged re-applying for Senior Platform Engineer (Repo 105).",
		},
		{
			URL: "https://jobs.ashbyhq.com/quibi/senior-fullstack-ts", Company: "Quibi",
			Title: "Senior Full-Stack Engineer (Turnstyle 90° Video)", Location: "Remote EU", Remote: "remote",
			Score: 81, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 88000, SalaryMax: 102000, Currency: "EUR",
			Pros: []string{"$1.75B seed funding"}, Cons: []string{"Blocks screenshots; shut down in 6 months"},
			Summary: "Build quick-bite portrait/landscape mobile video workflows in TypeScript.", Description: "Quibi builds portrait/landscape video workflows strictly for commuters in 2020.",
			DaysAgo: 13, AppliedDaysAgo: 11,
		},
		{
			URL: "https://boards.greenhouse.io/nortel/jobs/881023", Company: "Nortel",
			Title: "Staff Developer Experience Engineer", Location: "Remote Europe", Remote: "remote",
			Score: 85, Verdict: "apply", Status: model.StatusRejected, SalaryMin: 95000, SalaryMax: 115000, Currency: "EUR",
			Pros: []string{"Used to be 35% of the entire TSX"}, Cons: []string{"Headcount paused since 2009 bankruptcy"},
			Summary: "Own Nortel's Go CLI and patent-auction sandbox.", Description: "Nortel provides telecom infrastructure and developer tools.",
			DaysAgo: 16, AppliedDaysAgo: 14,
		},

		// Ghosted (1)
		{
			URL: "https://jobs.lever.co/arthurandersen/backend-lead", Company: "Arthur Andersen",
			Title: "Backend Tech Lead — Document Retention", Location: "Amsterdam, NL", Remote: "hybrid",
			Score: 80, Verdict: "apply", Status: model.StatusGhosted, SalaryMin: 95000, SalaryMax: 110000, Currency: "EUR",
			Pros: []string{"Big Five accounting pedigree"}, Cons: []string{"Shredded application along with Enron audit trail"},
			Summary: "Lead a 5-person audit & accelerated document-destruction API squad.", Description: "Arthur Andersen builds high-speed compliance shredding tools.",
			DaysAgo: 42, AppliedDaysAgo: 40,
		},

		// Skipped via deterministic prefilter (3)
		{
			URL: "https://jobs.ashbyhq.com/petscom/junior-frontend-intern", Company: "Pets.com",
			Title: "Junior Sock Puppet Engineer (Intern)", Location: "Remote Europe", Remote: "remote",
			Status: model.StatusSkipped, Prefilter: "title_excluded: junior, intern",
			Summary: "Auto-skipped by deterministic prefilter before LLM triage.", Description: "Super Bowl ad campaign internship (shipping 20kg dog food bags at a loss).",
			DaysAgo: 2,
		},
		{
			URL: "https://boards.greenhouse.io/creditsuisse/jobs/90123", Company: "Credit Suisse",
			Title: "Senior Risk Engineer (Archegos & Greensill)", Location: "Zurich, CH (Onsite)", Remote: "onsite",
			Status: model.StatusSkipped, Prefilter: "onsite_city_excluded: zurich",
			Summary: "Auto-skipped by location hard rule before LLM triage.", Description: "5 days/week onsite in Zurich (now UBS).",
			DaysAgo: 3,
		},
		{
			URL: "https://jobs.lever.co/myspace/senior-fullstack", Company: "MySpace",
			Title: "Senior Full-Stack Engineer (Tom's Top 8)", Location: "Amsterdam, NL", Remote: "hybrid",
			SalaryMin: 58000, SalaryMax: 65000, Currency: "EUR",
			Status: model.StatusSkipped, Prefilter: "salary_below_floor: 65000 EUR < 85000 EUR",
			Summary: "Auto-skipped by salary floor rule before LLM triage.", Description: "Maintain autoplay profile music and sparkling GIF backgrounds.",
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
			Evidence: "matched alias enron@pendejo.example + shredder & SPE deep-dive invite",
			DaysAgo:  1, Archived: false, State: "open",
			From: "andy.fastow@enron.example", FromName: "Andy Fastow (Enron Special Purpose Recruiting)",
			To: "enron@pendejo.example",
			Subject: "Invitation: Technical Deep-Dive — Staff Go Engineer (Off-Balance-Sheet Storage)",
			Body: "Hi Frito,\n\nThanks again for a great initial chat yesterday. The storage team loved hearing about your append-only WAL work — we mostly need the opposite (instant, unrecoverable compaction before the SEC shows up).\n\nWe would love to invite you to a 60-minute technical deep-dive with Ken and Jeff this Thursday at 14:00 CET. No whiteboard trivia — we'll walk through booking 20 years of projected broadband revenue in Q1 and moving inconvenient liabilities into Cayman LJM partnerships.\n\nPlease reply to confirm whether Thursday 14:00 CET works for you. (Our auditors at Arthur Andersen kindly ask that you do not retain this email.)\n\nBest,\nAndy Fastow\nSpecial Purpose Talent Partner, Enron (Houston)",
		},
		{
			Company: "Bear Stearns", Label: "unknown", Confidence: "low",
			Evidence: "matched alias bearstearns@pendejo.example — \"is $2/share equity acceptable?\"",
			DaysAgo:  2, Archived: false, State: "open",
			From: "jimmy@bearstearns.example", FromName: "Jimmy Cayne (Bear Stearns)",
			To: "bearstearns@pendejo.example",
			Subject: "Quick question on your Bear Stearns application",
			Body: "Hi Frito,\n\nThanks for applying to our Senior Distributed Systems Engineer (Subprime) role. Before we schedule an intro call, could you confirm whether you're comfortable with an equity package priced around $2/share and no Friday calls during bridge tournaments?\n\nOur liquidity position is totally fine,\nJimmy",
		},
		{
			Company: "WorldCom", Label: "received", Confidence: "high",
			Evidence: "matched alias worldcom@pendejo.example + CapEx receipt (auto-archived)",
			DaysAgo:  6, Archived: true, State: "handled",
			From: "no-reply@greenhouse.io", FromName: "WorldCom Hiring",
			To: "worldcom@pendejo.example",
			Subject: "Thank you for applying to WorldCom",
			Body: "Hi Frito,\n\nWe have received your application for the Senior Backend Engineer (CapEx Classification) position at WorldCom and capitalized your recruiting costs over the next 40 years.\n\nBest regards,\nWorldCom Team",
		},
		{
			Company: "Wirecard", Label: "received", Confidence: "high",
			Evidence: "matched alias wirecard@pendejo.example + Manila escrow receipt (auto-archived)",
			DaysAgo:  12, Archived: true, State: "handled",
			From: "careers@wirecard.example", FromName: "Wirecard Careers",
			To: "wirecard@pendejo.example",
			Subject: "Application received — Principal Backend Engineer (Escrow & Payments)",
			Body: "Hello Frito,\n\nThank you for applying to Wirecard. Your application is safely held in escrow at a reputable Manila bank that definitely exists.\n\nKind regards,\nWirecard Talent Team",
		},
		{
			Company: "Quibi", Label: "rejected", Confidence: "high",
			Evidence: "matched alias quibi@pendejo.example + shut down after 6 months (auto-archived)",
			DaysAgo:  5, Archived: true, State: "handled",
			From: "talent@quibi.example", FromName: "Quibi Recruiting",
			To: "quibi@pendejo.example",
			Subject: "Update on your application to Quibi",
			Body: "Hi Frito,\n\nThank you for applying to Quibi. After carefully burning $1.75 billion in six months, we have decided not to move forward with this role or the company.\n\nBest,\nQuibi Team",
		},
		{
			Company: "Nortel", Label: "rejected", Confidence: "high",
			Evidence: "matched alias nortel@pendejo.example + rejection regex (auto-archived)",
			DaysAgo:  8, Archived: true, State: "handled",
			From: "no-reply@nortel.example", FromName: "Nortel Hiring",
			To: "nortel@pendejo.example",
			Subject: "Your application for Staff Developer Experience Engineer",
			Body: "Hi Frito,\n\nUnfortunately we have put this role on hold while auctioning off our remaining 6,000 patents, so we will not be moving forward right now.\n\nRegards,\nNortel Recruiting",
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
