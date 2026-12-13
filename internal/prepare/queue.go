package prepare

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riversqlite"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"
	_ "modernc.org/sqlite"

	"github.com/moroz/reverse-ats/internal/store"
)

const KindPrepareApplication = "prepare_application"

// PrepareApplicationArgs is the River job payload for background application preparation.
type PrepareApplicationArgs struct {
	JobID int64  `json:"job_id" river:"unique"`
	Mode  string `json:"mode,omitempty" river:"unique"`
}

func (PrepareApplicationArgs) Kind() string { return KindPrepareApplication }

func (PrepareApplicationArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable,
				rivertype.JobStatePending,
				rivertype.JobStateRunning,
				rivertype.JobStateScheduled,
				rivertype.JobStateRetryable,
			},
		},
	}
}

// PrepareApplicationWorker executes PrepareApplicationArgs jobs via Service.PrepareJobWithOptions.
type PrepareApplicationWorker struct {
	river.WorkerDefaults[PrepareApplicationArgs]
	Service *Service
	Logger  *slog.Logger
}

func (w *PrepareApplicationWorker) Timeout(*river.Job[PrepareApplicationArgs]) time.Duration {
	return 5 * time.Minute
}

func (w *PrepareApplicationWorker) Work(ctx context.Context, job *river.Job[PrepareApplicationArgs]) error {
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	mode, err := NormalizeMode(job.Args.Mode)
	if err != nil {
		return river.JobCancel(err)
	}
	logger.Info("starting background application preparation",
		slog.Int64("job_id", job.Args.JobID),
		slog.String("mode", mode),
		slog.Int64("river_job_id", job.ID),
		slog.Int("attempt", job.Attempt),
	)
	res, err := w.Service.PrepareJobWithOptions(ctx, job.Args.JobID, PrepareOptions{Mode: mode})
	if err != nil {
		logger.Error("background application preparation failed",
			slog.Int64("job_id", job.Args.JobID),
			slog.String("mode", mode),
			slog.Int64("river_job_id", job.ID),
			slog.Int("attempt", job.Attempt),
			slog.Any("err", err),
		)
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, ErrUnsupportedProvider) {
			return river.JobCancel(err)
		}
		return err
	}
	logger.Info("completed background application preparation",
		slog.Int64("job_id", job.Args.JobID),
		slog.String("mode", mode),
		slog.Int64("river_job_id", job.ID),
		slog.Bool("closed", res.Closed),
		slog.Int("answers", res.AnswerCount),
		slog.String("ats", res.ATSType),
	)
	return nil
}

// PrepJobStatus is the API view of a River preparation job for a given tracker job.
type PrepJobStatus struct {
	ID          int64   `json:"id"`
	Mode        string  `json:"mode,omitempty"`
	State       string  `json:"state"`
	Attempt     int     `json:"attempt"`
	MaxAttempts int     `json:"maxAttempts"`
	LastError   string  `json:"lastError,omitempty"`
	CreatedAt   string  `json:"createdAt"`
	AttemptedAt *string `json:"attemptedAt,omitempty"`
	FinalizedAt *string `json:"finalizedAt,omitempty"`
}

// EnqueueResult is returned when enqueuing a job preparation task.
type EnqueueResult struct {
	JobID      int64          `json:"jobId"`
	Mode       string         `json:"mode,omitempty"`
	RiverJobID int64          `json:"riverJobId"`
	State      string         `json:"state"`
	Duplicate  bool           `json:"duplicate"`
	PrepJob    *PrepJobStatus `json:"prepJob"`
}

// QueueOptions configures the local SQLite River queue.
type QueueOptions struct {
	RiverDBPath       string
	MaxWorkers        int
	FetchPollInterval time.Duration
	FetchCooldown     time.Duration
	RetryPolicy       river.ClientRetryPolicy
	Logger            *slog.Logger
}

// Queue manages the local-only SQLite River client and PrepareApplicationWorker.
type Queue struct {
	db      *sql.DB
	client  *river.Client[*sql.Tx]
	service *Service
	logger  *slog.Logger
	path    string

	mu      sync.Mutex
	started bool
	closed  bool
}

// OpenRiverDB opens a dedicated local SQLite database for River (never inside turso-sync.db)
// and applies all outstanding River SQLite migrations automatically.
func OpenRiverDB(ctx context.Context, path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("river db path is empty")
	}
	var dsn string
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	} else {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return nil, fmt.Errorf("create river db dir: %w", err)
		}
		u := url.URL{
			Scheme:   "file",
			Path:     filepath.ToSlash(abs),
			RawQuery: "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)",
		}
		dsn = u.String()
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open river sqlite: %w", err)
	}
	// SQLite only allows one writer at a time; MaxOpenConns(1) prevents SQLITE_BUSY under River's concurrent goroutines.
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping river sqlite: %w", err)
	}

	migrator, err := rivermigrate.New(riversqlite.New(db), nil)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("init river migrator: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		db.Close()
		return nil, fmt.Errorf("run river migrations: %w", err)
	}
	return db, nil
}

// NewQueue opens & migrates the local River SQLite DB and constructs a River client
// with PrepareApplicationWorker registered. Call Start(ctx) to begin processing jobs.
func NewQueue(ctx context.Context, svc *Service, opts QueueOptions) (*Queue, error) {
	if svc == nil {
		return nil, errors.New("prepare service is required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	db, err := OpenRiverDB(ctx, opts.RiverDBPath)
	if err != nil {
		return nil, err
	}

	maxWorkers := opts.MaxWorkers
	if maxWorkers <= 0 {
		maxWorkers = 2
	}
	pollInterval := opts.FetchPollInterval
	if pollInterval <= 0 {
		pollInterval = 300 * time.Millisecond
	}
	cooldown := opts.FetchCooldown
	if cooldown <= 0 {
		cooldown = 100 * time.Millisecond
	}

	workers := river.NewWorkers()
	river.AddWorker(workers, &PrepareApplicationWorker{
		Service: svc,
		Logger:  logger,
	})

	client, err := river.NewClient(riversqlite.New(db), &river.Config{
		Logger: logger,
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: maxWorkers},
		},
		Workers:           workers,
		FetchPollInterval: pollInterval,
		FetchCooldown:     cooldown,
		RetryPolicy:       opts.RetryPolicy,
	})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("create river client: %w", err)
	}

	return &Queue{
		db:      db,
		client:  client,
		service: svc,
		logger:  logger,
		path:    opts.RiverDBPath,
	}, nil
}

// Path returns the filesystem path of the local River SQLite DB.
func (q *Queue) Path() string {
	if q == nil {
		return ""
	}
	return q.path
}

// Start starts the background River worker pool.
func (q *Queue) Start(ctx context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		return nil
	}
	if err := q.client.Start(ctx); err != nil {
		return err
	}
	q.started = true
	return nil
}

// Stop gracefully stops the River workers and closes the local River SQLite DB.
func (q *Queue) Stop(ctx context.Context) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil
	}
	wasStarted := q.started
	q.closed = true
	q.mu.Unlock()

	var stopErr error
	if wasStarted {
		stopErr = q.client.Stop(ctx)
	}
	closeErr := q.db.Close()
	if stopErr != nil {
		return stopErr
	}
	return closeErr
}

// Enqueue enqueues a default factual-mode PrepareApplicationArgs job in River.
func (q *Queue) Enqueue(ctx context.Context, jobID int64) (*EnqueueResult, error) {
	return q.EnqueueMode(ctx, jobID, ModeFactual)
}

// EnqueueMode enqueues a PrepareApplicationArgs job in River for the given mode
// ("factual", "essays", "cover_letter", or "full"), deduplicating if an active job with the same
// (jobID, mode) already exists. If an existing job is waiting in retryable backoff,
// it is promoted to run immediately.
func (q *Queue) EnqueueMode(ctx context.Context, jobID int64, mode string) (*EnqueueResult, error) {
	if q == nil || q.client == nil {
		return nil, errors.New("prepare queue is not initialized")
	}
	normMode, err := NormalizeMode(mode)
	if err != nil {
		return nil, err
	}
	res, err := q.client.Insert(ctx, PrepareApplicationArgs{JobID: jobID, Mode: normMode}, nil)
	if err != nil {
		return nil, err
	}
	row := res.Job
	if res.UniqueSkippedAsDuplicate && row != nil && row.State == rivertype.JobStateRetryable {
		if retried, rErr := q.client.JobRetry(ctx, row.ID); rErr == nil && retried != nil {
			row = retried
		}
	}
	status := toPrepJobStatus(row)
	return &EnqueueResult{
		JobID:      jobID,
		Mode:       normMode,
		RiverJobID: row.ID,
		State:      string(row.State),
		Duplicate:  res.UniqueSkippedAsDuplicate,
		PrepJob:    status,
	}, nil
}

var allRiverStates = []rivertype.JobState{
	rivertype.JobStateAvailable,
	rivertype.JobStateCancelled,
	rivertype.JobStateCompleted,
	rivertype.JobStateDiscarded,
	rivertype.JobStatePending,
	rivertype.JobStateRetryable,
	rivertype.JobStateRunning,
	rivertype.JobStateScheduled,
}

// StatusByJobIDs returns the most recent River preparation job status for each requested job ID.
func (q *Queue) StatusByJobIDs(ctx context.Context, jobIDs []int64) (map[int64]*PrepJobStatus, error) {
	out := make(map[int64]*PrepJobStatus)
	if q == nil || q.client == nil || len(jobIDs) == 0 {
		return out, nil
	}
	want := make(map[int64]struct{}, len(jobIDs))
	for _, id := range jobIDs {
		if id > 0 {
			want[id] = struct{}{}
		}
	}
	if len(want) == 0 {
		return out, nil
	}

	params := river.NewJobListParams().
		Kinds(KindPrepareApplication).
		States(allRiverStates...).
		OrderBy(river.JobListOrderByID, river.SortOrderDesc).
		First(500)

	list, err := q.client.JobList(ctx, params)
	if err != nil {
		return nil, err
	}
	for _, row := range list.Jobs {
		var args PrepareApplicationArgs
		if err := json.Unmarshal(row.EncodedArgs, &args); err != nil || args.JobID <= 0 {
			continue
		}
		if _, ok := want[args.JobID]; !ok {
			continue
		}
		if _, already := out[args.JobID]; already {
			continue
		}
		out[args.JobID] = toPrepJobStatus(row)
		if len(out) == len(want) {
			break
		}
	}
	return out, nil
}

// StatusForJob returns the most recent River preparation job status for a single job ID, or nil.
func (q *Queue) StatusForJob(ctx context.Context, jobID int64) (*PrepJobStatus, error) {
	m, err := q.StatusByJobIDs(ctx, []int64{jobID})
	if err != nil {
		return nil, err
	}
	return m[jobID], nil
}

func toPrepJobStatus(row *rivertype.JobRow) *PrepJobStatus {
	if row == nil {
		return nil
	}
	mode := ModeFactual
	var args PrepareApplicationArgs
	if err := json.Unmarshal(row.EncodedArgs, &args); err == nil {
		if m, mErr := NormalizeMode(args.Mode); mErr == nil {
			mode = m
		}
	}
	st := &PrepJobStatus{
		ID:          row.ID,
		Mode:        mode,
		State:       string(row.State),
		Attempt:     row.Attempt,
		MaxAttempts: row.MaxAttempts,
		CreatedAt:   row.CreatedAt.UTC().Format(time.RFC3339),
	}
	if len(row.Errors) > 0 {
		st.LastError = row.Errors[len(row.Errors)-1].Error
	}
	if row.AttemptedAt != nil {
		s := row.AttemptedAt.UTC().Format(time.RFC3339)
		st.AttemptedAt = &s
	}
	if row.FinalizedAt != nil {
		s := row.FinalizedAt.UTC().Format(time.RFC3339)
		st.FinalizedAt = &s
	}
	return st
}
