package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/mattn/go-isatty"
	"github.com/moroz/reverse-ats/internal/apply"
	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/inbox"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/mailcrypto"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/prepare"
	"github.com/moroz/reverse-ats/internal/server"
	"github.com/moroz/reverse-ats/internal/setup"
	"github.com/moroz/reverse-ats/internal/store"
	"github.com/moroz/reverse-ats/internal/triage"
	"github.com/moroz/reverse-ats/web"
)

var version = "0.1.0"

const helpText = `jobhunt — local-first reverse ATS (single-binary Go CLI + web UI)

Pipeline
  init [dir] [--yes] [--harness agy,claude,codex] [--storage sqlite|turso] [--no-git] [--no-mise]
                                    interactive Bubble Tea setup wizard (first run or TTY) to create a personal job-search repo
  doctor [--json]                   verify git, mise, Playwright/Chromium, harness CLIs, TOML configs, and OS keyring / secrets
  secrets [status|set|delete|generate-key]
                                    manage secrets in OS keyring (env > OS keyring; never prints values)
  run [--limit N] [--no-mark]       ingest → prefilter → triage → shortlist
  scrape [--source S] [--no-ingest]
                                    collect postings into data/raw/*.jsonl and ingest them
                                    S = all, ats, careers, or a source type
  sources [list] [--json]           job boards and careers pages that scrape reads, with their last result
  sources add <type> <board | url> [--company C] [--eu] [--follow-links RE] [--max-links N] [--domain D]
  sources import <file.jsonl | ->
  sources enable | disable | remove <id> [<id> ...]
  detect-ats <careers-url> [--add] [--company C] [--json]
                                    find a company's job board, and add it with --add
  ingest [file.jsonl | - ...]       ingest data/raw/*.jsonl, explicit files, or stdin ('-')
  dedup                             re-run fuzzy duplicate merge across the DB
  prefilter [--all]                 deterministic hard rules from config/profile.toml
  triage [--limit N]                LLM scoring using config/llm.toml
  triage export [--limit N] [--json]   agent mode: write a batch file for an external agent to score
  triage import <results.json>      import scored JSON array from agent mode
  shortlist [--n N] [--no-mark] [--json]   promote & list top N scored jobs in DB

CRM & Web UI
  crm [--host 127.0.0.1] [--port 4321] [--river-db PATH] [--sync-interval 30s] [--cdp-url URL] [--browser-profile DIR] [--browser-bin BIN] [--log-level info] [--log-format text|json]
                                    serve the embedded reverse-ATS web UI + JSON API (with background Turso sync, River worker & 1-click Brave CDP apply)
  serve [--host ...] [--port ...]   alias for crm
  sync [--pull] [--push] [--stats] [--json]
                                    sync local Turso replica with remote Turso Cloud
  next [-n N] [--include-duplicates | --hide-applied] [--json]
                                    show the next job(s) to apply to (queue_rank first, then shortlisted by score, skipping active duplicate companies)
  queue [list [--include-duplicates | --hide-applied] | set <ids...> | add [--top] <ids...> | remove <ids...> | clear]
                                    inspect or manage the explicit application queue in the DB
  apply [<id | next> ...] [--hide-applied] [--cdp] [--cdp-url URL] [--browser-profile DIR] [--browser-bin BIN] [--fetch-form] [--install] [--cv PATH] [--chromium PATH] [--answers-json FILE]
                                    launch visible Chromium (or dedicated Brave via --cdp) to prefill ATS forms from DB + config/applicant-profile.toml (never clicks Submit)
  list [--status S] [--min N] [--hide-active | --hide-applied] [--limit N] [--json] [--fields a,b]
  show <id> [--json]
  add --url U --company C --title T [--location L] [--remote R] [--status S] [--description D]
  applied <id> [<id> ...] [--note "..."]
  status <id> <status> [--note "..."]    statuses: new, skipped, shortlisted, applied, interviewing, offer, rejected, ghosted, withdrawn, closed
  note <id> <text...>
  app show <id> [--json]
  app set <id> [--apply-url U] [--ats T] [--email E] [--salary S] [--cv C] [--notes N] [--cover-letter-file F] [--answers-json F|-] [--schema-json F|-] [--answer K=V]
  app prepare [--essays | --cover-letter | --mode factual|essays|cover_letter|full] [--hide-applied] <id | next> [...] [--json]
                                    fetch live ATS form & prepare factual fields (default), draft essays, or draft a cover letter with [essay] model + dossiers
  app cover-letter <id> [--print-path] [--json]
                                    compile/materialize a per-company cover letter PDF via Typst
  app list [--json]
  interviews [--json]                list linked interview times and roles
  stats [--json]

Inbox
  inbox [--since DAYS] [--archive | --no-archive] [--archive-mailbox NAME] [--reclassify] [--backfill] [--calendar-only] [--dry-run] [--llm-verify] [--json]
                                    privacy-gated JMAP/IMAP scan (compresses & encrypts matched emails; requires JOBHUNT_SECRET_KEY_BASE unless storeEmails = false)
  inbox list [--state open|handled|all] [--json]
                                    list persisted inbox items (metadata only)
  inbox export [--state open|all] [--limit N] [--json]
                                    export ONLY job-specific alias emails for LLM/agent classification
  inbox import <results.json | -> [--dry-run] [--json]
                                    import agent-classified inbox verdicts back into inbox_items
  inbox reclassify [--dry-run] [--json]
                                    re-run regex classifier over stored encrypted emails locally

Other
  version                           print version
  help                              show this help
`

func main() {
	slog.SetDefault(newLogger(os.Getenv("LOG_LEVEL"), os.Getenv("LOG_FORMAT")))
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func newLogger(levelStr, formatStr string) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(strings.TrimSpace(formatStr), "json") {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}

func isInteractiveTTY() bool {
	return isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())
}

func run(args []string) error {
	if len(args) == 0 {
		paths := config.ResolvePaths()
		if isInteractiveTTY() && !setup.IsWorkspaceInitialized(paths.Home) {
			return cmdInit("--wizard")
		}
		fmt.Print(helpText)
		return nil
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(helpText)
		return nil
	}
	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "version", "--version", "-v":
		fmt.Printf("jobhunt %s\n", version)
		return nil
	case "init":
		return cmdInit(rest...)
	case "doctor":
		return cmdDoctor(rest)
	case "secrets":
		return cmdSecrets(rest)
	}

	paths := config.ResolvePaths()
	readOnly := isReadOnlyCommand(cmd, rest)
	st, err := store.Open(store.OpenOptions{
		DefaultPath:      paths.DBPath,
		ReadOnly:         readOnly,
		RequireLocalSync: requiresLocalSync(cmd),
	})
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var cmdErr error
	switch cmd {
	case "scrape":
		cmdErr = cmdScrape(ctx, st, paths, rest)
	case "sources":
		cmdErr = cmdSources(st, rest)
	case "detect-ats":
		cmdErr = cmdDetectATS(ctx, st, rest)
	case "ingest":
		cmdErr = cmdIngest(st, paths, rest)
	case "dedup":
		merged, err := ingest.DedupPass(st)
		if err != nil {
			cmdErr = err
		} else {
			fmt.Printf("merged %d duplicate(s)\n", merged)
		}
	case "prefilter":
		cmdErr = cmdPrefilter(st, paths, rest)
	case "triage":
		cmdErr = cmdTriage(ctx, st, paths, rest)
	case "shortlist":
		cmdErr = cmdShortlist(st, paths, rest)
	case "run":
		cmdErr = cmdRun(ctx, st, paths, rest)
	case "list":
		cmdErr = cmdList(st, rest)
	case "next":
		cmdErr = cmdNext(st, rest)
	case "queue":
		cmdErr = cmdQueue(st, rest)
	case "apply":
		cmdErr = cmdApply(ctx, st, paths, rest)
	case "show":
		cmdErr = cmdShow(st, rest)
	case "add":
		cmdErr = cmdAdd(st, rest)
	case "applied":
		cmdErr = cmdApplied(st, rest)
	case "status":
		cmdErr = cmdStatus(st, rest)
	case "note":
		cmdErr = cmdNote(st, rest)
	case "app":
		cmdErr = cmdApp(ctx, st, paths, rest)
	case "interviews":
		cmdErr = cmdInterviews(st, rest)
	case "stats":
		cmdErr = cmdStats(st, rest)
	case "inbox":
		cmdErr = cmdInbox(ctx, st, paths, rest)
	case "sync":
		return cmdSync(ctx, st, rest)
	case "crm", "serve":
		return cmdCRM(ctx, st, paths, rest)
	default:
		fmt.Print(helpText)
		return fmt.Errorf("unknown command %q", cmd)
	}
	if cmdErr != nil {
		return cmdErr
	}
	// Auto-push any pending local writes to Turso Cloud after CLI mutations.
	if !readOnly && st.SyncCapable() && os.Getenv("JOBHUNT_NO_AUTO_PUSH") == "" {
		pushCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, pushErr := st.PushPending(pushCtx)
		cancel()
		if pushErr != nil {
			slog.Warn("local write saved; Turso push deferred (will retry on next sync)", "err", pushErr)
		}
	}
	return nil
}

func isReadOnlyCommand(cmd string, rest []string) bool {
	switch cmd {
	case "list", "next", "show", "stats", "interviews":
		return true
	case "queue":
		return len(rest) == 0 || rest[0] == "list" || strings.HasPrefix(rest[0], "-")
	case "app":
		return len(rest) == 0 || rest[0] == "show" || rest[0] == "list" || rest[0] == "cover-letter"
	case "inbox":
		return len(rest) > 0 && (rest[0] == "list" || rest[0] == "export")
	case "triage":
		return len(rest) > 0 && rest[0] == "export"
	default:
		return false
	}
}

func requiresLocalSync(cmd string) bool {
	switch cmd {
	case "crm", "serve", "sync":
		return true
	default:
		return false
	}
}

func cmdInit(args ...string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	dirFlag := fs.String("dir", "", "target workspace directory (default: JOBHUNT_HOME or current directory)")
	harnessFlag := fs.String("harness", "", "comma-separated AI harnesses to scaffold: agy,claude,codex")
	storageFlag := fs.String("storage", "sqlite", "database backend: sqlite | turso")
	triageFlag := fs.String("triage", "harness", "triage LLM provider: harness | claude | agy | codex | agent | anthropic | openai | command")
	noGit := fs.Bool("no-git", false, "skip git init")
	noMise := fs.Bool("no-mise", false, "skip mise.toml")
	nonInteractive := fs.Bool("non-interactive", false, "skip the interactive TUI wizard")
	yesFlag := fs.Bool("yes", false, "accept defaults without launching the TUI wizard")
	wizardFlag := fs.Bool("wizard", false, "launch the interactive TUI setup wizard")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}

	paths := config.ResolvePaths()
	targetDir := strings.TrimSpace(*dirFlag)
	if targetDir == "" && fs.NArg() > 0 {
		targetDir = fs.Arg(0)
	}
	if targetDir == "" {
		targetDir = paths.Home
	}

	hasScriptedFlags := *yesFlag || *nonInteractive || *harnessFlag != "" || *dirFlag != "" || fs.NArg() > 0 || *noGit || *noMise || *storageFlag != "sqlite" || *triageFlag != "harness"
	useWizard := (*wizardFlag || (!hasScriptedFlags && isInteractiveTTY())) && !*nonInteractive && !*yesFlag

	var opts setup.Options
	if useWizard {
		defaultDisplay := "."
		if *dirFlag != "" || fs.NArg() > 0 {
			defaultDisplay = targetDir
		} else if envHome := strings.TrimSpace(os.Getenv("JOBHUNT_HOME")); envHome != "" {
			defaultDisplay = envHome
		}
		chosen, canceled, err := setup.RunWizard(defaultDisplay)
		if err != nil {
			return err
		}
		if canceled {
			fmt.Println("Setup canceled. Run `jobhunt init` when ready or `jobhunt --help` to see all commands.")
			return nil
		}
		opts = chosen
	} else if !hasScriptedFlags {
		// Non-TTY bare `jobhunt init` preserves minimal config/prompt/schema/DB scaffolding.
		opts = setup.Options{
			Dir:     targetDir,
			Minimal: true,
		}
	} else {
		opts = setup.DefaultOptions(targetDir)
		opts.InitGit = !*noGit
		opts.CreateMiseTOML = !*noMise
		opts.StorageMode = strings.ToLower(strings.TrimSpace(*storageFlag))
		opts.LLMProvider = strings.ToLower(strings.TrimSpace(*triageFlag))
		if strings.TrimSpace(*harnessFlag) != "" {
			var harnesses []setup.Harness
			for _, part := range strings.Split(*harnessFlag, ",") {
				switch h := setup.Harness(strings.ToLower(strings.TrimSpace(part))); h {
				case setup.HarnessAgy, setup.HarnessClaude, setup.HarnessCodex:
					harnesses = append(harnesses, h)
				case "":
				default:
					return fmt.Errorf("unknown harness %q (expected agy, claude, or codex)", part)
				}
			}
			opts.Harnesses = harnesses
		}
	}

	res, err := setup.Apply(opts)
	if err != nil {
		return err
	}
	if opts.Minimal {
		for _, c := range res.Created {
			fmt.Fprintf(os.Stderr, "created %s\n", c)
		}
		for _, w := range res.Warnings {
			fmt.Fprintf(os.Stderr, "warning: %s\n", w)
		}
		fmt.Println("Ready. Edit config/profile.toml and config/llm.toml, drop JSONL files into data/raw/, then run: jobhunt run")
		return nil
	}

	outPaths := config.Paths{
		Home:      res.Dir,
		ConfigDir: filepath.Join(res.Dir, "config"),
		DataDir:   filepath.Join(res.Dir, "data"),
		RawDir:    filepath.Join(res.Dir, "data", "raw"),
		PromptDir: filepath.Join(res.Dir, "prompts"),
		DBPath:    res.DBPath,
	}
	rep := setup.RunDoctor(outPaths, opts.Harnesses)
	fmt.Print(setup.RenderSetupSummary(res, opts, rep))
	return nil
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	paths := config.ResolvePaths()
	rep := setup.RunDoctor(paths, nil)
	if *asJSON {
		printJSON(rep)
		return nil
	}
	fmt.Print(setup.RenderDoctor(rep))
	return nil
}

func cmdIngest(st *store.Store, paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	stats, err := ingest.IngestFiles(st, paths.RawDir, fs.Args())
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(stats)
	} else {
		fmt.Printf("ingested %d file(s): +%d new, %d duplicates merged, %d invalid\n", stats.Files, stats.Inserted, stats.Merged, stats.Invalid)
	}
	for i, e := range stats.Errors {
		if i >= 10 {
			break
		}
		fmt.Fprintf(os.Stderr, "  ! %s\n", e)
	}
	return nil
}

func cmdPrefilter(st *store.Store, paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("prefilter", flag.ContinueOnError)
	all := fs.Bool("all", false, "re-run on all new jobs")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	p, err := config.LoadProfile(paths)
	if err != nil {
		return err
	}
	res, err := triage.RunPrefilter(st, p, *all)
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
	} else {
		fmt.Printf("prefilter: %d pass, %d skipped\n", res.Passed, res.Failed)
	}
	return nil
}

func cmdTriage(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	if len(args) > 0 && args[0] == "export" {
		fs := flag.NewFlagSet("triage export", flag.ContinueOnError)
		limit := fs.Int("limit", 25, "max postings")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, args[1:]); err != nil {
			return err
		}
		p, err := config.LoadProfile(paths)
		if err != nil {
			return err
		}
		res, err := triage.ExportBatch(st, paths, p, *limit)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(res)
			return nil
		}
		if res.Count == 0 {
			fmt.Println("Nothing to triage.")
			return nil
		}
		fmt.Printf("Wrote %d postings to %s\nScore them, write %s, then: jobhunt triage import %s\n", res.Count, res.File, res.ResultsFile, res.ResultsFile)
		return nil
	}
	if len(args) > 0 && args[0] == "import" {
		if len(args) < 2 {
			return errors.New("usage: jobhunt triage import <results.json>")
		}
		p, err := config.LoadProfile(paths)
		if err != nil {
			return err
		}
		res, err := triage.ImportResults(st, p, args[1], "agent")
		if err != nil {
			return err
		}
		fmt.Printf("imported %d\n", res.Imported)
		for _, e := range res.Errors {
			fmt.Fprintf(os.Stderr, "  ! %s\n", e)
		}
		return nil
	}

	fs := flag.NewFlagSet("triage", flag.ContinueOnError)
	limit := fs.Int("limit", 100, "max postings")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	p, err := config.LoadProfile(paths)
	if err != nil {
		return err
	}
	cfg, err := config.LoadLLM(paths)
	if err != nil {
		return err
	}
	if cfg.Provider == "agent" {
		fmt.Println(`provider is "agent": run "jobhunt triage export"`)
		return nil
	}
	res, err := triage.RunTriage(ctx, st, paths, p, cfg, *limit)
	if err != nil {
		return err
	}
	fmt.Printf("triaged %d, failed %d\n", res.Done, res.Failed)
	return nil
}

func cmdShortlist(st *store.Store, paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("shortlist", flag.ContinueOnError)
	n := fs.Int("n", 0, "shortlist size")
	noMark := fs.Bool("no-mark", false, "do not mark new jobs as shortlisted")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	p, err := config.LoadProfileOptional(paths)
	if err != nil {
		return err
	}
	size := *n
	if size <= 0 {
		size = p.EffectiveShortlistSize()
	}
	rows, err := triage.Shortlist(st, size, !*noMark)
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(rows)
	} else {
		printJobs(rows)
	}
	return nil
}

func cmdRun(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	limit := fs.Int("limit", 100, "max postings to triage")
	noMark := fs.Bool("no-mark", false, "do not mark shortlisted jobs")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	p, err := config.LoadProfile(paths)
	if err != nil {
		return err
	}
	ing, err := ingest.IngestFiles(st, paths.RawDir, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "ingest: +%d new, %d merged\n", ing.Inserted, ing.Merged)
	pf, err := triage.RunPrefilter(st, p, false)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "prefilter: %d pass, %d skipped\n", pf.Passed, pf.Failed)

	cfg, err := config.LoadLLM(paths)
	if err != nil {
		return err
	}
	if cfg.Provider == "agent" {
		expLimit := *limit
		if expLimit == 100 {
			expLimit = 40
		}
		r, err := triage.ExportBatch(st, paths, p, expLimit)
		if err != nil {
			return err
		}
		if r.Count == 0 {
			fmt.Println("Nothing new to triage.")
		} else {
			fmt.Printf("AGENT ACTION NEEDED: score %s → %s, then: jobhunt triage import %s && jobhunt shortlist\n", r.File, r.ResultsFile, r.ResultsFile)
		}
		return nil
	}
	tr, err := triage.RunTriage(ctx, st, paths, p, cfg, *limit)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "triage: %d scored, %d failed\n", tr.Done, tr.Failed)
	rows, err := triage.Shortlist(st, p.EffectiveShortlistSize(), !*noMark)
	if err != nil {
		return err
	}
	printJobs(rows)
	return nil
}

// listJobs pages through the store, which caps a single query at listPageSize rows.
func listJobs(st *store.Store, f store.ListJobsFilter, limit int) ([]model.JobRow, error) {
	const listPageSize = 1000
	rows := []model.JobRow{} // not nil, so an empty list prints as [] in JSON
	if limit <= 0 {
		page, err := st.ListJobs(f)
		return append(rows, page...), err
	}
	for len(rows) < limit {
		f.Offset = len(rows)
		f.Limit = min(limit-len(rows), listPageSize)
		page, err := st.ListJobs(f)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(page) < f.Limit {
			break
		}
	}
	return rows, nil
}

func resolveListHideApplied(hideActive, hideApplied bool) (store.HideAppliedMode, error) {
	if hideActive && hideApplied {
		return store.HideAppliedNone, errors.New("cannot combine --hide-active and --hide-applied")
	}
	if hideApplied {
		return store.HideAppliedAny, nil
	}
	if hideActive {
		return store.HideAppliedActive, nil
	}
	return store.HideAppliedNone, nil
}

func resolveQueueHideApplied(includeDups, hideApplied bool) (store.HideAppliedMode, error) {
	if includeDups && hideApplied {
		return store.HideAppliedNone, errors.New("cannot combine --include-duplicates and --hide-applied")
	}
	if includeDups {
		return store.HideAppliedNone, nil
	}
	if hideApplied {
		return store.HideAppliedAny, nil
	}
	return store.HideAppliedActive, nil
}

func cmdList(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	statusStr := fs.String("status", "", "comma-separated status filter")
	minScore := fs.Int("min", 0, "minimum triage score")
	hideActive := fs.Bool("hide-active", false, "hide companies with an active applied/interviewing/offer job")
	hideApplied := fs.Bool("hide-applied", false, "hide companies with any prior application (including rejected/ghosted/withdrawn)")
	limit := fs.Int("limit", 50, "max rows")
	asJSON := fs.Bool("json", false, "output JSON")
	fields := fs.String("fields", "", "comma-separated JSON fields")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}

	hideMode, err := resolveListHideApplied(*hideActive, *hideApplied)
	if err != nil {
		return err
	}

	var statuses []model.Status
	if *statusStr != "" {
		for _, s := range strings.Split(*statusStr, ",") {
			s = strings.TrimSpace(s)
			if s != "" {
				statuses = append(statuses, model.Status(s))
			}
		}
	}
	rows, err := listJobs(st, store.ListJobsFilter{
		Statuses:    statuses,
		MinScore:    *minScore,
		HideApplied: hideMode,
		Sort:        store.SortScore,
		Dir:         store.DirDesc,
	}, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		if *fields != "" {
			want := strings.Split(*fields, ",")
			out := make([]map[string]any, len(rows))
			for i, r := range rows {
				b, _ := json.Marshal(r)
				var full map[string]any
				_ = json.Unmarshal(b, &full)
				m := make(map[string]any, len(want))
				for _, k := range want {
					k = strings.TrimSpace(k)
					if k == "url" {
						m["url"] = r.PrimaryURL
					} else {
						m[k] = full[k]
					}
				}
				out[i] = m
			}
			printJSON(out)
			return nil
		}
		for i := range rows {
			rows[i].Description = nil
		}
		printJSON(rows)
		return nil
	}
	printJobs(rows)
	return nil
}

func parseIDArgs(args []string) ([]int64, error) {
	ids := make([]int64, 0, len(args))
	for _, a := range args {
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid job id %q", a)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func printQueueList(st *store.Store, rows []model.JobRow) {
	if len(rows) == 0 {
		fmt.Println("(queue is empty)")
		return
	}
	for _, j := range rows {
		qTag := "   "
		if j.QueueRank != nil {
			qTag = fmt.Sprintf("Q%-2d", *j.QueueRank)
		}
		sc := "– "
		if j.Score != nil {
			sc = fmt.Sprintf("%2d", *j.Score)
		}
		sal := model.FormatSalary(j.SalaryMin, j.SalaryMax, j.SalaryCurrency, j.SalaryPeriod)
		url := j.PrimaryURL
		if app, err := st.GetApplication(j.ID); err == nil && app != nil {
			if app.ApplyURL != nil && *app.ApplyURL != "" {
				url = *app.ApplyURL
			}
			if app.SalaryAsk != nil && *app.SalaryAsk != "" {
				if sal != "" {
					sal += " | ask " + *app.SalaryAsk
				} else {
					sal = "ask " + *app.SalaryAsk
				}
			}
		}
		if sal != "" {
			sal = "  [" + sal + "]"
		}
		fmt.Printf("  %s #%d (%s) %s — %s%s\n      %s\n", qTag, j.ID, sc, j.Company, j.Title, sal, url)
	}
}

func cmdNext(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	n := fs.Int("n", 1, "number of upcoming jobs to show")
	includeDups := fs.Bool("include-duplicates", false, "include companies with an active applied/interviewing/offer job")
	hideApplied := fs.Bool("hide-applied", false, "also hide companies with any prior application (rejected/ghosted/withdrawn)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	hideMode, err := resolveQueueHideApplied(*includeDups, *hideApplied)
	if err != nil {
		return err
	}
	rows, err := st.ListNextQueueWithFilter(*n, hideMode)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		if *asJSON {
			if *n == 1 {
				fmt.Println("null")
			} else {
				fmt.Println("[]")
			}
			return nil
		}
		fmt.Println("No open shortlisted/queued jobs remaining.")
		return nil
	}
	if *n == 1 {
		d, err := st.GetJobDetail(rows[0].ID)
		if err != nil {
			return err
		}
		prior, _, _ := st.GetRelatedCompanyJobs(d.CompanyNorm, d.ID)
		if *asJSON {
			printJSON(map[string]any{
				"job":               d,
				"priorApplications": prior,
			})
			return nil
		}
		qLabel := ""
		if d.QueueRank != nil {
			qLabel = fmt.Sprintf(" [queue #%d]", *d.QueueRank)
		}
		scoreStr := "–"
		if d.Score != nil {
			scoreStr = strconv.Itoa(*d.Score)
		}
		loc, rem := "", ""
		if d.Location != nil {
			loc = *d.Location
		}
		if d.Remote != nil {
			rem = *d.Remote
		}
		url := d.PrimaryURL
		if d.Application != nil && d.Application.ApplyURL != nil && *d.Application.ApplyURL != "" {
			url = *d.Application.ApplyURL
		}
		fmt.Printf("NEXT%s: #%d %s — %s\n", qLabel, d.ID, d.Company, d.Title)
		fmt.Printf("location: %s (%s)  score: %s  status: %s\n", loc, rem, scoreStr, d.Status)
		if sal := model.FormatSalary(d.SalaryMin, d.SalaryMax, d.SalaryCurrency, d.SalaryPeriod); sal != "" {
			fmt.Printf("salary:   %s\n", sal)
		}
		fmt.Printf("url:      %s\n", url)
		if len(prior) > 0 {
			fmt.Printf("WARNING:  %d prior application(s) at %s:", len(prior), d.Company)
			for _, p := range prior {
				fmt.Printf(" #%d(%s)", p.ID, p.Status)
			}
			fmt.Println()
		}
		if d.Triage != nil && d.Triage.OneLiner != "" {
			fmt.Printf("triage:   %s\n", d.Triage.OneLiner)
		}
		if d.Application != nil {
			fmt.Println("\n--- Application Record ---")
			printApplicationRecord(d.Application)
		}
		return nil
	}

	if *asJSON {
		for i := range rows {
			rows[i].Description = nil
		}
		printJSON(rows)
		return nil
	}
	printQueueList(st, rows)
	return nil
}

func cmdQueue(st *store.Store, args []string) error {
	if len(args) == 0 {
		return cmdNext(st, []string{"-n", "20"})
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		fs := flag.NewFlagSet("queue list", flag.ContinueOnError)
		n := fs.Int("n", 20, "max jobs to show")
		includeDups := fs.Bool("include-duplicates", false, "include active duplicate companies")
		hideApplied := fs.Bool("hide-applied", false, "also hide companies with any prior application (rejected/ghosted/withdrawn)")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		hideMode, err := resolveQueueHideApplied(*includeDups, *hideApplied)
		if err != nil {
			return err
		}
		rows, err := st.ListNextQueueWithFilter(*n, hideMode)
		if err != nil {
			return err
		}
		if *asJSON {
			for i := range rows {
				rows[i].Description = nil
			}
			printJSON(rows)
			return nil
		}
		printQueueList(st, rows)
		return nil

	case "set":
		ids, err := parseIDArgs(rest)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return errors.New("usage: jobhunt queue set <id1> [id2 ...]")
		}
		n, err := st.SetQueue(ids)
		if err != nil {
			return err
		}
		fmt.Printf("queue set to %d job(s)\n", n)
		return nil

	case "add":
		fs := flag.NewFlagSet("queue add", flag.ContinueOnError)
		top := fs.Bool("top", false, "prepend to the front of the queue")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		ids, err := parseIDArgs(fs.Args())
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return errors.New("usage: jobhunt queue add [--top] <id1> [id2 ...]")
		}
		n, err := st.AddToQueue(ids, *top)
		if err != nil {
			return err
		}
		fmt.Printf("queue now has %d prioritized job(s)\n", n)
		return nil

	case "remove", "rm":
		ids, err := parseIDArgs(rest)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return errors.New("usage: jobhunt queue remove <id1> [id2 ...]")
		}
		if err := st.RemoveFromQueue(ids); err != nil {
			return err
		}
		fmt.Printf("removed %d job(s) from explicit queue\n", len(ids))
		return nil

	case "clear":
		if err := st.RemoveFromQueue(nil); err != nil {
			return err
		}
		fmt.Println("cleared explicit queue")
		return nil

	default:
		return fmt.Errorf("unknown queue subcommand %q (use list, set, add, remove, or clear)", sub)
	}
}

func cmdApply(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	cvPath := fs.String("cv", "", "path to CV PDF (default: applicant-profile cvPath or cv/cv-generic.pdf)")
	chromiumPath := fs.String("chromium", "", "path to Chromium/Chrome executable")
	useCDP := fs.Bool("cdp", false, "stage tabs into a dedicated Brave/Chromium window over CDP")
	cdpURL := fs.String("cdp-url", "", "CDP endpoint URL (default: JOBHUNT_CDP_URL or http://127.0.0.1:9222)")
	browserProfile := fs.String("browser-profile", "", "dedicated browser profile dir for CDP launch (default: JOBHUNT_BROWSER_PROFILE or ~/.config/jobhunt/brave-profile)")
	browserBin := fs.String("browser-bin", "", "browser binary for CDP launch (default: JOBHUNT_BROWSER_BIN or auto-detect Brave/Chromium)")
	answersFile := fs.String("answers-json", "", "optional extra answers JSON file keyed by job ID")
	installDriver := fs.Bool("install", false, "install Playwright Go protocol driver")
	fetchForm := fs.Bool("fetch-form", false, "fetch & save ATS form schema into DB and print fields without opening Chromium")
	hideApplied := fs.Bool("hide-applied", false, "when resolving 'next', also hide companies with any prior application (rejected/ghosted/withdrawn)")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}

	nextHideMode := store.HideAppliedActive
	if *hideApplied {
		nextHideMode = store.HideAppliedAny
	}

	var jobIDs []int64
	for _, a := range fs.Args() {
		if strings.EqualFold(a, "next") {
			rows, err := st.ListNextQueueWithFilter(1, nextHideMode)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return errors.New("no open jobs in queue")
			}
			jobIDs = append(jobIDs, rows[0].ID)
			continue
		}
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("invalid job id %q (pass numeric id or 'next')", a)
		}
		jobIDs = append(jobIDs, id)
	}
	if len(jobIDs) == 0 && !*installDriver {
		return errors.New("usage: jobhunt apply <id | next> [...] [--fetch-form] [--install] [--cv PATH]")
	}

	var extraAnswers map[int64]map[string]any
	if *answersFile != "" {
		raw, err := os.ReadFile(*answersFile)
		if err != nil {
			return err
		}
		var byStr map[string]map[string]any
		if err := json.Unmarshal(raw, &byStr); err != nil {
			return fmt.Errorf("parse %s: %w", *answersFile, err)
		}
		extraAnswers = make(map[int64]map[string]any, len(byStr))
		for k, v := range byStr {
			if id, err := strconv.ParseInt(k, 10, 64); err == nil && id > 0 {
				extraAnswers[id] = v
			}
		}
	}

	var prof config.ApplicantProfile
	if len(jobIDs) > 0 {
		var err error
		prof, err = config.LoadApplicantProfile(paths)
		if err != nil {
			return fmt.Errorf("%w (see config/applicant-profile.example.toml)", err)
		}
	}
	profileCfg, err := config.LoadProfileOptional(paths)
	if err != nil {
		return err
	}

	_, err = apply.Stage(ctx, st, paths, prof, apply.Options{
		JobIDs:         jobIDs,
		CVPath:         *cvPath,
		CVPrefix:       profileCfg.EffectiveCVPrefix(),
		ChromiumPath:   *chromiumPath,
		UseCDP:         *useCDP,
		CDPURL:         *cdpURL,
		BrowserProfile: *browserProfile,
		BrowserBin:     *browserBin,
		ExtraAnswers:   extraAnswers,
		InstallDriver:  *installDriver,
		FetchFormOnly:  *fetchForm,
		Out:            os.Stdout,
	})
	return err
}

func cmdInterviews(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("interviews", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	list, err := st.Interviews()
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(list)
		return nil
	}
	if len(list) == 0 {
		fmt.Println("No interviews found. Run jobhunt inbox --calendar-only to check existing invitations.")
	}
	for _, v := range list {
		t, err := time.Parse(time.RFC3339, v.Start)
		if err != nil {
			return err
		}
		review := ""
		if v.Review {
			review = " [review]"
		}
		fmt.Printf("%s  #%d %s — %s%s\n", t.Local().Format("Mon 02 Jan 2006 15:04 MST"), v.JobID, v.Company, v.Title, review)
	}
	return nil
}

func cmdShow(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: jobhunt show <id> [--json]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid job id %q", fs.Arg(0))
	}
	d, err := st.GetJobDetail(id)
	if err != nil {
		return err
	}
	if d == nil {
		return fmt.Errorf("no job #%d", id)
	}
	if *asJSON {
		printJSON(d)
		return nil
	}
	loc, rem := "", ""
	if d.Location != nil {
		loc = *d.Location
	}
	if d.Remote != nil {
		rem = *d.Remote
	}
	scoreStr := "–"
	if d.Score != nil {
		scoreStr = strconv.Itoa(*d.Score)
	}
	fmt.Printf("#%d %s — %s\n%s %s\n%s\nstatus: %s  score: %s\n\n",
		d.ID, d.Title, d.Company, loc, rem, d.PrimaryURL, d.Status, scoreStr)
	if d.Triage != nil {
		printJSON(d.Triage)
	}
	if d.Application != nil {
		fmt.Println("\n--- Application Record ---")
		printApplicationRecord(d.Application)
	}
	for i := len(d.Events) - 1; i >= 0; i-- {
		e := d.Events[i]
		ts := e.At
		if len(ts) > 16 {
			ts = ts[:16]
		}
		fmt.Printf("%s %s: %s\n", ts, e.Actor, e.Detail)
	}
	return nil
}

func cmdAdd(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	rawURL := fs.String("url", "", "posting URL (required)")
	company := fs.String("company", "", "company name (required)")
	title := fs.String("title", "", "job title (required)")
	location := fs.String("location", "", "location")
	remote := fs.String("remote", "", "remote | hybrid | onsite | unknown")
	status := fs.String("status", "shortlisted", "initial status")
	desc := fs.String("description", "", "job description")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	id, merged, err := st.CreateManualJob(store.CreateManualJobInput{
		URL:         *rawURL,
		Company:     *company,
		Title:       *title,
		Location:    *location,
		Remote:      *remote,
		Status:      model.Status(*status),
		Description: *desc,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(map[string]any{"id": id, "merged": merged})
		return nil
	}
	if merged {
		fmt.Printf("merged into existing job #%d\n", id)
	} else {
		fmt.Printf("added job #%d\n", id)
	}
	return nil
}

func cmdApplied(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("applied", flag.ContinueOnError)
	note := fs.String("note", "", "optional note")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: jobhunt applied <id> [<id> ...] [--note \"...\"]")
	}
	var ids []string
	for _, a := range fs.Args() {
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("invalid id %q", a)
		}
		if err := st.SetStatus(id, model.StatusApplied, "cli", *note); err != nil {
			return err
		}
		ids = append(ids, a)
	}
	fmt.Printf("marked applied: %s\n", strings.Join(ids, ", "))
	return nil
}

func cmdStatus(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	note := fs.String("note", "", "optional note")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: jobhunt status <id> <status> [--note \"...\"]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid id %q", fs.Arg(0))
	}
	status := model.Status(fs.Arg(1))
	if err := st.SetStatus(id, status, "cli", *note); err != nil {
		return err
	}
	fmt.Printf("#%d → %s\n", id, status)
	return nil
}

func cmdNote(st *store.Store, args []string) error {
	if len(args) < 2 {
		return errors.New("usage: jobhunt note <id> <text...>")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid id %q", args[0])
	}
	if err := st.AddJobNote(id, strings.Join(args[1:], " "), "cli"); err != nil {
		return err
	}
	fmt.Println("noted")
	return nil
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ", ") }
func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func readFileOrStdin(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
	}
	return os.ReadFile(path)
}

func printApplicationRecord(a *model.ApplicationRecord) {
	if a == nil {
		fmt.Println("(none)")
		return
	}
	if a.ApplyURL != nil {
		fmt.Printf("apply_url:   %s\n", *a.ApplyURL)
	}
	if a.ATSType != nil {
		fmt.Printf("ats_type:    %s\n", *a.ATSType)
	}
	if a.EmailAlias != nil {
		fmt.Printf("email_alias: %s\n", *a.EmailAlias)
	}
	if a.SalaryAsk != nil {
		fmt.Printf("salary_ask:  %s\n", *a.SalaryAsk)
	}
	if a.CVVariant != nil {
		fmt.Printf("cv_variant:  %s\n", *a.CVVariant)
	}
	if a.Notes != nil {
		fmt.Printf("notes:\n%s\n", *a.Notes)
	}
	if resolved, _ := model.ResolveApplicationAnswers(a.FormSchemaJSON, a.AnswersJSON); len(resolved) > 0 {
		fmt.Println("answers:")
		for _, item := range resolved {
			fmt.Printf("  - %s: %v\n", item.Question, item.Value)
		}
	}
	if a.CoverLetter != nil {
		fmt.Printf("cover_letter: (%d chars)\n", len([]rune(*a.CoverLetter)))
	}
}

func cmdApp(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: jobhunt app <show|set|prepare|cover-letter|list> ...")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "list":
		fs := flag.NewFlagSet("app list", flag.ContinueOnError)
		limit := fs.Int("limit", 200, "max rows")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		apps, err := st.ListApplications(*limit)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(apps)
			return nil
		}
		if len(apps) == 0 {
			fmt.Println("(none)")
			return nil
		}
		for _, a := range apps {
			sal := ""
			if a.SalaryAsk != nil {
				sal = *a.SalaryAsk
			}
			ats := ""
			if a.ATSType != nil {
				ats = *a.ATSType
			}
			resolved, _ := model.ResolveApplicationAnswers(a.FormSchemaJSON, a.AnswersJSON)
			fmt.Printf("  #%d  ats=%-10s  answers=%d  salary=%q  updated=%s\n", a.JobID, ats, len(resolved), sal, a.UpdatedAt[:min(16, len(a.UpdatedAt))])
		}
		return nil

	case "show":
		fs := flag.NewFlagSet("app show", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: jobhunt app show <id> [--json]")
		}
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("invalid job id %q", fs.Arg(0))
		}
		a, err := st.GetApplication(id)
		if err != nil {
			return err
		}
		if a == nil {
			return fmt.Errorf("no application record for job #%d", id)
		}
		if *asJSON {
			printJSON(a)
			return nil
		}
		printApplicationRecord(a)
		return nil

	case "set":
		fs := flag.NewFlagSet("app set", flag.ContinueOnError)
		applyURL := fs.String("apply-url", "", "direct employer application URL")
		atsType := fs.String("ats", "", "ATS type (ashby, greenhouse, lever, recruitee, teamtailor, workable, direct)")
		emailAlias := fs.String("email", "", "per-company email alias used")
		salaryAsk := fs.String("salary", "", "prepared or submitted compensation ask")
		cvVariant := fs.String("cv", "", "CV file or variant used")
		coverLetter := fs.String("cover-letter", "", "cover letter text")
		coverLetterFile := fs.String("cover-letter-file", "", "read cover letter from file or '-'")
		notes := fs.String("notes", "", "prep or submission notes")
		answersFile := fs.String("answers-json", "", "merge answers JSON object from file or '-'")
		replaceAnswers := fs.Bool("replace-answers", false, "replace existing answers instead of merging")
		schemaFile := fs.String("schema-json", "", "store form schema JSON from file or '-'")
		var answerPairs stringListFlag
		fs.Var(&answerPairs, "answer", "set a single answer as key=value (repeatable)")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: jobhunt app set <id> [flags]")
		}
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("invalid job id %q", fs.Arg(0))
		}
		setFlags := make(map[string]bool)
		fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

		var patch store.ApplicationPatch
		if setFlags["apply-url"] {
			patch.ApplyURL = applyURL
		}
		if setFlags["ats"] {
			patch.ATSType = atsType
		}
		if setFlags["email"] {
			patch.EmailAlias = emailAlias
		}
		if setFlags["salary"] {
			patch.SalaryAsk = salaryAsk
		}
		if setFlags["cv"] {
			patch.CVVariant = cvVariant
		}
		if setFlags["notes"] {
			patch.Notes = notes
		}
		if setFlags["cover-letter"] {
			patch.CoverLetter = coverLetter
		}
		if setFlags["cover-letter-file"] {
			b, err := readFileOrStdin(*coverLetterFile)
			if err != nil {
				return err
			}
			s := string(b)
			patch.CoverLetter = &s
		}
		if setFlags["schema-json"] {
			b, err := readFileOrStdin(*schemaFile)
			if err != nil {
				return err
			}
			var tmp any
			if err := json.Unmarshal(b, &tmp); err != nil {
				return fmt.Errorf("invalid schema JSON: %w", err)
			}
			s := strings.TrimSpace(string(b))
			patch.FormSchemaJSON = &s
		}
		if setFlags["answers-json"] || len(answerPairs) > 0 {
			ans := make(map[string]any)
			if setFlags["answers-json"] {
				b, err := readFileOrStdin(*answersFile)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(b, &ans); err != nil {
					return fmt.Errorf("invalid answers JSON object: %w", err)
				}
			}
			for _, pair := range answerPairs {
				eq := strings.IndexByte(pair, '=')
				if eq <= 0 {
					return fmt.Errorf("invalid --answer %q (expected key=value)", pair)
				}
				k := strings.TrimSpace(pair[:eq])
				v := pair[eq+1:]
				if v == "true" {
					ans[k] = true
				} else if v == "false" {
					ans[k] = false
				} else {
					ans[k] = v
				}
			}
			patch.Answers = ans
			patch.ReplaceAnswers = *replaceAnswers
		}

		rec, err := st.UpsertApplication(id, patch)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(rec)
			return nil
		}
		fmt.Printf("saved application record for #%d\n", id)
		return nil

	case "prepare":
		fs := flag.NewFlagSet("app prepare", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON")
		essaysFlag := fs.Bool("essays", false, "draft open-ended essay answers using the [essay] strong model and career dossiers")
		coverLetterFlag := fs.Bool("cover-letter", false, "draft a tailored cover letter using the [essay] strong model and career dossiers")
		modeFlag := fs.String("mode", "", "preparation mode: factual (default), essays, cover_letter, or full")
		hideApplied := fs.Bool("hide-applied", false, "when resolving 'next', also hide companies with any prior application (rejected/ghosted/withdrawn)")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: jobhunt app prepare [--essays | --cover-letter | --mode factual|essays|cover_letter|full] [--hide-applied] <id | next> [...] [--json]")
		}
		modeFlagsCount := 0
		if *essaysFlag {
			modeFlagsCount++
		}
		if *coverLetterFlag {
			modeFlagsCount++
		}
		if strings.TrimSpace(*modeFlag) != "" {
			modeFlagsCount++
		}
		if modeFlagsCount > 1 {
			return errors.New("cannot combine --essays, --cover-letter, and --mode")
		}
		rawMode := *modeFlag
		if *essaysFlag {
			rawMode = prepare.ModeEssays
		} else if *coverLetterFlag {
			rawMode = prepare.ModeCoverLetter
		}
		mode, err := prepare.NormalizeMode(rawMode)
		if err != nil {
			return err
		}
		nextHideMode := store.HideAppliedActive
		if *hideApplied {
			nextHideMode = store.HideAppliedAny
		}
		ids := make([]int64, 0, fs.NArg())
		for _, raw := range fs.Args() {
			if strings.EqualFold(strings.TrimSpace(raw), "next") {
				rows, err := st.ListNextQueueWithFilter(1, nextHideMode)
				if err != nil {
					return err
				}
				if len(rows) == 0 {
					return errors.New("no eligible job in queue for 'next'")
				}
				ids = append(ids, rows[0].ID)
				continue
			}
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id <= 0 {
				return fmt.Errorf("invalid job id %q", raw)
			}
			ids = append(ids, id)
		}

		svc := &prepare.Service{Store: st, Paths: paths}
		results := make([]*prepare.PrepareResult, 0, len(ids))
		for i, id := range ids {
			if !*asJSON {
				fmt.Fprintf(os.Stderr, "[%d/%d] Preparing job #%d (mode=%s)...\n", i+1, len(ids), id, mode)
			}
			res, err := svc.PrepareJobWithOptions(ctx, id, prepare.PrepareOptions{Mode: mode})
			if err != nil {
				return fmt.Errorf("prepare job #%d: %w", id, err)
			}
			results = append(results, res)
			if !*asJSON {
				if res.Closed {
					fmt.Printf("#%d %s — %s: CLOSED (%s)\n", res.JobID, res.Company, res.Title, res.ClosedReason)
				} else {
					fmt.Printf("#%d %s — %s (%s, mode=%s, model=%s): %d answer(s), ask=%q, alias=%s, manual=%d\n",
						res.JobID, res.Company, res.Title, res.ATSType, res.Mode, res.Model, res.AnswerCount, res.SalaryAsk, res.EmailAlias, len(res.ManualFields))
					if res.NoAIAttestation {
						fmt.Println("  ! strict no-AI attestation detected — essay/cover letter drafting skipped for manual writing")
					}
					if res.CoverLetterPDFPath != "" {
						fmt.Printf("  cover_letter_pdf: %s\n", res.CoverLetterPDFPath)
					}
					for _, mf := range res.ManualFields {
						label := mf.Title
						if label == "" {
							label = mf.Path
						}
						fmt.Printf("  - manual: %s (%s)\n", label, mf.Reason)
					}
				}
			}
		}
		if *asJSON {
			if len(results) == 1 {
				printJSON(results[0])
			} else {
				printJSON(results)
			}
		}
		return nil

	case "cover-letter":
		fs := flag.NewFlagSet("app cover-letter", flag.ContinueOnError)
		printPath := fs.Bool("print-path", false, "print only the absolute PDF path")
		asJSON := fs.Bool("json", false, "output JSON")
		recipient := fs.String("recipient", "", "optional recipient address block")
		if err := parseFlexibleFlags(fs, rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: jobhunt app cover-letter <id> [--print-path] [--json]")
		}
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("invalid job id %q", fs.Arg(0))
		}
		detail, err := st.GetJobDetail(id)
		if err != nil {
			return err
		}
		if detail == nil {
			return fmt.Errorf("no job #%d", id)
		}
		prof, err := config.LoadApplicantProfileOptional(paths)
		if err != nil {
			return err
		}
		var coverLetter string
		emailAlias := apply.CompanyEmail(detail.Company, prof)
		if detail.Application != nil {
			if detail.Application.CoverLetter != nil {
				coverLetter = *detail.Application.CoverLetter
			}
			if detail.Application.EmailAlias != nil && strings.TrimSpace(*detail.Application.EmailAlias) != "" {
				emailAlias = strings.TrimSpace(*detail.Application.EmailAlias)
			}
		}
		absPath, filename, source, err := apply.MaterializeCoverLetterPDF(paths, prof, apply.CoverLetterPDFRequest{
			CoverLetter: coverLetter,
			Title:       detail.Title,
			Company:     detail.Company,
			EmailAlias:  emailAlias,
			Recipient:   *recipient,
		})
		if err != nil {
			return err
		}
		if *printPath {
			fmt.Println(absPath)
			return nil
		}
		if *asJSON {
			printJSON(map[string]any{
				"jobId":    id,
				"path":     absPath,
				"filename": filename,
				"source":   source,
			})
			return nil
		}
		fmt.Printf("path:     %s\nfilename: %s\nsource:   %s\n", absPath, filename, source)
		return nil

	default:
		return fmt.Errorf("unknown app subcommand %q (use show, set, prepare, cover-letter, or list)", sub)
	}
}

func cmdStats(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	_ = fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	counts, err := st.StatusCounts()
	if err != nil {
		return err
	}
	printJSON(counts)
	return nil
}

func cmdInbox(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	if len(args) > 0 && args[0] == "list" {
		fs := flag.NewFlagSet("inbox list", flag.ContinueOnError)
		state := fs.String("state", "open", "open | handled | all")
		limit := fs.Int("limit", 200, "max items")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, args[1:]); err != nil {
			return err
		}
		items, err := st.ListInboxItems(*state, *limit)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(items)
			return nil
		}
		if len(items) == 0 {
			fmt.Println("(none)")
			return nil
		}
		for _, it := range items {
			d := it.ReceivedAt
			if len(d) >= 10 {
				d = d[:10]
			}
			encTag := ""
			if it.HasEmail {
				encTag = " [email]"
			}
			fmt.Printf("  [%d] #%d %s — %s: %s (%s) %s [%s]%s  %q\n",
				it.ID, it.JobID, it.Company, it.Title, it.Label, it.Confidence, d, it.ActionState, encTag, it.Evidence)
		}
		return nil
	}
	if len(args) > 0 && args[0] == "export" {
		fs := flag.NewFlagSet("inbox export", flag.ContinueOnError)
		state := fs.String("state", "open", "open | handled | all")
		limit := fs.Int("limit", 50, "max alias-matched emails")
		asJSON := fs.Bool("json", false, "print alias-verified emails directly as JSON (no temp file)")
		if err := parseFlexibleFlags(fs, args[1:]); err != nil {
			return err
		}
		cfg, err := config.LoadInbox(paths)
		if err != nil {
			return err
		}
		cipher, err := mailcrypto.FromSecrets()
		if err != nil {
			return err
		}
		exp, err := inbox.ExportAgentReview(st, cipher, cfg, *state, *limit)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(exp)
			return nil
		}
		if exp.Count == 0 {
			fmt.Println("No job-alias emails to review.")
			return nil
		}
		if err := inbox.WriteAgentReviewBatch(paths, exp); err != nil {
			return err
		}
		fmt.Printf("Wrote %d job-alias email(s) to %s (chmod 600)\nClassify them, write %s, then: jobhunt inbox import %s\n",
			exp.Count, exp.File, exp.ResultsFile, exp.ResultsFile)
		return nil
	}
	if len(args) > 0 && args[0] == "import" {
		fs := flag.NewFlagSet("inbox import", flag.ContinueOnError)
		dryRun := fs.Bool("dry-run", false, "preview changes without writing DB")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: jobhunt inbox import <results.json | -> [--dry-run] [--json]")
		}
		src := fs.Arg(0)
		var raw []byte
		var err error
		if src == "-" {
			raw, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
		} else {
			raw, err = os.ReadFile(src)
		}
		if err != nil {
			return err
		}
		res, err := inbox.ImportAgentReview(st, raw, *dryRun)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(res)
			return nil
		}
		dryNote := ""
		if *dryRun {
			dryNote = " (dry run)"
		}
		fmt.Printf("imported %d inbox verdict(s): %d updated%s\n", res.Imported, res.Updated, dryNote)
		for _, e := range res.Errors {
			fmt.Fprintf(os.Stderr, "  ! %s\n", e)
		}
		return nil
	}
	if len(args) > 0 && args[0] == "reclassify" {
		fs := flag.NewFlagSet("inbox reclassify", flag.ContinueOnError)
		dryRun := fs.Bool("dry-run", false, "preview changes without writing DB")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := parseFlexibleFlags(fs, args[1:]); err != nil {
			return err
		}
		cipher, err := mailcrypto.FromSecrets()
		if err != nil {
			return err
		}
		res, err := inbox.ReclassifyStored(st, cipher, *dryRun)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(res)
			return nil
		}
		dryNote := ""
		if *dryRun {
			dryNote = " (dry run)"
		}
		fmt.Printf("reclassified %d stored email(s): %d updated%s\n", res.Checked, res.Updated, dryNote)
		return nil
	}

	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	since := fs.Int("since", 60, "lookback days")
	dryRun := fs.Bool("dry-run", false, "do not mutate DB or archive mail")
	calendarOnly := fs.Bool("calendar-only", false, "rescan matched mail for interviews only, without classifying or archiving")
	backfill := fs.Bool("backfill", false, "re-fetch and re-encrypt already-seen matched emails")
	reclassify := fs.Bool("reclassify", false, "re-fetch and re-classify already-seen unarchived emails with current rules/LLM and archive newly confirmed ones")
	archiveFlag := fs.Bool("archive", false, "archive matched confirmations and rejections out of INBOX")
	noArchiveFlag := fs.Bool("no-archive", false, "disable archiving (strictly read-only)")
	archiveMailbox := fs.String("archive-mailbox", "", "destination mailbox for archived mail (default: Archive)")
	llmVerify := fs.Bool("llm-verify", false, "verify ambiguous matched emails with LLM")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	cfg, err := config.LoadInbox(paths)
	if err != nil {
		return err
	}
	if *archiveFlag {
		cfg.ArchiveHandled = true
	}
	if *noArchiveFlag {
		cfg.ArchiveHandled = false
	}
	if *archiveMailbox != "" {
		cfg.ArchiveMailbox = *archiveMailbox
	}
	var llmCfg *config.LLMConfig
	if *llmVerify || strings.EqualFold(strings.TrimSpace(cfg.TriageMode), "llm") {
		l, err := config.LoadLLM(paths)
		if err != nil {
			return err
		}
		if strings.EqualFold(strings.TrimSpace(l.Provider), "agent") {
			cfg.TriageMode = "agent"
		} else {
			llmCfg = &l
		}
	}
	res, err := inbox.Scan(ctx, st, inbox.ScanOptions{
		InboxConfig:  cfg,
		SinceDays:    *since,
		DryRun:       *dryRun,
		CalendarOnly: *calendarOnly,
		Backfill:     *backfill,
		Reclassify:   *reclassify,
		LLM:          llmCfg,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		return nil
	}
	if *calendarOnly {
		fmt.Printf("Checked %d messages, found %d calendar entries including updates and cancellations.\n", res.Scanned, res.Related)
		return nil
	}
	hdrs := "From only"
	if res.AliasMatching {
		hdrs = "From/To routing headers only"
	}
	dryNote := ""
	if *dryRun {
		dryNote = " (dry run: DB and mailbox unchanged)"
	}
	archNote := ""
	if res.Archived > 0 {
		archNote = fmt.Sprintf(", %d archived", res.Archived)
	}
	actNote := ""
	if res.Actionable > 0 {
		actNote = fmt.Sprintf(", %d actionable", res.Actionable)
	}
	bfNote := ""
	if res.Backfilled > 0 {
		bfNote = fmt.Sprintf(", %d backfilled (encrypted)", res.Backfilled)
	}
	rcNote := ""
	if res.Reclassified > 0 {
		rcNote = fmt.Sprintf(", %d reclassified", res.Reclassified)
	}
	fmt.Printf("scanned %d message headers (%s, via %s), %d related to your applications%s%s%s%s%s\n",
		res.Scanned, hdrs, res.Provider, res.Related, rcNote, actNote, archNote, bfNote, dryNote)
	if res.PendingAgentReview > 0 {
		fmt.Printf("  %d non-confirmation alias email(s) queued for agent triage — run: jobhunt inbox export\n", res.PendingAgentReview)
	}
	for _, m := range res.Matches {
		d := m.ReceivedAt
		if len(d) >= 10 {
			d = d[:10]
		}
		tag := ""
		if m.Archived {
			tag = " [archived]"
		} else if m.Actionable {
			tag = " [actionable]"
		}
		fmt.Printf("  #%d %s — %s: %s (%s) %s%s  %q\n", m.JobID, m.Company, m.Title, m.Label, m.Confidence, d, tag, m.Evidence)
	}
	return nil
}

func cmdSync(ctx context.Context, st *store.Store, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	doPull := fs.Bool("pull", false, "pull remote changes only")
	doPush := fs.Bool("push", false, "push local changes only")
	statsOnly := fs.Bool("stats", false, "print local sync stats without network I/O")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if !st.SyncCapable() {
		return errors.New("sync requires a Turso-backed store (set TURSO_DATABASE_URL and TURSO_AUTH_TOKEN, and unset JOBHUNT_DB)")
	}
	var res store.SyncResult
	var err error
	if *statsOnly {
		res, err = st.SyncStats(ctx)
	} else {
		pull, push := *doPull, *doPush
		if !pull && !push {
			pull, push = true, true
		}
		res, err = st.Sync(ctx, pull, push)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		return nil
	}
	fmt.Printf("sync (%s): pulled=%v pushed=%v pending_ops=%d wal=%dB\n",
		res.LocalPath, res.Pulled, res.Pushed, res.PendingOps, res.MainWalBytes)
	return nil
}

func cmdCRM(ctx context.Context, st *store.Store, paths config.Paths, args []string) error {
	defaultCDP := apply.ResolveCDPConfig("", "", "")
	fs := flag.NewFlagSet("crm", flag.ContinueOnError)
	host := fs.String("host", "127.0.0.1", "bind host")
	port := fs.Int("port", 4321, "bind port")
	riverDB := fs.String("river-db", paths.RiverDBPath, "path to local-only SQLite database for River background jobs")
	syncInterval := fs.Duration("sync-interval", 30*time.Second, "background Turso sync interval (0 to disable)")
	cdpURL := fs.String("cdp-url", defaultCDP.CDPURL, "CDP endpoint URL for 1-click Apply in Brave")
	browserProfile := fs.String("browser-profile", defaultCDP.ProfileDir, "dedicated browser profile dir for Brave CDP auto-launch")
	browserBin := fs.String("browser-bin", defaultCDP.BrowserBin, "browser binary for CDP auto-launch (default: auto-detect Brave/Chromium)")
	logLevel := fs.String("log-level", os.Getenv("LOG_LEVEL"), "log level (debug|info|warn|error)")
	logFormat := fs.String("log-format", os.Getenv("LOG_FORMAT"), "log format (text|json)")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	logger := newLogger(*logLevel, *logFormat)
	slog.SetDefault(logger)

	distFS, err := web.Dist()
	if err != nil {
		return fmt.Errorf("embedded web UI: %w", err)
	}
	prof, err := config.LoadProfileOptional(paths)
	if err != nil {
		return err
	}
	mailCipher, err := mailcrypto.FromSecrets()
	if err != nil {
		return fmt.Errorf("mail encryption key: %w", err)
	}
	if mailCipher == nil {
		if _, statErr := os.Stat(filepath.Join(paths.ConfigDir, "inbox.toml")); statErr == nil {
			inboxCfg, loadErr := config.LoadInbox(paths)
			if loadErr != nil {
				return loadErr
			}
			if inboxCfg.StoreEmails == nil || *inboxCfg.StoreEmails {
				return fmt.Errorf("mail encryption key: %w (set JOBHUNT_SECRET_KEY_BASE in mise.toml/env, or explicitly set storeEmails = false in config/inbox.toml)", mailcrypto.ErrNoKey)
			}
		}
	}
	riverDBPath := strings.TrimSpace(*riverDB)
	if riverDBPath == "" {
		riverDBPath = paths.RiverDBPath
	}
	prepSvc := &prepare.Service{
		Store: st,
		Paths: paths,
	}
	prepQueue, err := prepare.NewQueue(ctx, prepSvc, prepare.QueueOptions{
		RiverDBPath: riverDBPath,
		MaxWorkers:  2,
		Logger:      logger,
	})
	if err != nil {
		return fmt.Errorf("init river prepare queue: %w", err)
	}
	if err := prepQueue.Start(ctx); err != nil {
		_ = prepQueue.Stop(context.Background())
		return fmt.Errorf("start river prepare queue: %w", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if stopErr := prepQueue.Stop(stopCtx); stopErr != nil {
			logger.Error("river queue shutdown error", slog.Any("err", stopErr))
		}
	}()
	if st.SyncCapable() && *syncInterval > 0 {
		waitSync := st.StartBackgroundSync(ctx, *syncInterval, logger)
		defer waitSync()
	}
	var sockPath string
	if st.SyncCapable() {
		sockPath = store.ResolveSocketPath(paths.DBPath)
		closeSock, sockErr := st.ServeUnixSocket(sockPath)
		if sockErr != nil {
			logger.Warn("could not start local Unix socket for CLI sharing", slog.String("socket", sockPath), slog.Any("err", sockErr))
			sockPath = ""
		} else {
			defer closeSock()
		}
	}
	addr := net.JoinHostPort(*host, strconv.Itoa(*port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	cdpCfg := apply.ResolveCDPConfig(*cdpURL, *browserProfile, *browserBin)
	applier := apply.NewCDPApplier(st, paths, cdpCfg, prof.EffectiveCVPrefix(), logger)
	defer func() {
		if closeErr := applier.Close(); closeErr != nil {
			logger.Warn("applier shutdown error", slog.Any("err", closeErr))
		}
	}()

	actualPort := ln.Addr().(*net.TCPAddr).Port
	srv := server.New(st, server.Options{
		Host:         *host,
		Port:         actualPort,
		CVNamePrefix: prof.EffectiveCVPrefix(),
		Version:      version,
		Paths:        paths,
		StaticFS:     distFS,
		Logger:       logger,
		MailCipher:   mailCipher,
		PrepQueue:    prepQueue,
		Applier:      applier,
	})

	logger.Info("starting jobhunt CRM",
		slog.String("url", fmt.Sprintf("http://%s:%d", *host, actualPort)),
		slog.String("backend", string(st.Backend)),
		slog.Bool("turso_sync", st.SyncCapable()),
		slog.String("river_db", riverDBPath),
		slog.String("cdp_url", cdpCfg.CDPURL),
		slog.String("browser_profile", cdpCfg.ProfileDir),
		slog.String("unix_socket", sockPath),
		slog.String("version", version),
	)

	sc := echo.StartConfig{
		Listener:        ln,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: 5 * time.Second,
		BeforeServeFunc: func(s *http.Server) error {
			s.ReadHeaderTimeout = 10 * time.Second
			return nil
		},
		OnShutdownError: func(err error) {
			logger.Error("graceful shutdown error", slog.Any("err", err))
		},
	}
	if err := sc.Start(ctx, srv.Echo()); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	logger.Info("jobhunt CRM stopped")
	return nil
}

func printJobs(rows []model.JobRow) {
	if len(rows) == 0 {
		fmt.Println("(none)")
		return
	}
	for _, j := range rows {
		scoreStr := "–"
		if j.Score != nil {
			scoreStr = strconv.Itoa(*j.Score)
		}
		loc := ""
		if j.Location != nil && *j.Location != "" {
			loc = "  [" + *j.Location + "]"
		}
		fmt.Printf("#%-5d %3s  %-12s %s — %s%s\n", j.ID, scoreStr, j.Status, j.Company, j.Title, loc)
	}
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// parseFlexibleFlags lets flags appear before OR after positional arguments (like Node's parseArgs).
func parseFlexibleFlags(fs *flag.FlagSet, args []string) error {
	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flags = append(flags, args[i])
						}
					}
				}
			}
		} else {
			positionals = append(positionals, a)
		}
	}
	reordered := append(flags, positionals...)
	return fs.Parse(reordered)
}
