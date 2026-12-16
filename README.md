# jobhunt

A single-binary, local-first **reverse ATS** written in Go with an embedded React web UI and an interactive Bubble Tea setup wizard.

`jobhunt` is the open-source engine — your personal job search lives in its own private Git repository (configs, prompts, CV sources, and AI agent instructions). `jobhunt` **does not** auto-apply. It scrapes the job boards you track, deduplicates and prefilters postings with deterministic rules, scores them with your LLM or coding agent (`agy`, `claude`, `codex`), tracks your application queue and prepared answers in SQLite/Turso, optionally prefills ATS forms in a visible Chromium window (`jobhunt apply`, never clicking Submit), and runs a privacy-gated inbox scan (Fastmail JMAP or IMAP) with optional encrypted email storage.

## Engine vs. Personal Workspace

Keep the `jobhunt` binary separate from your private job-search records:

```
jobhunt (this repo / compiled binary on PATH)
  └── Engine: scraper, dedup, prefilter, triage, CRM SPA, Playwright prefill, inbox scanner

my-job-search/ (your private Git repo, created by the setup wizard)
  ├── AGENTS.md / CLAUDE.md       # agent workflow & guardrails (agy / claude / codex)
  ├── .claude/settings.json       # denies secret-file reads in Claude Code
  ├── .agents/rules/jobhunt.md    # Antigravity workspace rules
  ├── mise.toml                   # task runner (`mise run crm|next|scrape|inbox|doctor`)
  ├── .gitignore                  # keeps data/, applicant-profile.toml, PDFs, *.env out of Git
  ├── config/
  │   ├── profile.toml            # target roles, hard rules, salary floor, triage rubric
  │   ├── llm.toml                # `agent` (no API key), Anthropic, OpenAI/Ollama, or command
  │   ├── inbox.toml              # Fastmail JMAP / IMAP + per-company email alias matching
  │   └── applicant-profile.toml  # gitignored personal facts for `jobhunt apply`
  ├── prompts/triage.md
  ├── cv/                         # canonical CV source (Typst/LaTeX/Markdown); PDFs gitignored
  └── data/                       # gitignored SQLite DB / Turso replica / Unix socket

OS keyring (service "jobhunt")    # credentials & encryption key (`jobhunt secrets set|generate-key`)
                                  # or inject via `mise` age-encrypted environment variables
```

## Highlights

- **Single self-contained binary** for Linux (`amd64`/`arm64`), macOS (`amd64`/`arm64`), and Windows (`amd64`) — `CGO_ENABLED=0`, pure-Go SQLite (`modernc.org/sqlite`), embedded React/Vite SPA (`//go:embed`), and pure-Go Turso sync (`tursogo`).
- **Interactive Bubble Tea setup wizard** — running `jobhunt` for the first time in an empty folder (or `jobhunt init`) walks you through workspace creation, `git init`, choosing your coding agent harness (`agy`, `claude`, `codex`), profile basics, `mise.toml`, and a `jobhunt doctor` toolchain check.
- **Local-first SQLite or Turso Cloud sync** — uses local WAL SQLite (`data/jobhunt.db`) out of the box, or a local `tursogo` replica (`data/turso-sync.db`) with background pull/push in `jobhunt crm` and instant CLI sharing over a `0600` Unix domain socket (`data/jobhunt.sock`, ~12ms offline).
- **Native Go job board scraping** — reads the public APIs of Greenhouse, Lever, Ashby, Recruitee, SmartRecruiters, and Workable, plus careers pages with `schema.org/JobPosting` JSON-LD (`jobhunt detect-ats`, `jobhunt sources`, `jobhunt scrape`).
- **DB-backed queue & application records** — `jobhunt next`, `jobhunt queue`, and `jobhunt app` keep queue priority, direct ATS URLs, email aliases, salary asks, form schemas, and drafted answers in SQLite/Turso rather than markdown notes.
- **Assisted Playwright form prefill (`jobhunt apply`)** — inspects ATS form schemas (`--fetch-form`) and launches a visible Chromium window to prefill Ashby, Greenhouse, Recruitee, Lever, and Teamtailor forms from the DB + `config/applicant-profile.toml`. Never submits, touches CAPTCHAs, or auto-checks consent/legal fields.
- **Privacy-gated inbox scan & encrypted email storage** — 3-stage JMAP/IMAP scanner checking routing headers first, classifying locally with EN/NL rules, optionally archiving handled confirmations and rejections out of INBOX, and compressing + encrypting matched emails at rest using per-row keys derived via BLAKE3 from `JOBHUNT_SECRET_KEY_BASE` with ChaCha20-Poly1305 AEAD (decrypted on demand in the local CRM UI). Alias-only agent review (`inbox export` / `inbox import`) never exports personal/non-alias mail.

```
  jobhunt scrape / detect-ats / JSONL / stdin / manual add
                       │
                       ▼
           jobhunt ingest (dedup) ──► SQLite / Turso replica (tursogo)
                       │                     ▲
                       ▼                     │ (0600 Unix socket when CRM runs)
         prefilter (rules) ──► triage (agent / LLM) ──► queue (`jobhunt next`)
                                                             │
                                                             ▼
               you ◄── embedded CRM (:4321) ◄── `jobhunt apply` (prefill only)
                │                                            ▲
                └─► review & submit manually ─► `jobhunt applied <id>`
                                                `jobhunt inbox` (JMAP/IMAP)
```

## Quick start

```sh
# 1. Create a new private job-search repository with the interactive wizard
mkdir my-job-search && cd my-job-search
jobhunt                      # first run launches the Bubble Tea wizard (or: jobhunt init)

#    …or run non-interactively with flags:
jobhunt init --yes --dir ./my-job-search --harness agy,claude,codex

# 2. Verify git, mise, Playwright/Chromium, harness CLIs, configs, and secrets
jobhunt doctor

# 3. Optional: install Playwright driver + Chromium for `jobhunt apply`
jobhunt apply --install

# 4. Discover and scrape company job boards
jobhunt detect-ats https://example.com/careers --add
jobhunt scrape

# 5. Run the pipeline, open the CRM, and start applying
jobhunt run                  # ingest → prefilter → triage → shortlist
jobhunt crm                  # http://127.0.0.1:4321 (+ Unix socket for CLI sharing)
jobhunt next                 # show the next queued role
jobhunt apply next           # prefill ATS form in visible Chromium for manual review
```

### Upgrading from JSONC

Configs used to be `config/*.jsonc` and are now `config/*.toml`; `jobhunt` stops with an error if it finds only the old file. To convert one, keep the key names, write `"key": value` as `key = value` and `//` as `#`, and turn nested objects into `[sections]` (`"salary": { … }` becomes `[salary]`). Top-level settings must come before the first `[section]`. Unknown or misplaced settings are reported as errors.

## Commands

### Setup & Pipeline
- `jobhunt init [dir] [--yes] [--harness agy,claude,codex] [--storage sqlite|turso] [--no-git] [--no-mise]` — launches the Bubble Tea setup wizard on a TTY (or scaffolds non-interactively with `--yes`) to create a separate personal job-search Git repository.
- `jobhunt doctor [--json]` — checks Git, `mise`, Playwright/Chromium, harness CLIs (`agy`/`claude`/`codex`), TOML config validity, OS keyring availability, and configured secret sources (without ever printing secret values).
- `jobhunt secrets [status|list] [--json]` — lists known & configured secret keys and their source (`env`, `keyring`, `unset`), never values.
- `jobhunt secrets set <KEY>` — prompts securely without echo on a TTY (or reads a single line from stdin) and stores the secret in your OS keyring (Linux Secret Service / GNOME Keyring / KWallet, macOS Keychain, Windows Credential Manager via `zalando/go-keyring`).
- `jobhunt secrets delete <KEY>` (alias `unset`) — removes a secret from your OS keyring.
- `jobhunt secrets generate-key [--force]` (alias `init-key`) — generates a random 32-byte base64url `JOBHUNT_SECRET_KEY_BASE` directly into your OS keyring without printing it.
- `jobhunt run [--limit N] [--no-mark]` — runs `ingest → prefilter → triage → shortlist`.
- `jobhunt scrape [--source S] [--no-ingest]` — collects postings into `data/raw/*.jsonl` and ingests them. `S` is `all` (default), `ats`, `careers`, or one source type such as `greenhouse`.
- `jobhunt sources [list|add|import|enable|disable|remove]` — manages scraped boards in the tracker DB (`ashby`, `careers-page`, `greenhouse`, `lever`, `recruitee`, `smartrecruiters`, `workable`).
- `jobhunt detect-ats <careers-url> [--add] [--company C]` — detects which ATS a company uses.
- `jobhunt ingest [file.jsonl | - ...]` — validates, normalizes, and deduplicates JSONL postings.
- `jobhunt dedup` — re-runs fuzzy duplicate merging across the full database.
- `jobhunt prefilter [--all]` — applies deterministic hard rules from `config/profile.toml`.
- `jobhunt triage [--limit N]` / `triage export` / `triage import <results.json>` — scores passing postings using `agent`, `anthropic`, `openai` (including Ollama/LM Studio/OpenRouter), or `command`.
- `jobhunt shortlist [--n N] [--no-mark]` — promotes and lists the top N scored roles in the database.

### Queue, Applications, CRM & Web UI
- `jobhunt crm [--host 127.0.0.1] [--port 4321] [--sync-interval 30s]` (alias `jobhunt serve`) — starts the embedded React web app (Actionable Dashboard, Workbench, Kanban Pipeline, encrypted email viewer, Application Record view), runs background Turso sync, and serves `data/jobhunt.sock` (`0600`) so concurrent CLI commands share the open DB in ~12ms.
- `jobhunt sync [--pull] [--push] [--stats] [--json]` — pulls/pushes the local Turso sync replica (`data/turso-sync.db`).
- `jobhunt next [-n N] [--include-duplicates] [--json]` — shows the next job(s) to apply to (`queue_rank` first, then shortlisted by score, skipping companies with active applications).
- `jobhunt queue [list | set <ids...> | add [--top] <ids...> | remove <ids...> | clear]` — manages explicit queue order in the DB.
- `jobhunt app show <id>` / `app set <id> ...` / `app list` — stores per-job direct ATS URLs, email aliases, salary asks, CV variants, form schemas, drafted answers, cover letters, and notes in SQLite/Turso.
- `jobhunt apply [<id | next> ...] [--fetch-form] [--install] [--cv PATH] [--chromium PATH]` — fetches ATS form schemas or launches visible Chromium via Playwright to prefill forms (never clicks Submit).
- `jobhunt list`, `show`, `add`, `applied`, `status`, `note`, `stats` — core tracker operations.

### Interview calendar
- Open **Calendar** for a month view and upcoming interviews in the browser's time zone. Click an interview to open its role. The role also links back to the date. You can add a time manually, change the linked role or remove a meeting without changing the application or sending a reply.
- Regular inbox scans import timed, one-off calendar invites for matched applications. Repeated invitations, updates and cancellations use the calendar UID and revision. The tracker stores a company-scoped digest of the identifier, time, source, application and update metadata. Raw calendar data is never saved to the calendar.
- **Scan invitations** or `jobhunt inbox --calendar-only --since 60` checks configured mailboxes again, including already-seen messages, without archiving, running agent review, or changing application status. `jobhunt interviews --json` lists the resulting schedule.
- Review uncertain role matches and times inferred from explicit, time-zoned email confirmations. Availability links, recurring series, all-day dates, and unsupported or missing time zones require manual entry. Scans use the inbox routing rules, so invitations from third-party schedulers such as Calendly to a personal address may be missed. Multiple notifications for the same role and start time share one calendar entry. Changing the role or removing the entry applies to all visible copies.

### Privacy-gated Inbox Scan
- `jobhunt inbox [--since DAYS] [--archive | --no-archive] [--backfill] [--dry-run] [--llm-verify] [--json]`
  - Stage 1 checks routing headers only (`From`, plus `To`/`Delivered-To`/`X-Delivered-To` when `aliasDomain` or `plusAddress` is configured).
  - Stage 2 fetches Subject/Date/Message-ID for Stage-1 hits only; Stage 3 fetches up to 150 KB of body text for plausible application mail and classifies locally with EN/NL rules.
  - When `JOBHUNT_SECRET_KEY_BASE` is stored in your OS keyring (`jobhunt secrets generate-key`) or set in your environment, matched emails are gzip-compressed and encrypted per-row with BLAKE3 key derivation + ChaCha20-Poly1305 AEAD, decryptable on demand in the local CRM UI.
- `jobhunt inbox list` / `inbox reclassify` / `inbox export` / `inbox import` — metadata listing, local regex reclassification, and strictly alias-gated agent review.

## Secrets & Credentials

`jobhunt` resolves secrets in strict order and never stores plaintext secret files on disk:

1. **Process environment variables** — ideal for [`mise`](https://mise.jdx.dev/) age-encrypted env vars, CI, or explicit shell env (always takes precedence).
2. **OS Keyring** (`zalando/go-keyring`, service `"jobhunt"`) — Linux Secret Service (GNOME Keyring / KWallet), macOS Keychain, and Windows Credential Manager (`CGO_ENABLED=0` across all platforms).

```sh
jobhunt secrets generate-key            # generate 256-bit JOBHUNT_SECRET_KEY_BASE into OS keyring
jobhunt secrets set FASTMAIL_API_TOKEN  # prompt without echo (or pipe via stdin)
jobhunt secrets status                  # show key sources (env / keyring / unset) — never values
```

## Database configuration

By default, `jobhunt` uses local SQLite at `$JOBHUNT_HOME/data/jobhunt.db` (defaulting `JOBHUNT_HOME` to the current working directory).

- **Override local SQLite path:** `JOBHUNT_DB=/path/to/jobhunt.db`
- **Use Turso / libSQL with local-first sync:** store `TURSO_DATABASE_URL` (`libsql://...`) and `TURSO_AUTH_TOKEN` in your OS keyring (`jobhunt secrets set TURSO_DATABASE_URL`, `jobhunt secrets set TURSO_AUTH_TOKEN`) or inject them via `mise`/environment variables (or `~/.config/jobhunt/turso.json`). `jobhunt` maintains a local `tursogo` replica at `data/turso-sync.db` and syncs automatically. Set `JOBHUNT_TURSO_MODE=http` to bypass the local replica and talk directly over Hrana v2 HTTP.

## Building from source

Requires Go 1.24+ and Node/pnpm (build-time only, for the embedded React SPA):

```sh
make test        # run all Go unit & protocol-level privacy tests
make build       # build web SPA + single Go binary -> bin/jobhunt
make build-all   # cross-compile linux/darwin/windows -> dist/
```

Release archives for all platforms can be generated with [GoReleaser](https://goreleaser.com/) using `.goreleaser.yaml`.

## License

MIT
