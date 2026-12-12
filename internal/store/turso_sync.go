package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	turso "turso.tech/database/tursogo"
)

// SyncResult reports the outcome and local WAL/CDC stats of a Turso sync operation.
type SyncResult struct {
	Pulled       bool   `json:"pulled"`
	Pushed       bool   `json:"pushed"`
	PendingOps   int64  `json:"pendingOps"`
	MainWalBytes int64  `json:"mainWalBytes"`
	LastPullUnix int64  `json:"lastPullUnix"`
	LastPushUnix int64  `json:"lastPushUnix"`
	LocalPath    string `json:"localPath,omitempty"`
}

func resolveTursoSyncPath(defaultDBPath string) string {
	if p := strings.TrimSpace(os.Getenv("JOBHUNT_TURSO_SYNC_PATH")); p != "" {
		return p
	}
	if defaultDBPath != "" && defaultDBPath != ":memory:" {
		if abs, err := filepath.Abs(defaultDBPath); err == nil {
			return filepath.Join(filepath.Dir(abs), "turso-sync.db")
		}
		return filepath.Join(filepath.Dir(defaultDBPath), "turso-sync.db")
	}
	if base := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); base != "" {
		return filepath.Join(base, "jobhunt", "turso-sync.db")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "jobhunt", "turso-sync.db")
	}
	return filepath.Join("data", "turso-sync.db")
}

func isTursoFileLockedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, turso.ErrTursoBusy) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "file is locked by another process") ||
		strings.Contains(msg, "locking error") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database is busy")
}

func openTursoSync(tursoURL, token, defaultDBPath string, readOnly bool) (*Store, error) {
	localPath := resolveTursoSyncPath(defaultDBPath)
	if abs, err := filepath.Abs(localPath); err == nil {
		localPath = abs
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return nil, fmt.Errorf("create turso sync dir: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	bootstrap := true
	syncDB, err := turso.NewTursoSyncDb(ctx, turso.TursoSyncDbConfig{
		Path:             localPath,
		RemoteUrl:        tursoURL,
		AuthToken:        token,
		ClientName:       "jobhunt-go",
		BootstrapIfEmpty: &bootstrap,
		BusyTimeout:      5000,
	})
	if err != nil {
		return nil, fmt.Errorf("open turso sync db: %w", err)
	}
	db, err := syncDB.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect turso sync db: %w", err)
	}
	db.SetMaxOpenConns(1)

	st := &Store{
		DB:       db,
		Backend:  BackendTurso,
		syncDB:   syncDB,
		syncPath: localPath,
		notifyCh: make(chan struct{}, 1),
	}
	if !readOnly {
		if err := st.EnsureSchema(); err != nil {
			db.Close()
			return nil, fmt.Errorf("turso sync schema: %w", err)
		}
	}
	return st, nil
}

// SyncCapable reports whether this store uses a local Turso sync replica.
func (s *Store) SyncCapable() bool {
	return s != nil && s.syncDB != nil
}

// SyncPath returns the local replica file path when SyncCapable() is true.
func (s *Store) SyncPath() string {
	if s == nil {
		return ""
	}
	return s.syncPath
}

// NotifyWrite signals any running background sync loop that local writes should be pushed soon.
func (s *Store) NotifyWrite() {
	if s == nil || s.notifyCh == nil {
		return
	}
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

// SyncStats returns current local CDC/WAL sync statistics without hitting the network.
func (s *Store) SyncStats(ctx context.Context) (SyncResult, error) {
	if !s.SyncCapable() {
		return SyncResult{}, nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	stats, err := s.syncDB.Stats(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	return SyncResult{
		PendingOps:   stats.CdcOperations,
		MainWalBytes: stats.MainWalSize,
		LastPullUnix: stats.LastPullUnixTime,
		LastPushUnix: stats.LastPushUnixTime,
		LocalPath:    s.syncPath,
	}, nil
}

// PushPending pushes local changes to Turso only if there are pending local CDC operations.
func (s *Store) PushPending(ctx context.Context) (bool, error) {
	if !s.SyncCapable() {
		return false, nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	stats, err := s.syncDB.Stats(ctx)
	if err != nil {
		return false, err
	}
	if stats.CdcOperations == 0 {
		return false, nil
	}
	if err := s.syncDB.Push(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// Sync pulls remote changes (rebasing local writes) and/or pushes pending local writes to Turso.
func (s *Store) Sync(ctx context.Context, doPull, doPush bool) (SyncResult, error) {
	if !s.SyncCapable() {
		return SyncResult{}, nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	var res SyncResult
	res.LocalPath = s.syncPath

	if doPull {
		pulled, err := s.syncDB.Pull(ctx)
		if err != nil {
			return res, fmt.Errorf("turso pull: %w", err)
		}
		res.Pulled = pulled
	}
	if doPush {
		stats, err := s.syncDB.Stats(ctx)
		if err != nil {
			return res, fmt.Errorf("turso stats: %w", err)
		}
		if stats.CdcOperations > 0 {
			if err := s.syncDB.Push(ctx); err != nil {
				return res, fmt.Errorf("turso push: %w", err)
			}
			res.Pushed = true
		}
	}
	if stats, err := s.syncDB.Stats(ctx); err == nil {
		res.PendingOps = stats.CdcOperations
		res.MainWalBytes = stats.MainWalSize
		res.LastPullUnix = stats.LastPullUnixTime
		res.LastPushUnix = stats.LastPushUnixTime
	}
	return res, nil
}

// StartBackgroundSync runs periodic pull+push and debounced post-write push in the background
// until ctx is cancelled, performing one final push flush on shutdown.
func (s *Store) StartBackgroundSync(ctx context.Context, interval time.Duration, logger *slog.Logger) (wait func()) {
	if !s.SyncCapable() {
		return func() {}
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)

		runSync := func(reason string, pull, push bool) {
			syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			res, err := s.Sync(syncCtx, pull, push)
			if err != nil {
				if ctx.Err() == nil {
					logger.Warn("background turso sync failed",
						slog.String("reason", reason),
						slog.Any("err", err),
					)
				}
				return
			}
			if res.Pulled || res.Pushed {
				logger.Info("background turso sync complete",
					slog.String("reason", reason),
					slog.Bool("pulled", res.Pulled),
					slog.Bool("pushed", res.Pushed),
					slog.Int64("pending_ops", res.PendingOps),
				)
			}
		}

		// Initial async pull+push so local server starts immediately without blocking.
		runSync("startup", true, true)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		var debounce *time.Timer
		var debounceCh <-chan time.Time

		for {
			select {
			case <-ctx.Done():
				if debounce != nil {
					debounce.Stop()
				}
				flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				pushed, err := s.PushPending(flushCtx)
				cancel()
				if err != nil {
					logger.Warn("final turso push on shutdown failed", slog.Any("err", err))
				} else if pushed {
					logger.Info("flushed pending writes to turso on shutdown")
				}
				return

			case <-s.notifyCh:
				if debounce == nil {
					debounce = time.NewTimer(2 * time.Second)
					debounceCh = debounce.C
				} else {
					if !debounce.Stop() {
						select {
						case <-debounce.C:
						default:
						}
					}
					debounce.Reset(2 * time.Second)
				}

			case <-debounceCh:
				debounceCh = nil
				debounce = nil
				runSync("write", false, true)

			case <-ticker.C:
				runSync("periodic", true, true)
			}
		}
	}()

	return func() { <-done }
}
