# jobhunt

A single-binary, local-first **reverse ATS** written in Go with an embedded React web UI.

`jobhunt` manages your job offers — it **does not** auto-apply. It collects postings from the job boards you list, or you feed them in via the open JSONL contract (`schemas/job.schema.json`), HTTP API, or manual entry; `jobhunt` **deduplicates**, **prefilters** with deterministic rules, **triages** with your chosen LLM (or coding agent), gives you a fast **reverse-ATS CRM & Kanban web UI** for the 10–20 roles you actually apply to, and runs a **privacy-gated inbox scan** (Fastmail/JMAP or IMAP) to pick up rejections and interview invites—and optionally archive handled confirmations and rejections out of INBOX.

## Highlights

- **Single self-contained binary** for Linux, macOS, and Windows (`CGO_ENABLED=0`, pure-Go SQLite via `modernc.org/sqlite`, embedded React/Vite SPA via `//go:embed`).
- **Local SQLite or remote Turso/libSQL** — works out of the box with a local WAL SQLite file (`data/jobhunt.db`), or syncs to Turso via a zero-CGO pure-Go Hrana v2 HTTP driver (`TURSO_DATABASE_URL` + `TURSO_AUTH_TOKEN`).
- **Job board scraping** — reads the public APIs of Greenhouse, Lever, Ashby, Recruitee, SmartRecruiters, and Workable, plus careers pages with schema.org job data.
- **Bring-your-own-ingestion** — drop `.jsonl` files into `data/raw/`, pipe JSONL into `jobhunt ingest -`, POST to `/api/ingest`, or add jobs manually in the UI/CLI.
- **Anti-spam by design** — deterministic prefiltering before LLM scoring, manual applications only, and company history surfacing ("Reapply ×N" & prior outcomes at the same employer).
- **Privacy-gated inbox scan** — 3-stage JMAP/IMAP scanner that only fetches `From` (plus optional per-company recipient alias headers) across your mailbox, fetches subjects/bodies *only* for applied employers, classifies locally with EN/NL regexes, archives high-confidence confirmations and rejections out of INBOX (while keeping interview invites in INBOX), and verifies zero canary leaks at the protocol level.

```
  jobhunt scrape / your collectors / JSONL / stdin / manual add
                       │
                       ▼
           jobhunt ingest (dedup) ──► SQLite / Turso
                       │
                       ▼
         prefilter (rules) ──► triage (LLM / agent) ──► shortlist
                                                            │
                                                            ▼
               you ◄── embedded CRM (:4321) ◄───────────────┘
                │                                           ▲
                └─► apply manually ─► jobhunt applied <id>  │
                                        jobhunt inbox ──────┘ (read-only JMAP/IMAP)
```

## Quick start

```sh
# 1. Initialize workspace configs, prompts, schema, secrets template, and DB
jobhunt init

# 2. Edit your profile & LLM settings
$EDITOR config/profile.toml
$EDITOR config/llm.toml
$EDITOR ~/.config/jobhunt/secrets.env   # chmod 600, outside your workspace

# 3. Collect postings from companies you like
jobhunt detect-ats https://example.com/careers --add
jobhunt scrape

#    …or feed offers in (JSONL files in data/raw/, explicit paths, or stdin)
jobhunt ingest                          # reads data/raw/*.jsonl
cat offers.jsonl | jobhunt ingest -     # or stream from stdin
jobhunt ingest examples/sample-jobs.jsonl  # try with bundled sample postings

# 4. Run the pipeline & open the embedded web UI
jobhunt run                             # ingest → prefilter → triage → shortlist
jobhunt crm                             # http://127.0.0.1:4321
```

### Upgrading from JSONC

Configs used to be `config/*.jsonc` and are now `config/*.toml`; `jobhunt` stops with an error if it finds only the old file. To convert one, keep the key names, write `"key": value` as `key = value` and `//` as `#`, and turn nested objects into `[sections]` (`"salary": { … }` becomes `[salary]`). Top-level settings must come before the first `[section]`. Unknown or misplaced settings are reported as errors.

## Commands

### Pipeline
- `jobhunt init` — creates `config/*.toml`, `prompts/triage.md`, `schemas/job.schema.json`, `data/raw/`, `~/.config/jobhunt/secrets.env` (`0600`), and initializes the database.
- `jobhunt run [--limit N] [--no-mark]` — runs `ingest → prefilter → triage → shortlist`.
- `jobhunt scrape [--source S] [--no-ingest]` — collects postings into `data/raw/*.jsonl` and ingests them. `S` is `all` (default), `ats`, `careers`, or one source type such as `greenhouse`. One failing source does not stop the others.
- `jobhunt sources [list] [--json]` — the job boards and careers pages that `scrape` reads, kept in the tracker database, with each one's last result.
  - `sources add <type> <board | url> [--company C] [--eu] [--follow-links RE] [--max-links N] [--domain D]`. Types: `ashby`, `careers-page`, `greenhouse`, `lever`, `recruitee`, `smartrecruiters`, `workable`.
  - `sources enable | disable | remove <id>...`, and `sources import <file.jsonl | ->` with one object per line, such as `{"type": "ashby", "board": "acme", "company": "Acme"}`.
- `jobhunt detect-ats <careers-url> [--add] [--company C]` — finds which job board a company uses.
- `jobhunt ingest [file.jsonl | - ...]` — validates, normalizes, and deduplicates JSONL postings (moving files from `data/raw/` to `data/raw/ingested/`).
- `jobhunt dedup` — re-runs fuzzy duplicate merging across the full database.
- `jobhunt prefilter [--all]` — applies deterministic hard rules from `config/profile.toml`.
- `jobhunt triage [--limit N]` — scores passing postings using `anthropic`, `openai` (any OpenAI-compatible API including Ollama/LM Studio/OpenRouter), or `command` (any CLI reading stdin).
- `jobhunt triage export [--limit N]` / `jobhunt triage import <results.json>` — file-based batch scoring for `provider = "agent"`.
- `jobhunt shortlist [--n N] [--no-mark]` — exports the top N scored roles to `data/shortlist.md`.

### CRM & Web UI
- `jobhunt crm [--host 127.0.0.1] [--port 4321]` (alias `jobhunt serve`) — starts the embedded React web app:
  - **Actionable Dashboard (`/dashboard`)**: live queue of interview invites, ambiguous replies, and unrecognized employer emails needing action, on-demand **Scan inbox** button, stale applications (14d+), top shortlisted roles ready to apply, and an audit feed of auto-handled & archived confirmations/rejections.
  - **Workbench (`/`) & Pipeline (`/pipeline`)**: tabs, search, filters, sortable columns, bulk status updates, split-pane job detail with company history ("Reapply ×N"), and Kanban stage board.
  - Bound to `127.0.0.1` by default, with DNS-rebinding `Host` checks and cross-origin mutation protection.
  - Keyboard shortcuts in the workbench: `j`/`k` navigate, `Enter` open details, `o` open posting, `a` applied, `s` shortlist, `x` skip, `/` search, `Esc` close.
- `jobhunt list [--status S] [--min N] [--limit N] [--json] [--fields a,b]`
- `jobhunt show <id> [--json]`
- `jobhunt add --url U --company C --title T [--location L] [--remote R] [--status S]`
- `jobhunt applied <id> [<id> ...] [--note "..."]`
- `jobhunt status <id> <status> [--note "..."]`
- `jobhunt note <id> <text...>`
- `jobhunt stats`

### Privacy-gated Inbox Scan
- `jobhunt inbox [--since DAYS] [--archive | --no-archive] [--archive-mailbox NAME] [--dry-run] [--llm-verify] [--json]`
  - Stage 1 checks routing headers only (`From`, plus `To`/`Delivered-To`/`X-Delivered-To` when `aliasDomain` like `company@example.dev` or `plusAddress` like `alice+company@gmail.com` is configured). Unrelated emails never have their subject or body fetched, logged, or stored.
  - Stage 2 fetches Subject/Date/Message-ID for Stage-1 hits only.
  - Stage 3 fetches up to 150 KB of body text for plausible application mail and classifies locally with EN/NL rules.
  - **Archiving handled outcomes (`archiveHandled = true` in `config/inbox.toml` or `--archive`):** moves high-confidence application confirmations (`received`) and rejections (`rejected`) out of `INBOX` into `Archive` (via JMAP `Email/set` patch or IMAP `UID MOVE` / `COPY+EXPUNGE`), without ever deleting mail, marking mail read, or touching interview invites (`next_step`) or unrelated messages. Pass `--no-archive` (or set `archiveHandled = false`) for strictly read-only mode (`EXAMINE` / no `Email/set`).
  - Optional `--llm-verify` sends only matched, ambiguous emails after redacting emails, URLs, phone numbers, and IBANs.

## Database configuration

By default, `jobhunt` uses local SQLite at `$JOBHUNT_HOME/data/jobhunt.db` (defaulting `JOBHUNT_HOME` to the current working directory).

- **Override local SQLite path:** `JOBHUNT_DB=/path/to/jobhunt.db`
- **Use Turso / libSQL remotely:** set `TURSO_DATABASE_URL` (`libsql://...`) and `TURSO_AUTH_TOKEN` (or configure `~/.config/jobhunt/turso.json` / `JOBHUNT_TURSO_CONFIG`).

## Building from source

Requires Go 1.24+ and Node/pnpm (build-time only, for the embedded React SPA):

```sh
make test        # run all Go unit & protocol-level privacy tests
make build       # build web SPA + single Go binary -> bin/jobhunt
make build-all   # cross-compile linux/darwin/windows (amd64 & arm64) -> dist/
```

Release archives for all platforms can be generated with [GoReleaser](https://goreleaser.com/) using `.goreleaser.yaml`.

## License

MIT
