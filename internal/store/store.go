package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
	turso "turso.tech/database/tursogo"

	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
	"github.com/moroz/reverse-ats/internal/secrets"
)

const SchemaSQL = `
CREATE TABLE IF NOT EXISTS jobs (
  id INTEGER PRIMARY KEY,
  fingerprint TEXT NOT NULL,
  company TEXT NOT NULL,
  company_norm TEXT NOT NULL,
  title TEXT NOT NULL,
  title_norm TEXT NOT NULL,
  location TEXT,
  location_norm TEXT,
  remote TEXT,
  description TEXT,
  salary_min REAL,
  salary_max REAL,
  salary_currency TEXT,
  salary_period TEXT,
  company_domain TEXT,
  primary_url TEXT NOT NULL,
  posted_at TEXT,
  first_seen TEXT NOT NULL,
  last_seen TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'new',
  prefilter TEXT,
  score INTEGER,
  triage_json TEXT,
  triaged_at TEXT,
  triage_model TEXT,
  applied_at TEXT,
  queue_rank INTEGER,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS jobs_fp ON jobs(fingerprint);
CREATE INDEX IF NOT EXISTS jobs_company ON jobs(company_norm);
CREATE INDEX IF NOT EXISTS jobs_status ON jobs(status, score);

CREATE TABLE IF NOT EXISTS sightings (
  id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  source TEXT NOT NULL,
  url TEXT NOT NULL,
  external_id TEXT,
  seen_at TEXT NOT NULL,
  UNIQUE(source, url)
);
CREATE INDEX IF NOT EXISTS sightings_url ON sightings(url);
CREATE INDEX IF NOT EXISTS sightings_ext ON sightings(source, external_id);

CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  at TEXT NOT NULL,
  kind TEXT NOT NULL,
  actor TEXT NOT NULL,
  detail TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_job ON events(job_id, at);

CREATE TABLE IF NOT EXISTS inbox_seen (
  message_hash TEXT PRIMARY KEY,
  job_id INTEGER,
  at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS inbox_items (
  id INTEGER PRIMARY KEY,
  message_hash TEXT NOT NULL UNIQUE,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  company TEXT NOT NULL,
  title TEXT NOT NULL,
  label TEXT NOT NULL,
  confidence TEXT NOT NULL,
  evidence TEXT NOT NULL,
  received_at TEXT NOT NULL,
  archived INTEGER NOT NULL DEFAULT 0,
  action_state TEXT NOT NULL DEFAULT 'open',
  created_at TEXT NOT NULL,
  resolved_at TEXT,
  encrypted_email BLOB,
  matched_via TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS inbox_items_state ON inbox_items(action_state, received_at DESC);
CREATE INDEX IF NOT EXISTS inbox_items_job ON inbox_items(job_id, received_at DESC);

` + interviewsTable + ";\n" + interviewsIndex + `

CREATE TABLE IF NOT EXISTS applications (
  job_id INTEGER PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
  apply_url TEXT,
  ats_type TEXT,
  email_alias TEXT,
  salary_ask TEXT,
  cv_variant TEXT,
  form_schema_json TEXT,
  answers_json TEXT,
  cover_letter TEXT,
  notes TEXT,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sources (
  id INTEGER PRIMARY KEY,
  type TEXT NOT NULL,
  board TEXT NOT NULL,
  company TEXT NOT NULL DEFAULT '',
  eu INTEGER NOT NULL DEFAULT 0,
  follow_links TEXT NOT NULL DEFAULT '',
  max_links INTEGER NOT NULL DEFAULT 0,
  company_domain TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL,
  last_scraped_at TEXT,
  last_count INTEGER,
  last_error TEXT,
  UNIQUE(type, board)
);
`

type Backend string

const (
	BackendSQLite Backend = "sqlite"
	BackendTurso  Backend = "turso"
)

var ErrNotFound = errors.New("job not found")

type Store struct {
	DB       *sql.DB
	Backend  Backend
	syncDB   *turso.TursoSyncDb
	syncPath string
	syncMu   sync.Mutex
	notifyCh chan struct{}
}

type OpenOptions struct {
	LocalPath        string
	DefaultPath      string
	ReadOnly         bool
	RequireLocalSync bool
}

type tursoFileConfig struct {
	URL       string `json:"url"`
	AuthToken string `json:"authToken"`
}

func resolveTursoConfig() (rawURL string, authToken string, ok bool, err error) {
	rawURL = strings.TrimSpace(secrets.Get("TURSO_DATABASE_URL"))
	authToken = strings.TrimSpace(secrets.Get("TURSO_AUTH_TOKEN"))
	cfgPath := strings.TrimSpace(os.Getenv("JOBHUNT_TURSO_CONFIG"))
	explicitCfg := cfgPath != ""
	if cfgPath == "" {
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			if h, e := os.UserHomeDir(); e == nil {
				base = filepath.Join(h, ".config")
			}
		}
		if base != "" {
			cfgPath = filepath.Join(base, "jobhunt", "turso.json")
		}
	}
	if rawURL == "" && authToken == "" && cfgPath != "" {
		raw, readErr := os.ReadFile(cfgPath)
		if readErr != nil {
			if !explicitCfg && errors.Is(readErr, fs.ErrNotExist) {
				return "", "", false, nil
			}
			return "", "", false, fmt.Errorf("cannot read Turso configuration from %s: %w", cfgPath, readErr)
		}
		var fc tursoFileConfig
		if jErr := json.Unmarshal(raw, &fc); jErr != nil {
			return "", "", false, fmt.Errorf("cannot parse Turso configuration from %s: %w", cfgPath, jErr)
		}
		rawURL = strings.TrimSpace(fc.URL)
		authToken = strings.TrimSpace(fc.AuthToken)
	}
	if rawURL == "" && authToken == "" {
		return "", "", false, nil
	}
	if !strings.HasPrefix(rawURL, "libsql://") && !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return "", "", false, errors.New("Turso requires a libsql:// (or https://) database URL and auth token")
	}
	if authToken == "" && !strings.HasPrefix(rawURL, "http://") {
		return "", "", false, errors.New("Turso requires TURSO_AUTH_TOKEN")
	}
	return rawURL, authToken, true, nil
}

func openTursoHTTP(tursoURL, token string, readOnly bool) (*Store, error) {
	u, err := url.Parse(tursoURL)
	if err != nil {
		return nil, err
	}
	if token != "" {
		q := u.Query()
		q.Set("authToken", token)
		u.RawQuery = q.Encode()
	}
	db, err := sql.Open(tursoDriverName, u.String())
	if err != nil {
		return nil, fmt.Errorf("open turso: %w", err)
	}
	db.SetMaxOpenConns(4)
	st := &Store{DB: db, Backend: BackendTurso}
	if !readOnly {
		if err := st.EnsureSchema(); err != nil {
			db.Close()
			return nil, fmt.Errorf("turso schema: %w", err)
		}
	}
	return st, nil
}

// Open connects to either a local SQLite database or a remote Turso/libSQL database.
func Open(opts OpenOptions) (*Store, error) {
	override := opts.LocalPath
	if override == "" {
		override = strings.TrimSpace(os.Getenv("JOBHUNT_DB"))
	}

	if override == "" {
		tursoURL, token, hasTurso, err := resolveTursoConfig()
		if err != nil {
			return nil, err
		}
		if hasTurso {
			mode := strings.ToLower(strings.TrimSpace(os.Getenv("JOBHUNT_TURSO_MODE")))
			if mode != "http" && !strings.HasPrefix(tursoURL, "http://") {
				sockPath := ResolveSocketPath(opts.DefaultPath)
				// Fast path: if a local jobhunt CRM is already serving this replica over its
				// Unix socket, share its open connection (~2ms, works offline, immediately
				// consistent with the CRM UI and its background sync).
				if !opts.RequireLocalSync {
					if sockStore, sockErr := openUnixSocketStore(sockPath, opts.ReadOnly); sockErr == nil {
						return sockStore, nil
					}
				}
				st, err := openTursoSync(tursoURL, token, opts.DefaultPath, opts.ReadOnly)
				if err == nil {
					return st, nil
				}
				if isTursoFileLockedError(err) {
					if opts.RequireLocalSync {
						return nil, fmt.Errorf("local Turso sync replica is locked by another jobhunt process (e.g. jobhunt crm, which syncs automatically): %w", err)
					}
					if sockStore, sockErr := openUnixSocketStore(sockPath, opts.ReadOnly); sockErr == nil {
						return sockStore, nil
					}
					// Fall back to direct Turso Cloud HTTP if no local socket server is listening.
					return openTursoHTTP(tursoURL, token, opts.ReadOnly)
				}
				return nil, err
			}
			return openTursoHTTP(tursoURL, token, opts.ReadOnly)
		}
	}

	path := override
	if path == "" {
		path = opts.DefaultPath
	}
	if path == "" {
		path = ":memory:"
	}
	var dsn string
	readOnlyFile := false
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared"
	} else {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if opts.ReadOnly {
			if _, statErr := os.Stat(abs); statErr == nil {
				readOnlyFile = true
				u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_busy_timeout=5000"}
				dsn = u.String()
			}
		}
		if !readOnlyFile {
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return nil, err
			}
			dsn = abs
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	if readOnlyFile {
		db.SetMaxOpenConns(4)
		if _, err := db.Exec("PRAGMA busy_timeout = 5000; PRAGMA query_only = ON;"); err != nil {
			db.Close()
			return nil, fmt.Errorf("sqlite readonly pragmas: %w", err)
		}
		return &Store{DB: db, Backend: BackendSQLite}, nil
	}
	// Single open connection avoids SQLITE_BUSY under concurrent writes.
	db.SetMaxOpenConns(1)

	pragmas := "PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;"
	if path != ":memory:" {
		pragmas = "PRAGMA journal_mode = WAL; " + pragmas
	}
	if _, err := db.Exec(pragmas); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite pragmas: %w", err)
	}
	st := &Store{DB: db, Backend: BackendSQLite}
	if err := st.EnsureSchema(); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite schema: %w", err)
	}
	return st, nil
}

// OpenMemory opens an isolated in-memory SQLite database for tests.
func OpenMemory() (*Store, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(SchemaSQL); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Backend: BackendSQLite}, nil
}

func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

// EnsureSchema ensures the tables and columns exist on SQLite and Turso databases.
func (s *Store) EnsureSchema() error {
	if _, err := s.DB.Exec(SchemaSQL); err != nil {
		return err
	}
	if err := s.ensureInboxEmailColumn(); err != nil {
		return err
	}
	return s.ensureJobsQueueColumn()
}

func (s *Store) ensureJobsQueueColumn() error {
	rows, err := s.DB.Query("SELECT name FROM pragma_table_info('jobs')")
	if err != nil {
		return err
	}
	hasCol := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		if name == "queue_rank" {
			hasCol = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !hasCol {
		if _, err := s.DB.Exec("ALTER TABLE jobs ADD COLUMN queue_rank INTEGER"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureInboxEmailColumn() error {
	rows, err := s.DB.Query("SELECT name FROM pragma_table_info('inbox_items')")
	if err != nil {
		return err
	}
	cols := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !cols["encrypted_email"] {
		if _, err := s.DB.Exec("ALTER TABLE inbox_items ADD COLUMN encrypted_email BLOB"); err != nil {
			return err
		}
	}
	if !cols["matched_via"] {
		if _, err := s.DB.Exec("ALTER TABLE inbox_items ADD COLUMN matched_via TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	return nil
}

func NowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// DBTX abstracts *sql.DB and *sql.Tx so helpers work both inside and outside transactions.
type DBTX interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) WithTx(fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.NotifyWrite()
	return nil
}

// JobSelectColumns is the canonical column list matching ScanJobRow.
const JobSelectColumns = `id, fingerprint, company, company_norm, title, title_norm,
  location, location_norm, remote, description,
  salary_min, salary_max, salary_currency, salary_period,
  company_domain, primary_url, posted_at, first_seen, last_seen,
  status, prefilter, score, triage_json, triaged_at, triage_model, applied_at, queue_rank, updated_at`

const jobSelectColumns = JobSelectColumns

type rowScanner interface {
	Scan(dest ...any) error
}

func ScanJobRow(sc rowScanner) (model.JobRow, error) {
	var j model.JobRow
	var status string
	err := sc.Scan(
		&j.ID, &j.Fingerprint, &j.Company, &j.CompanyNorm, &j.Title, &j.TitleNorm,
		&j.Location, &j.LocationNorm, &j.Remote, &j.Description,
		&j.SalaryMin, &j.SalaryMax, &j.SalaryCurrency, &j.SalaryPeriod,
		&j.CompanyDomain, &j.PrimaryURL, &j.PostedAt, &j.FirstSeen, &j.LastSeen,
		&status, &j.Prefilter, &j.Score, &j.TriageJSON, &j.TriagedAt, &j.TriageModel, &j.AppliedAt, &j.QueueRank, &j.UpdatedAt,
	)
	j.Status = model.Status(status)
	return j, err
}

func (s *Store) GetJob(id int64) (*model.JobRow, error) {
	return GetJobTx(s.DB, id)
}

func GetJobTx(q DBTX, id int64) (*model.JobRow, error) {
	row := q.QueryRow("SELECT "+jobSelectColumns+" FROM jobs WHERE id = ?", id)
	j, err := ScanJobRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func AddEventTx(q DBTX, jobID int64, kind, actor, detail string) error {
	_, err := q.Exec(
		"INSERT INTO events (job_id, at, kind, actor, detail) VALUES (?, ?, ?, ?, ?)",
		jobID, NowISO(), kind, actor, detail,
	)
	return err
}

func (s *Store) AddEvent(jobID int64, kind, actor, detail string) error {
	return AddEventTx(s.DB, jobID, kind, actor, detail)
}

func (s *Store) SetStatus(id int64, status model.Status, actor, note string) error {
	if !model.IsValidStatus(string(status)) {
		return fmt.Errorf("unknown status %q", status)
	}
	if actor == "" {
		actor = "cli"
	}
	trimmedNote := strings.TrimSpace(note)
	return s.WithTx(func(tx *sql.Tx) error {
		job, err := GetJobTx(tx, id)
		if err != nil {
			return err
		}
		if job == nil {
			return fmt.Errorf("%w: #%d", ErrNotFound, id)
		}
		if job.Status == status && trimmedNote == "" {
			return nil
		}
		now := NowISO()
		_, err = tx.Exec(
			`UPDATE jobs
			 SET status = ?, updated_at = ?,
			     applied_at = CASE WHEN ? = 'applied' AND applied_at IS NULL THEN ? ELSE applied_at END,
			     queue_rank = CASE WHEN ? IN ('new', 'shortlisted') THEN queue_rank ELSE NULL END
			 WHERE id = ?`,
			string(status), now, string(status), now, string(status), id,
		)
		if err != nil {
			return err
		}
		detail := fmt.Sprintf("%s → %s", job.Status, status)
		if trimmedNote != "" {
			detail += " — " + trimmedNote
		}
		return AddEventTx(tx, id, "status", actor, detail)
	})
}

func (s *Store) BulkUpdateStatus(ids []int64, status model.Status, actor string) (int, error) {
	if !model.IsValidStatus(string(status)) {
		return 0, fmt.Errorf("unknown status %q", status)
	}
	if actor == "" {
		actor = "you"
	}
	seen := make(map[int64]struct{}, len(ids))
	uniq := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return 0, nil
	}
	now := NowISO()
	updated := 0
	err := s.WithTx(func(tx *sql.Tx) error {
		for _, id := range uniq {
			var prev string
			err := tx.QueryRow("SELECT status FROM jobs WHERE id = ?", id).Scan(&prev)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if model.Status(prev) == status {
				continue
			}
			_, err = tx.Exec(
				`UPDATE jobs
				 SET status = ?, updated_at = ?,
				     applied_at = CASE WHEN ? = 'applied' AND applied_at IS NULL THEN ? ELSE applied_at END,
				     queue_rank = CASE WHEN ? IN ('new', 'shortlisted') THEN queue_rank ELSE NULL END
				 WHERE id = ?`,
				string(status), now, string(status), now, string(status), id,
			)
			if err != nil {
				return err
			}
			_, err = tx.Exec(
				"INSERT INTO events (job_id, at, kind, actor, detail) VALUES (?, ?, 'status', ?, ?)",
				id, now, actor, fmt.Sprintf("%s → %s", prev, status),
			)
			if err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	return updated, err
}

func (s *Store) AddJobNote(id int64, text, actor string) error {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) > 5000 {
		trimmed = string([]rune(trimmed)[:5000])
	}
	if trimmed == "" {
		return errors.New("note cannot be empty")
	}
	if actor == "" {
		actor = "you"
	}
	now := NowISO()
	return s.WithTx(func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow("SELECT 1 FROM jobs WHERE id = ?", id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: #%d", ErrNotFound, id)
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(
			"INSERT INTO events (job_id, at, kind, actor, detail) VALUES (?, ?, 'note', ?, ?)",
			id, now, actor, trimmed,
		); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE jobs SET updated_at = ? WHERE id = ?", now, id)
		return err
	})
}

func (s *Store) StatusCounts() (map[string]int, error) {
	rows, err := s.DB.Query("SELECT status, COUNT(*) FROM jobs GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

func ParseTriageJSON(raw *string) *model.TriageResult {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var tr model.TriageResult
	if err := json.Unmarshal([]byte(*raw), &tr); err != nil {
		return nil
	}
	return &tr
}

type SortKey string
type SortDir string

const (
	SortScore   SortKey = "score"
	SortCompany SortKey = "company"
	SortTitle   SortKey = "title"
	SortStatus  SortKey = "status"
	SortSalary  SortKey = "salary"
	SortUpdated SortKey = "updated"
	SortPosted  SortKey = "posted"
	SortNewest  SortKey = "newest"

	DirAsc  SortDir = "asc"
	DirDesc SortDir = "desc"
)

func DefaultDirForSort(sort SortKey) SortDir {
	switch sort {
	case SortCompany, SortTitle, SortStatus:
		return DirAsc
	default:
		return DirDesc
	}
}

func DefaultSortForTab(tab model.TabKey) (SortKey, SortDir) {
	if tab == model.TabActive || tab == model.TabRejected {
		return SortUpdated, DefaultDirForSort(SortUpdated)
	}
	return SortScore, DefaultDirForSort(SortScore)
}

type HideAppliedMode string

const (
	HideAppliedNone   HideAppliedMode = ""
	HideAppliedActive HideAppliedMode = "active"
	HideAppliedAny    HideAppliedMode = "any"
)

func ParseHideAppliedMode(raw string) HideAppliedMode {
	mode, _ := ParseHideAppliedModeWithDefault(raw, HideAppliedNone)
	return mode
}

// ParseHideAppliedModeWithDefault parses a hideApplied query value.
// Recognized values: ""/"none"/"off"/"false"/"0" -> HideAppliedNone,
// "active" -> HideAppliedActive, "any"/"applied" -> HideAppliedAny.
// Unrecognized values return (fallback, false).
func ParseHideAppliedModeWithDefault(raw string, fallback HideAppliedMode) (HideAppliedMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none", "off", "false", "0":
		return HideAppliedNone, true
	case "active":
		return HideAppliedActive, true
	case "any", "applied":
		return HideAppliedAny, true
	default:
		return fallback, false
	}
}

func sqlStatusList(statuses []model.Status) string {
	quoted := make([]string, len(statuses))
	for i, st := range statuses {
		quoted[i] = "'" + string(st) + "'"
	}
	return strings.Join(quoted, ",")
}

func appliedCompanyFilterSQL(mode HideAppliedMode) string {
	switch mode {
	case HideAppliedActive:
		return fmt.Sprintf(
			`company_norm NOT IN (SELECT DISTINCT company_norm FROM jobs WHERE status IN (%s))`,
			sqlStatusList(model.ActiveApplicationStatuses),
		)
	case HideAppliedAny:
		return fmt.Sprintf(
			`company_norm NOT IN (SELECT DISTINCT company_norm FROM jobs WHERE status IN (%s))`,
			sqlStatusList(model.AppliedStatuses),
		)
	default:
		return ""
	}
}

type ListJobsFilter struct {
	Tab         model.TabKey
	Status      model.Status
	Statuses    []model.Status
	Query       string
	MinScore    int
	Remote      string
	HideApplied HideAppliedMode
	Sort        SortKey
	Dir         SortDir
	Limit       int
	Offset      int
}

func escapeLike(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func buildWhere(f ListJobsFilter) (string, []any) {
	var clauses []string
	var args []any

	if f.Status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, string(f.Status))
	} else if len(f.Statuses) > 0 {
		ph := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			ph[i] = "?"
			args = append(args, string(st))
		}
		clauses = append(clauses, "status IN ("+strings.Join(ph, ",")+")")
	} else if f.Tab != "" {
		tab, ok := model.FindTab(string(f.Tab))
		if !ok {
			tab = model.Tabs[0]
		}
		if tab.Key != model.TabAll {
			ph := make([]string, len(tab.Statuses))
			for i, st := range tab.Statuses {
				ph[i] = "?"
				args = append(args, string(st))
			}
			clauses = append(clauses, "status IN ("+strings.Join(ph, ",")+")")
		}
	}

	if q := strings.TrimSpace(f.Query); q != "" {
		like := escapeLike(q)
		clauses = append(clauses, `(title LIKE ? ESCAPE '\' OR company LIKE ? ESCAPE '\' OR location LIKE ? ESCAPE '\' OR triage_json LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}

	if f.MinScore > 0 {
		clauses = append(clauses, "score >= ?")
		args = append(args, f.MinScore)
	}

	if f.Remote != "" && f.Remote != "all" {
		clauses = append(clauses, "remote = ?")
		args = append(args, f.Remote)
	}

	if clause := appliedCompanyFilterSQL(f.HideApplied); clause != "" {
		// Only exclude open candidate roles (new/shortlisted) so mixed queries like the
		// "All" tab never hide the user's own applied/interviewing/offer records.
		clauses = append(clauses, fmt.Sprintf("(status NOT IN (%s) OR %s)", sqlStatusList(model.OpenStatuses), clause))
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func (s *Store) ListJobs(f ListJobsFilter) ([]model.JobRow, error) {
	where, args := buildWhere(f)
	sortKey := f.Sort
	dir := f.Dir
	if sortKey == "" {
		sortKey, _ = DefaultSortForTab(f.Tab)
	}
	if dir == "" {
		dir = DefaultDirForSort(sortKey)
	}
	d := "DESC"
	if dir == DirAsc {
		d = "ASC"
	}

	var orderBy string
	switch sortKey {
	case SortCompany:
		orderBy = fmt.Sprintf("company_norm %s, title_norm %s, id DESC", d, d)
	case SortTitle:
		orderBy = fmt.Sprintf("title_norm %s, company_norm %s, id DESC", d, d)
	case SortStatus:
		orderBy = fmt.Sprintf(`CASE status
			WHEN 'offer' THEN 1
			WHEN 'interviewing' THEN 2
			WHEN 'applied' THEN 3
			WHEN 'shortlisted' THEN 4
			WHEN 'new' THEN 5
			WHEN 'withdrawn' THEN 6
			WHEN 'rejected' THEN 7
			WHEN 'ghosted' THEN 8
			WHEN 'closed' THEN 9
			WHEN 'skipped' THEN 10
			ELSE 99
		END %s, score IS NULL, score DESC, id DESC`, d)
	case SortSalary:
		orderBy = fmt.Sprintf("(salary_max IS NULL AND salary_min IS NULL), COALESCE(salary_max, salary_min) %s, id DESC", d)
	case SortUpdated:
		orderBy = fmt.Sprintf("updated_at %s, id DESC", d)
	case SortPosted:
		orderBy = fmt.Sprintf("posted_at IS NULL, posted_at %s, id DESC", d)
	case SortNewest:
		orderBy = fmt.Sprintf("first_seen %s, id DESC", d)
	default:
		orderBy = fmt.Sprintf("score IS NULL, score %s, first_seen DESC, id DESC", d)
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 300
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	query := fmt.Sprintf("SELECT %s FROM jobs %s ORDER BY %s LIMIT ? OFFSET ?", jobSelectColumns, where, orderBy)
	args = append(args, limit, offset)
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.JobRow
	for rows.Next() {
		j, err := ScanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) CountJobs(f ListJobsFilter) (int, error) {
	where, args := buildWhere(f)
	var n int
	err := s.DB.QueryRow("SELECT COUNT(*) FROM jobs "+where, args...).Scan(&n)
	return n, err
}

func (s *Store) ListJobsPage(f ListJobsFilter) ([]model.JobRow, int, error) {
	items, err := s.ListJobs(f)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.CountJobs(f)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Store) GetTabCounts() (map[model.TabKey]int, error) {
	counts, err := s.StatusCounts()
	if err != nil {
		return nil, err
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	out := make(map[model.TabKey]int, len(model.Tabs))
	for _, tab := range model.Tabs {
		if tab.Key == model.TabAll {
			out[tab.Key] = total
			continue
		}
		sum := 0
		for _, st := range tab.Statuses {
			sum += counts[string(st)]
		}
		out[tab.Key] = sum
	}
	return out, nil
}

func (s *Store) GetRelatedCompanyJobs(companyNorm string, excludeID int64) (prior []model.RelatedJob, open []model.RelatedJob, err error) {
	rows, err := s.DB.Query(
		`SELECT id, title, status, score, applied_at, updated_at, first_seen
		 FROM jobs
		 WHERE company_norm = ? AND id != ? AND status != 'skipped'
		 ORDER BY COALESCE(applied_at, updated_at) DESC, id DESC
		 LIMIT 50`,
		companyNorm, excludeID,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	prior = []model.RelatedJob{}
	open = []model.RelatedJob{}
	for rows.Next() {
		var r model.RelatedJob
		var st string
		if err := rows.Scan(&r.ID, &r.Title, &st, &r.Score, &r.AppliedAt, &r.UpdatedAt, &r.FirstSeen); err != nil {
			return nil, nil, err
		}
		r.Status = model.Status(st)
		if model.IsAppliedStatus(r.Status) {
			prior = append(prior, r)
		} else if model.IsOpenStatus(r.Status) {
			open = append(open, r)
		}
	}
	return prior, open, rows.Err()
}

func (s *Store) GetCompanyFlags(companyNorms []string) (map[string]model.CompanyFlags, error) {
	out := make(map[string]model.CompanyFlags)
	seen := make(map[string]struct{}, len(companyNorms))
	uniq := make([]any, 0, len(companyNorms))
	for _, c := range companyNorms {
		if _, ok := seen[c]; !ok {
			seen[c] = struct{}{}
			uniq = append(uniq, c)
		}
	}
	if len(uniq) == 0 {
		return out, nil
	}
	ph := make([]string, len(uniq))
	for i := range uniq {
		ph[i] = "?"
	}
	query := fmt.Sprintf(
		`SELECT company_norm,
		        SUM(CASE WHEN status IN (%s) THEN 1 ELSE 0 END) AS prior,
		        SUM(CASE WHEN status IN (%s) THEN 1 ELSE 0 END) AS active,
		        SUM(CASE WHEN status IN (%s) THEN 1 ELSE 0 END) AS open
		 FROM jobs
		 WHERE company_norm IN (%s)
		 GROUP BY company_norm`,
		sqlStatusList(model.AppliedStatuses),
		sqlStatusList(model.ActiveApplicationStatuses),
		sqlStatusList(model.OpenStatuses),
		strings.Join(ph, ","),
	)
	rows, err := s.DB.Query(query, uniq...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cn string
		var f model.CompanyFlags
		if err := rows.Scan(&cn, &f.Prior, &f.Active, &f.Open); err != nil {
			return nil, err
		}
		out[cn] = f
	}
	return out, rows.Err()
}

func (s *Store) GetJobDetail(id int64) (*model.JobDetail, error) {
	job, err := s.GetJob(id)
	if err != nil || job == nil {
		return nil, err
	}
	evRows, err := s.DB.Query(
		"SELECT id, job_id, at, kind, actor, detail FROM events WHERE job_id = ? ORDER BY at DESC, id DESC",
		id,
	)
	if err != nil {
		return nil, err
	}
	defer evRows.Close()
	events := []model.JobEvent{}
	for evRows.Next() {
		var e model.JobEvent
		if err := evRows.Scan(&e.ID, &e.JobID, &e.At, &e.Kind, &e.Actor, &e.Detail); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	if err := evRows.Err(); err != nil {
		return nil, err
	}

	sRows, err := s.DB.Query(
		"SELECT id, job_id, source, url, external_id, seen_at FROM sightings WHERE job_id = ? ORDER BY seen_at DESC",
		id,
	)
	if err != nil {
		return nil, err
	}
	defer sRows.Close()
	sightings := []model.Sighting{}
	for sRows.Next() {
		var sg model.Sighting
		if err := sRows.Scan(&sg.ID, &sg.JobID, &sg.Source, &sg.URL, &sg.ExternalID, &sg.SeenAt); err != nil {
			return nil, err
		}
		sightings = append(sightings, sg)
	}
	if err := sRows.Err(); err != nil {
		return nil, err
	}

	appRec, err := s.GetApplication(id)
	if err != nil {
		return nil, err
	}

	return &model.JobDetail{
		JobRow:      *job,
		Triage:      ParseTriageJSON(job.TriageJSON),
		Events:      events,
		Sightings:   sightings,
		Application: appRec,
	}, nil
}

type ApplicationPatch struct {
	ApplyURL       *string
	ATSType        *string
	EmailAlias     *string
	SalaryAsk      *string
	CVVariant      *string
	FormSchemaJSON *string
	Answers        map[string]any
	ReplaceAnswers bool
	CoverLetter    *string
	Notes          *string
}

func scanApplicationRow(sc rowScanner) (model.ApplicationRecord, error) {
	var a model.ApplicationRecord
	err := sc.Scan(
		&a.JobID, &a.ApplyURL, &a.ATSType, &a.EmailAlias, &a.SalaryAsk,
		&a.CVVariant, &a.FormSchemaJSON, &a.AnswersJSON, &a.CoverLetter, &a.Notes, &a.UpdatedAt,
	)
	return a, err
}

const applicationSelectCols = `job_id, apply_url, ats_type, email_alias, salary_ask, cv_variant, form_schema_json, answers_json, cover_letter, notes, updated_at`

func (s *Store) GetApplication(jobID int64) (*model.ApplicationRecord, error) {
	row := s.DB.QueryRow("SELECT "+applicationSelectCols+" FROM applications WHERE job_id = ?", jobID)
	a, err := scanApplicationRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) GetApplicationsByJobIDs(jobIDs []int64) (map[int64]model.ApplicationRecord, error) {
	out := make(map[int64]model.ApplicationRecord)
	if len(jobIDs) == 0 {
		return out, nil
	}
	seen := make(map[int64]struct{}, len(jobIDs))
	uniq := make([]any, 0, len(jobIDs))
	for _, id := range jobIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return out, nil
	}
	ph := make([]string, len(uniq))
	for i := range uniq {
		ph[i] = "?"
	}
	query := fmt.Sprintf("SELECT %s FROM applications WHERE job_id IN (%s)", applicationSelectCols, strings.Join(ph, ","))
	rows, err := s.DB.Query(query, uniq...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanApplicationRow(rows)
		if err != nil {
			return nil, err
		}
		out[a.JobID] = a
	}
	return out, rows.Err()
}

func (s *Store) ListApplications(limit int) ([]model.ApplicationRecord, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.DB.Query("SELECT "+applicationSelectCols+" FROM applications ORDER BY updated_at DESC, job_id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ApplicationRecord{}
	for rows.Next() {
		a, err := scanApplicationRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) UpsertApplication(jobID int64, p ApplicationPatch) (*model.ApplicationRecord, error) {
	now := NowISO()
	err := s.WithTx(func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow("SELECT 1 FROM jobs WHERE id = ?", jobID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: #%d", ErrNotFound, jobID)
		} else if err != nil {
			return err
		}

		var cur model.ApplicationRecord
		row := tx.QueryRow("SELECT "+applicationSelectCols+" FROM applications WHERE job_id = ?", jobID)
		existing, err := scanApplicationRow(row)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			cur = existing
		}
		cur.JobID = jobID
		cur.UpdatedAt = now

		applyOpt := func(dst **string, src *string) {
			if src == nil {
				return
			}
			v := strings.TrimSpace(*src)
			if v == "" {
				*dst = nil
			} else {
				*dst = &v
			}
		}
		applyOpt(&cur.ApplyURL, p.ApplyURL)
		applyOpt(&cur.ATSType, p.ATSType)
		applyOpt(&cur.EmailAlias, p.EmailAlias)
		applyOpt(&cur.SalaryAsk, p.SalaryAsk)
		applyOpt(&cur.CVVariant, p.CVVariant)
		applyOpt(&cur.FormSchemaJSON, p.FormSchemaJSON)
		applyOpt(&cur.CoverLetter, p.CoverLetter)
		applyOpt(&cur.Notes, p.Notes)

		if p.Answers != nil {
			merged := make(map[string]any)
			if !p.ReplaceAnswers && cur.AnswersJSON != nil && strings.TrimSpace(*cur.AnswersJSON) != "" {
				_ = json.Unmarshal([]byte(*cur.AnswersJSON), &merged)
			}
			for k, v := range p.Answers {
				if v == nil {
					delete(merged, k)
				} else {
					merged[k] = v
				}
			}
			if len(merged) == 0 {
				cur.AnswersJSON = nil
			} else {
				b, err := json.Marshal(merged)
				if err != nil {
					return err
				}
				sVal := string(b)
				cur.AnswersJSON = &sVal
			}
		}

		_, err = tx.Exec(
			`INSERT INTO applications (
			   job_id, apply_url, ats_type, email_alias, salary_ask, cv_variant,
			   form_schema_json, answers_json, cover_letter, notes, updated_at
			 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(job_id) DO UPDATE SET
			   apply_url = excluded.apply_url,
			   ats_type = excluded.ats_type,
			   email_alias = excluded.email_alias,
			   salary_ask = excluded.salary_ask,
			   cv_variant = excluded.cv_variant,
			   form_schema_json = excluded.form_schema_json,
			   answers_json = excluded.answers_json,
			   cover_letter = excluded.cover_letter,
			   notes = excluded.notes,
			   updated_at = excluded.updated_at`,
			cur.JobID, cur.ApplyURL, cur.ATSType, cur.EmailAlias, cur.SalaryAsk, cur.CVVariant,
			cur.FormSchemaJSON, cur.AnswersJSON, cur.CoverLetter, cur.Notes, cur.UpdatedAt,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetApplication(jobID)
}

// GetActiveApplicationCompanies returns the set of company_norm values that currently
// have an active application (applied, interviewing, or offer).
func (s *Store) GetActiveApplicationCompanies() (map[string]bool, error) {
	rows, err := s.DB.Query(fmt.Sprintf(`SELECT DISTINCT company_norm FROM jobs WHERE status IN (%s)`, sqlStatusList(model.ActiveApplicationStatuses)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var cn string
		if err := rows.Scan(&cn); err != nil {
			return nil, err
		}
		out[cn] = true
	}
	return out, rows.Err()
}

// CountNextQueue returns the total number of eligible queue jobs and the number with an
// explicit queue_rank, using the exact same eligibility rules as ListNextQueue.
func (s *Store) CountNextQueue(includeActiveCompanyDups bool) (total int, explicit int, err error) {
	mode := HideAppliedActive
	if includeActiveCompanyDups {
		mode = HideAppliedNone
	}
	return s.CountNextQueueWithFilter(mode)
}

// CountNextQueueWithFilter returns the total number of eligible queue jobs and explicit queue_rank count
// under the given applied-company exclusion mode.
func (s *Store) CountNextQueueWithFilter(hideApplied HideAppliedMode) (total int, explicit int, err error) {
	dupFilter := ""
	if clause := appliedCompanyFilterSQL(hideApplied); clause != "" {
		dupFilter = " AND " + clause
	}
	query := fmt.Sprintf(
		`SELECT COUNT(*), COALESCE(SUM(CASE WHEN queue_rank IS NOT NULL THEN 1 ELSE 0 END), 0)
		 FROM jobs
		 WHERE (status = 'shortlisted' OR (queue_rank IS NOT NULL AND status = 'new'))%s`,
		dupFilter,
	)
	err = s.DB.QueryRow(query).Scan(&total, &explicit)
	return total, explicit, err
}

// ListNextQueue returns open candidate jobs ordered by explicit queue_rank ASC first,
// then remaining shortlisted jobs by score DESC. By default it excludes companies that
// already have an active application (applied, interviewing, or offer).
func (s *Store) ListNextQueue(limit int, includeActiveCompanyDups bool) ([]model.JobRow, error) {
	mode := HideAppliedActive
	if includeActiveCompanyDups {
		mode = HideAppliedNone
	}
	return s.ListNextQueueWithFilter(limit, mode)
}

// ListNextQueueWithFilter returns open candidate jobs ordered by explicit queue_rank ASC first,
// then remaining shortlisted jobs by score DESC, applying the given applied-company exclusion mode.
func (s *Store) ListNextQueueWithFilter(limit int, hideApplied HideAppliedMode) ([]model.JobRow, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 500 {
		limit = 500
	}
	dupFilter := ""
	if clause := appliedCompanyFilterSQL(hideApplied); clause != "" {
		dupFilter = " AND " + clause
	}
	query := fmt.Sprintf(
		`SELECT %s FROM jobs
		 WHERE (status = 'shortlisted' OR (queue_rank IS NOT NULL AND status = 'new'))%s
		 ORDER BY (queue_rank IS NULL) ASC, queue_rank ASC, (score IS NULL) ASC, score DESC, first_seen DESC, id DESC
		 LIMIT ?`,
		jobSelectColumns, dupFilter,
	)
	rows, err := s.DB.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.JobRow{}
	for rows.Next() {
		j, err := ScanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// SetQueue replaces the explicit queue order with the given job IDs (1..N),
// promoting any 'new' job in the list to 'shortlisted'.
func (s *Store) SetQueue(ids []int64) (int, error) {
	now := NowISO()
	count := 0
	err := s.WithTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE jobs SET queue_rank = NULL WHERE queue_rank IS NOT NULL"); err != nil {
			return err
		}
		seen := make(map[int64]bool, len(ids))
		rank := 1
		for _, id := range ids {
			if id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			var status string
			if err := tx.QueryRow("SELECT status FROM jobs WHERE id = ?", id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: #%d", ErrNotFound, id)
			} else if err != nil {
				return err
			}
			nextStatus := status
			if model.Status(status) == model.StatusNew {
				nextStatus = string(model.StatusShortlisted)
			}
			if _, err := tx.Exec(
				"UPDATE jobs SET queue_rank = ?, status = ?, updated_at = ? WHERE id = ?",
				rank, nextStatus, now, id,
			); err != nil {
				return err
			}
			if nextStatus != status {
				_ = AddEventTx(tx, id, "status", "cli", fmt.Sprintf("%s → %s — added to queue (#%d)", status, nextStatus, rank))
			}
			rank++
			count++
		}
		return nil
	})
	return count, err
}

// AddToQueue appends (or prepends when top=true) job IDs to the explicit queue.
func (s *Store) AddToQueue(ids []int64, top bool) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	rows, err := s.DB.Query("SELECT id FROM jobs WHERE queue_rank IS NOT NULL ORDER BY queue_rank ASC, id ASC")
	if err != nil {
		return 0, err
	}
	var existing []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		existing = append(existing, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	inNew := make(map[int64]bool, len(ids))
	for _, id := range ids {
		inNew[id] = true
	}
	var filtered []int64
	for _, id := range existing {
		if !inNew[id] {
			filtered = append(filtered, id)
		}
	}
	var combined []int64
	if top {
		combined = append(combined, ids...)
		combined = append(combined, filtered...)
	} else {
		combined = append(combined, filtered...)
		combined = append(combined, ids...)
	}
	return s.SetQueue(combined)
}

// RemoveFromQueue clears queue_rank on the given job IDs (or all queued jobs if ids is empty).
func (s *Store) RemoveFromQueue(ids []int64) error {
	return s.WithTx(func(tx *sql.Tx) error {
		if len(ids) == 0 {
			_, err := tx.Exec("UPDATE jobs SET queue_rank = NULL WHERE queue_rank IS NOT NULL")
			return err
		}
		for _, id := range ids {
			if _, err := tx.Exec("UPDATE jobs SET queue_rank = NULL WHERE id = ?", id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) GetStats() (model.PipelineStats, error) {
	rawCounts, err := s.StatusCounts()
	if err != nil {
		return model.PipelineStats{}, err
	}
	counts := make(map[model.Status]int, len(model.AllStatuses))
	for _, st := range model.AllStatuses {
		counts[st] = 0
	}
	total := 0
	for k, v := range rawCounts {
		if model.IsValidStatus(k) {
			counts[model.Status(k)] = v
		}
		total += v
	}
	since7d := time.Now().UTC().AddDate(0, 0, -7).Format("2006-01-02T15:04:05.000Z")
	var applied7d, added7d, triaged int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE applied_at >= ?", since7d).Scan(&applied7d); err != nil {
		return model.PipelineStats{}, err
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE first_seen >= ?", since7d).Scan(&added7d); err != nil {
		return model.PipelineStats{}, err
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE score IS NOT NULL").Scan(&triaged); err != nil {
		return model.PipelineStats{}, err
	}
	var avg sql.NullFloat64
	if err := s.DB.QueryRow("SELECT AVG(score) FROM jobs WHERE status = 'shortlisted' AND score IS NOT NULL").Scan(&avg); err != nil {
		return model.PipelineStats{}, err
	}
	var avgPtr *int
	if avg.Valid {
		v := int(math.Round(avg.Float64))
		avgPtr = &v
	}
	var actionableInbox int
	_ = s.DB.QueryRow("SELECT COUNT(*) FROM inbox_items WHERE action_state = 'open'").Scan(&actionableInbox)
	queueCount, explicitQueueCount, _ := s.CountNextQueue(false)
	return model.PipelineStats{
		Counts:             counts,
		Total:              total,
		AppliedLast7Days:   applied7d,
		AddedLast7Days:     added7d,
		TriagedCount:       triaged,
		AvgShortlistScore:  avgPtr,
		ActionableInbox:    actionableInbox,
		QueueCount:         queueCount,
		ExplicitQueueCount: explicitQueueCount,
	}, nil
}

func scanInboxItemRow(sc rowScanner) (model.InboxItem, error) {
	var it model.InboxItem
	var jobStatus string
	var archivedInt, hasEmailInt int
	if err := sc.Scan(
		&it.ID, &it.MessageHash, &it.JobID, &it.Company, &it.Title, &jobStatus,
		&it.Label, &it.Confidence, &it.Evidence, &it.ReceivedAt, &archivedInt, &hasEmailInt, &it.MatchedVia, &it.ActionState, &it.CreatedAt, &it.ResolvedAt,
	); err != nil {
		return model.InboxItem{}, err
	}
	it.JobStatus = model.Status(jobStatus)
	it.Archived = archivedInt != 0
	it.HasEmail = hasEmailInt != 0
	return it, nil
}

const inboxItemSelectSQL = `SELECT i.id, i.message_hash, i.job_id, i.company, i.title, COALESCE(j.status, 'applied'),
	                   i.label, i.confidence, i.evidence, i.received_at, i.archived,
	                   CASE WHEN i.encrypted_email IS NOT NULL THEN 1 ELSE 0 END,
	                   COALESCE(i.matched_via, ''),
	                   i.action_state, i.created_at, i.resolved_at
	            FROM inbox_items i
	            LEFT JOIN jobs j ON j.id = i.job_id`

func (s *Store) ListInboxItems(actionState string, limit int) ([]model.InboxItem, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var rows *sql.Rows
	var err error
	if actionState == "open" {
		rows, err = s.DB.Query(inboxItemSelectSQL+" WHERE i.action_state = 'open' ORDER BY i.received_at DESC, i.id DESC LIMIT ?", limit)
	} else if actionState == "handled" {
		rows, err = s.DB.Query(inboxItemSelectSQL+" WHERE i.action_state != 'open' ORDER BY i.received_at DESC, i.id DESC LIMIT ?", limit)
	} else {
		rows, err = s.DB.Query(inboxItemSelectSQL+" ORDER BY i.received_at DESC, i.id DESC LIMIT ?", limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.InboxItem{}
	for rows.Next() {
		it, err := scanInboxItemRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) ListJobInboxItems(jobID int64) ([]model.InboxItem, error) {
	rows, err := s.DB.Query(inboxItemSelectSQL+" WHERE i.job_id = ? ORDER BY i.received_at DESC, i.id DESC LIMIT 100", jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.InboxItem{}
	for rows.Next() {
		it, err := scanInboxItemRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

type InboxEmailRecord struct {
	Item           model.InboxItem
	EncryptedEmail []byte
}

func (s *Store) GetInboxItemEmail(id int64) (*InboxEmailRecord, error) {
	row := s.DB.QueryRow(
		`SELECT i.id, i.message_hash, i.job_id, i.company, i.title, COALESCE(j.status, 'applied'),
		        i.label, i.confidence, i.evidence, i.received_at, i.archived,
		        CASE WHEN i.encrypted_email IS NOT NULL THEN 1 ELSE 0 END,
		        COALESCE(i.matched_via, ''),
		        i.action_state, i.created_at, i.resolved_at, i.encrypted_email
		 FROM inbox_items i LEFT JOIN jobs j ON j.id = i.job_id WHERE i.id = ?`, id,
	)
	var it model.InboxItem
	var jobStatus string
	var archivedInt, hasEmailInt int
	var blob []byte
	err := row.Scan(
		&it.ID, &it.MessageHash, &it.JobID, &it.Company, &it.Title, &jobStatus,
		&it.Label, &it.Confidence, &it.Evidence, &it.ReceivedAt, &archivedInt, &hasEmailInt, &it.MatchedVia,
		&it.ActionState, &it.CreatedAt, &it.ResolvedAt, &blob,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it.JobStatus = model.Status(jobStatus)
	it.Archived = archivedInt != 0
	it.HasEmail = hasEmailInt != 0
	return &InboxEmailRecord{Item: it, EncryptedEmail: blob}, nil
}

func (s *Store) ListInboxItemEmails(limit int) ([]InboxEmailRecord, error) {
	return s.listInboxEmailsWhere("i.encrypted_email IS NOT NULL", limit)
}

// ListAliasInboxEmails returns ONLY encrypted emails matched via a job-specific alias address.
func (s *Store) ListAliasInboxEmails(actionState string, limit int) ([]InboxEmailRecord, error) {
	where := "i.encrypted_email IS NOT NULL AND i.matched_via = 'alias'"
	if actionState == "open" {
		where += " AND i.action_state = 'open'"
	} else if actionState == "handled" {
		where += " AND i.action_state != 'open'"
	}
	return s.listInboxEmailsWhere(where, limit)
}

func (s *Store) listInboxEmailsWhere(where string, limit int) ([]InboxEmailRecord, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.DB.Query(
		`SELECT i.id, i.message_hash, i.job_id, i.company, i.title, COALESCE(j.status, 'applied'),
		        i.label, i.confidence, i.evidence, i.received_at, i.archived,
		        CASE WHEN i.encrypted_email IS NOT NULL THEN 1 ELSE 0 END,
		        COALESCE(i.matched_via, ''),
		        i.action_state, i.created_at, i.resolved_at, i.encrypted_email
		 FROM inbox_items i LEFT JOIN jobs j ON j.id = i.job_id
		 WHERE `+where+`
		 ORDER BY i.received_at DESC, i.id DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboxEmailRecord
	for rows.Next() {
		var it model.InboxItem
		var jobStatus string
		var archivedInt, hasEmailInt int
		var blob []byte
		if err := rows.Scan(
			&it.ID, &it.MessageHash, &it.JobID, &it.Company, &it.Title, &jobStatus,
			&it.Label, &it.Confidence, &it.Evidence, &it.ReceivedAt, &archivedInt, &hasEmailInt, &it.MatchedVia,
			&it.ActionState, &it.CreatedAt, &it.ResolvedAt, &blob,
		); err != nil {
			return nil, err
		}
		it.JobStatus = model.Status(jobStatus)
		it.Archived = archivedInt != 0
		it.HasEmail = hasEmailInt != 0
		out = append(out, InboxEmailRecord{Item: it, EncryptedEmail: blob})
	}
	return out, rows.Err()
}

func (s *Store) UpdateInboxItemClassification(id int64, label, confidence, evidence, actionState string) error {
	now := NowISO()
	var resolvedAt any
	if actionState != "open" {
		resolvedAt = now
	}
	_, err := s.DB.Exec(
		`UPDATE inbox_items
		 SET label = ?, confidence = ?, evidence = ?, action_state = ?, resolved_at = ?
		 WHERE id = ?`,
		label, confidence, evidence, actionState, resolvedAt, id,
	)
	if err == nil {
		s.NotifyWrite()
	}
	return err
}

func (s *Store) ResolveInboxItem(id int64, actionState string, jobStatus model.Status) (*model.InboxItem, error) {
	if actionState != "open" && actionState != "done" && actionState != "dismissed" {
		return nil, fmt.Errorf("invalid actionState %q", actionState)
	}
	if jobStatus != "" && !model.IsValidStatus(string(jobStatus)) {
		return nil, fmt.Errorf("unknown status %q", jobStatus)
	}
	now := NowISO()
	var jobID int64
	err := s.WithTx(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT job_id FROM inbox_items WHERE id = ?", id).Scan(&jobID); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: inbox item #%d", ErrNotFound, id)
		} else if err != nil {
			return err
		}
		var resolvedAt any
		if actionState != "open" {
			resolvedAt = now
		}
		if _, err := tx.Exec(
			"UPDATE inbox_items SET action_state = ?, resolved_at = ? WHERE id = ?",
			actionState, resolvedAt, id,
		); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if jobStatus != "" && jobID > 0 {
		if err := s.SetStatus(jobID, jobStatus, "you", "from inbox dashboard"); err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	row := s.DB.QueryRow(inboxItemSelectSQL+" WHERE i.id = ?", id)
	it, err := scanInboxItemRow(row)
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Store) ListStaleAppliedJobs(staleDays int, limit int) ([]model.JobRow, error) {
	if staleDays <= 0 {
		staleDays = 14
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -staleDays).Format("2006-01-02T15:04:05.000Z")
	rows, err := s.DB.Query(
		"SELECT "+jobSelectColumns+` FROM jobs
		 WHERE status = 'applied' AND COALESCE(applied_at, updated_at) <= ?
		 ORDER BY COALESCE(applied_at, updated_at) ASC, id ASC LIMIT ?`,
		cutoff, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.JobRow
	for rows.Next() {
		j, err := ScanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

type CreateManualJobInput struct {
	URL            string
	Title          string
	Company        string
	Location       string
	Remote         string
	SalaryMin      *float64
	SalaryMax      *float64
	SalaryCurrency string
	SalaryPeriod   string
	Description    string
	Status         model.Status
}

func (s *Store) CreateManualJob(in CreateManualJobInput) (id int64, merged bool, err error) {
	urlRaw := strings.TrimSpace(in.URL)
	title := normalize.TruncateRunes(strings.TrimSpace(in.Title), 300)
	company := normalize.TruncateRunes(strings.TrimSpace(in.Company), 200)
	if urlRaw == "" || title == "" || company == "" {
		return 0, false, errors.New("url, title, and company are required")
	}
	if normalize.SafeHTTPURL(urlRaw) == "" {
		return 0, false, errors.New("url must be an http(s) URL")
	}

	canonURL := normalize.CanonicalURL(urlRaw)
	companyNorm := normalize.NormCompany(company)
	titleNorm := normalize.NormTitle(title)
	loc := strings.TrimSpace(in.Location)
	if len([]rune(loc)) > 200 {
		loc = string([]rune(loc)[:200])
	}
	locNorm := normalize.NormLocation(loc)
	fp := normalize.Fingerprint(companyNorm, titleNorm, locNorm)

	remote := model.RemoteMode(in.Remote)
	if !model.IsValidRemote(string(remote)) {
		remote = normalize.DetectRemote(loc, title)
	}
	domain := normalize.EmployerDomainFromURL(canonURL)
	desc := strings.TrimSpace(in.Description)
	if len([]rune(desc)) > 40000 {
		desc = string([]rune(desc)[:40000])
	}
	salCur := strings.ToUpper(strings.TrimSpace(in.SalaryCurrency))
	if len(salCur) > 3 {
		salCur = salCur[:3]
	}
	now := NowISO()

	err = s.WithTx(func(tx *sql.Tx) error {
		var existingID int64
		err := tx.QueryRow("SELECT job_id FROM sightings WHERE url = ? LIMIT 1", canonURL).Scan(&existingID)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRow("SELECT id FROM jobs WHERE fingerprint = ? LIMIT 1", fp).Scan(&existingID)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if existingID > 0 {
			_, err = tx.Exec(
				`UPDATE jobs
				 SET last_seen = ?, updated_at = ?,
				     description = COALESCE(description, ?),
				     location = COALESCE(location, ?),
				     salary_min = COALESCE(salary_min, ?),
				     salary_max = COALESCE(salary_max, ?),
				     salary_currency = COALESCE(salary_currency, ?),
				     salary_period = COALESCE(salary_period, ?)
				 WHERE id = ?`,
				now, now, nullStr(desc), nullStr(loc), in.SalaryMin, in.SalaryMax, nullStr(salCur), nullStr(in.SalaryPeriod), existingID,
			)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(
				"INSERT OR IGNORE INTO sightings (job_id, source, url, seen_at) VALUES (?, 'manual', ?, ?)",
				existingID, canonURL, now,
			); err != nil {
				return err
			}
			id = existingID
			merged = true
			return nil
		}

		initStatus := in.Status
		if initStatus == "" {
			initStatus = model.StatusNew
		}
		if !model.IsValidStatus(string(initStatus)) {
			return fmt.Errorf("invalid status %q", initStatus)
		}
		var appliedAt any
		if initStatus == model.StatusApplied {
			appliedAt = now
		}
		res, err := tx.Exec(
			`INSERT INTO jobs (
			   fingerprint, company, company_norm, title, title_norm, location, location_norm, remote, description,
			   salary_min, salary_max, salary_currency, salary_period, company_domain, primary_url,
			   posted_at, first_seen, last_seen, status, applied_at, updated_at
			 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			fp, company, companyNorm, title, titleNorm, nullStr(loc), locNorm, string(remote), nullStr(desc),
			in.SalaryMin, in.SalaryMax, nullStr(salCur), nullStr(in.SalaryPeriod), nullStr(domain), canonURL,
			now, now, now, string(initStatus), appliedAt, now,
		)
		if err != nil {
			return err
		}
		newID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(
			"INSERT OR IGNORE INTO sightings (job_id, source, url, seen_at) VALUES (?, 'manual', ?, ?)",
			newID, canonURL, now,
		); err != nil {
			return err
		}
		if _, err = tx.Exec(
			"INSERT INTO events (job_id, at, kind, actor, detail) VALUES (?, ?, 'status', 'you', ?)",
			newID, now, fmt.Sprintf("added manually (%s)", initStatus),
		); err != nil {
			return err
		}
		id = newID
		merged = false
		return nil
	})
	return id, merged, err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
