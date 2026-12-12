package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ResolveSocketPath returns the Unix domain socket path paired with the local
// Turso sync replica. Falls back to os.TempDir() if the data directory path
// would exceed Unix sun_path limits (~104-108 bytes).
func ResolveSocketPath(defaultDBPath string) string {
	if p := strings.TrimSpace(os.Getenv("JOBHUNT_SOCKET")); p != "" {
		return p
	}
	syncPath := resolveTursoSyncPath(defaultDBPath)
	dir := filepath.Dir(syncPath)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	candidate := filepath.Join(dir, "jobhunt.sock")
	if len(candidate) <= 95 {
		return candidate
	}
	sum := sha256.Sum256([]byte(dir))
	return filepath.Join(os.TempDir(), fmt.Sprintf("jobhunt-%s.sock", hex.EncodeToString(sum[:8])))
}

type hranaTxSession struct {
	mu       sync.Mutex
	tx       *sql.Tx
	lastUsed time.Time
	mutated  bool
}

type hranaServer struct {
	store *Store
	mu    sync.Mutex
	txs   map[string]*hranaTxSession
}

func newHranaServer(st *Store) *hranaServer {
	return &hranaServer{
		store: st,
		txs:   make(map[string]*hranaTxSession),
	}
}

// HranaHandler serves the subset of Turso's Hrana v2 /v2/pipeline protocol used
// by internal/store/turso.go so multiple local CLI invocations can share a
// single Store (and its open TursoSyncDb handle) over a Unix domain socket.
func (s *Store) HranaHandler() http.Handler {
	return newHranaServer(s)
}

func (h *hranaServer) closeAllTxs() {
	h.mu.Lock()
	txs := h.txs
	h.txs = make(map[string]*hranaTxSession)
	h.mu.Unlock()
	for _, sess := range txs {
		sess.mu.Lock()
		if sess.tx != nil {
			_ = sess.tx.Rollback()
			sess.tx = nil
		}
		sess.mu.Unlock()
	}
}

func (h *hranaServer) reapStaleTxs(maxIdle time.Duration) {
	now := time.Now()
	var expired []*hranaTxSession
	h.mu.Lock()
	for id, sess := range h.txs {
		if now.Sub(sess.lastUsed) > maxIdle {
			expired = append(expired, sess)
			delete(h.txs, id)
		}
	}
	h.mu.Unlock()
	for _, sess := range expired {
		sess.mu.Lock()
		if sess.tx != nil {
			_ = sess.tx.Rollback()
			sess.tx = nil
		}
		sess.mu.Unlock()
	}
}

func (h *hranaServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v2/pipeline" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	h.reapStaleTxs(30 * time.Second)

	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	var req hranaPipelineReq
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	var baton string
	var sess *hranaTxSession
	if req.Baton != nil && *req.Baton != "" {
		baton = *req.Baton
		h.mu.Lock()
		sess = h.txs[baton]
		if sess != nil {
			sess.lastUsed = time.Now()
		}
		h.mu.Unlock()
		if sess == nil {
			writeHranaJSON(w, hranaPipelineResp{
				Results: []hranaResultItem{{
					Type:  "error",
					Error: &hranaError{Code: "STREAM_EXPIRED", Message: "transaction stream not found or expired"},
				}},
			})
			return
		}
		sess.mu.Lock()
		defer sess.mu.Unlock()
	}

	results := make([]hranaResultItem, 0, len(req.Requests))
	closed := false
	notifyWrite := false

	for _, item := range req.Requests {
		switch item.Type {
		case "close":
			closed = true
			if sess != nil {
				if sess.tx != nil {
					_ = sess.tx.Rollback()
					sess.tx = nil
				}
				h.mu.Lock()
				delete(h.txs, baton)
				h.mu.Unlock()
				baton = ""
				sess = nil
			}
			results = append(results, hranaResultItem{
				Type:     "ok",
				Response: &hranaRespEnvelope{Type: "close"},
			})

		case "execute":
			if item.Stmt == nil {
				results = append(results, hranaResultItem{
					Type:  "error",
					Error: &hranaError{Code: "INVALID_REQUEST", Message: "missing stmt"},
				})
				continue
			}
			stmtSQL := strings.TrimSpace(item.Stmt.SQL)
			upper := strings.ToUpper(stmtSQL)

			switch {
			case upper == "BEGIN" || upper == "BEGIN IMMEDIATE" || upper == "BEGIN DEFERRED" || upper == "BEGIN EXCLUSIVE":
				if sess != nil {
					results = append(results, hranaResultItem{
						Type:  "error",
						Error: &hranaError{Code: "TX_ERROR", Message: "nested transaction not supported"},
					})
					continue
				}
				tx, txErr := h.store.DB.BeginTx(context.Background(), nil)
				if txErr != nil {
					results = append(results, hranaResultItem{
						Type:  "error",
						Error: &hranaError{Code: "SQL_ERROR", Message: txErr.Error()},
					})
					continue
				}
				baton = randomBaton()
				sess = &hranaTxSession{tx: tx, lastUsed: time.Now()}
				sess.mu.Lock()
				defer sess.mu.Unlock()
				h.mu.Lock()
				h.txs[baton] = sess
				h.mu.Unlock()
				results = append(results, hranaResultItem{
					Type:     "ok",
					Response: &hranaRespEnvelope{Type: "execute", Result: &hranaExecResult{}},
				})

			case upper == "COMMIT":
				if sess == nil || sess.tx == nil {
					results = append(results, hranaResultItem{
						Type:  "error",
						Error: &hranaError{Code: "TX_ERROR", Message: "no active transaction"},
					})
					continue
				}
				commitErr := sess.tx.Commit()
				mutated := sess.mutated
				sess.tx = nil
				h.mu.Lock()
				delete(h.txs, baton)
				h.mu.Unlock()
				baton = ""
				if commitErr != nil {
					results = append(results, hranaResultItem{
						Type:  "error",
						Error: &hranaError{Code: "SQL_ERROR", Message: commitErr.Error()},
					})
					continue
				}
				if mutated {
					notifyWrite = true
				}
				results = append(results, hranaResultItem{
					Type:     "ok",
					Response: &hranaRespEnvelope{Type: "execute", Result: &hranaExecResult{}},
				})

			case upper == "ROLLBACK":
				if sess != nil && sess.tx != nil {
					_ = sess.tx.Rollback()
					sess.tx = nil
					h.mu.Lock()
					delete(h.txs, baton)
					h.mu.Unlock()
					baton = ""
				}
				results = append(results, hranaResultItem{
					Type:     "ok",
					Response: &hranaRespEnvelope{Type: "execute", Result: &hranaExecResult{}},
				})

			default:
				args, decErr := decodeHranaArgs(item.Stmt.Args)
				if decErr != nil {
					results = append(results, hranaResultItem{
						Type:  "error",
						Error: &hranaError{Code: "ARG_ERROR", Message: decErr.Error()},
					})
					continue
				}
				var execRes *hranaExecResult
				var mutated bool
				var execErr error
				if sess != nil && sess.tx != nil {
					execRes, mutated, execErr = runHranaStmt(r.Context(), sess.tx, stmtSQL, args)
					if execErr == nil && mutated {
						sess.mutated = true
					}
				} else {
					execRes, mutated, execErr = runHranaStmt(r.Context(), h.store.DB, stmtSQL, args)
					if execErr == nil && mutated {
						notifyWrite = true
					}
				}
				if execErr != nil {
					results = append(results, hranaResultItem{
						Type:  "error",
						Error: &hranaError{Code: "SQL_ERROR", Message: execErr.Error()},
					})
					continue
				}
				results = append(results, hranaResultItem{
					Type:     "ok",
					Response: &hranaRespEnvelope{Type: "execute", Result: execRes},
				})
			}

		default:
			results = append(results, hranaResultItem{
				Type:  "error",
				Error: &hranaError{Code: "UNSUPPORTED", Message: "unsupported request type " + item.Type},
			})
		}
	}

	if notifyWrite {
		h.store.NotifyWrite()
	}

	var batonPtr *string
	if !closed && baton != "" {
		b := baton
		batonPtr = &b
	}
	writeHranaJSON(w, hranaPipelineResp{
		Baton:   batonPtr,
		Results: results,
	})
}

type sqlRunner interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func runHranaStmt(ctx context.Context, runner sqlRunner, query string, args []any) (*hranaExecResult, bool, error) {
	if isQuerySQL(query) {
		rows, err := runner.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, false, err
		}
		defer rows.Close()

		colNames, err := rows.Columns()
		if err != nil {
			return nil, false, err
		}
		colTypes, _ := rows.ColumnTypes()
		cols := make([]hranaCol, len(colNames))
		for i, name := range colNames {
			n := name
			cols[i].Name = &n
			if i < len(colTypes) {
				if dt := colTypes[i].DatabaseTypeName(); dt != "" {
					d := dt
					cols[i].Type = &d
				}
			}
		}

		outRows := make([][]hranaValue, 0)
		vals := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				return nil, false, err
			}
			row := make([]hranaValue, len(colNames))
			for i, v := range vals {
				row[i] = encodeHranaReturnValue(v)
			}
			outRows = append(outRows, row)
		}
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		return &hranaExecResult{Cols: cols, Rows: outRows}, false, nil
	}

	res, err := runner.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	affected, _ := res.RowsAffected()
	var lastIDPtr *string
	if lastID, err := res.LastInsertId(); err == nil {
		s := strconv.FormatInt(lastID, 10)
		lastIDPtr = &s
	}
	return &hranaExecResult{
		AffectedRowCount: affected,
		LastInsertRowID:  lastIDPtr,
	}, true, nil
}

func decodeHranaArgs(args []hranaValue) ([]any, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make([]any, len(args))
	for i, a := range args {
		v, err := decodeHranaValue(a)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func encodeHranaReturnValue(v any) hranaValue {
	switch x := v.(type) {
	case nil:
		return hranaValue{Type: "null"}
	case int64:
		return hranaValue{Type: "integer", Value: strconv.FormatInt(x, 10)}
	case int:
		return hranaValue{Type: "integer", Value: strconv.FormatInt(int64(x), 10)}
	case int32:
		return hranaValue{Type: "integer", Value: strconv.FormatInt(int64(x), 10)}
	case float64:
		return hranaValue{Type: "float", Value: x}
	case float32:
		return hranaValue{Type: "float", Value: float64(x)}
	case bool:
		if x {
			return hranaValue{Type: "integer", Value: "1"}
		}
		return hranaValue{Type: "integer", Value: "0"}
	case string:
		return hranaValue{Type: "text", Value: x}
	case []byte:
		return hranaValue{Type: "blob", Base64: base64.StdEncoding.EncodeToString(x)}
	case time.Time:
		return hranaValue{Type: "text", Value: x.UTC().Format(time.RFC3339Nano)}
	default:
		return hranaValue{Type: "text", Value: fmt.Sprint(x)}
	}
}

func isQuerySQL(query string) bool {
	s := stripLeadingSQLComments(query)
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	first := strings.ToUpper(fields[0])
	switch first {
	case "SELECT", "PRAGMA", "EXPLAIN", "VALUES":
		return true
	case "WITH":
		upper := strings.ToUpper(s)
		return !strings.Contains(upper, " INSERT ") &&
			!strings.Contains(upper, " UPDATE ") &&
			!strings.Contains(upper, " DELETE ")
	default:
		return strings.Contains(strings.ToUpper(s), " RETURNING ")
	}
}

func stripLeadingSQLComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = s[idx+1:]
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s, "*/"); idx >= 0 {
				s = s[idx+2:]
				continue
			}
			return ""
		}
		return s
	}
}

func randomBaton() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func writeHranaJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// ServeUnixSocket starts a local-only (0600) Unix domain socket exposing this
// Store over Hrana v2 so other local `jobhunt` processes can share the same
// open TursoSyncDb handle without lock contention.
func (s *Store) ServeUnixSocket(sockPath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o755); err != nil {
		return nil, fmt.Errorf("create socket dir: %w", err)
	}
	if _, err := os.Stat(sockPath); err == nil {
		conn, dialErr := net.DialTimeout("unix", sockPath, 250*time.Millisecond)
		if dialErr == nil {
			conn.Close()
			return nil, fmt.Errorf("socket %s is already served by another process", sockPath)
		}
		_ = os.Remove(sockPath)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		ln.Close()
		_ = os.Remove(sockPath)
		return nil, fmt.Errorf("chmod unix socket: %w", err)
	}

	h := newHranaServer(s)
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(ctx)
			cancel()
			h.closeAllTxs()
			_ = os.Remove(sockPath)
		})
	}
	return cleanup, nil
}

func openUnixSocketStore(sockPath string, readOnly bool) (*Store, error) {
	if _, err := os.Stat(sockPath); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "unix", Path: sockPath}
	db, err := sql.Open(tursoDriverName, u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	err = db.PingContext(ctx)
	cancel()
	if err != nil {
		db.Close()
		return nil, err
	}
	st := &Store{DB: db, Backend: BackendTurso}
	if !readOnly {
		// The hosting CRM already ran EnsureSchema() on startup; skip redundant DDL.
	}
	return st, nil
}
