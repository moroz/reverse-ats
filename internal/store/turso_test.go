package store

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/moroz/reverse-ats/internal/secrets"
)

func TestTursoHranaHTTPDriver(t *testing.T) {
	var mu sync.Mutex
	var executed []string
	var sawAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/pipeline" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		sawAuth = r.Header.Get("Authorization")
		mu.Unlock()

		var req hranaPipelineReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var results []hranaResultItem
		for _, item := range req.Requests {
			if item.Type == "close" {
				results = append(results, hranaResultItem{Type: "ok", Response: &hranaRespEnvelope{Type: "close"}})
				continue
			}
			mu.Lock()
			executed = append(executed, item.Stmt.SQL)
			mu.Unlock()
			switch item.Stmt.SQL {
			case "SELECT status, COUNT(*) FROM jobs GROUP BY status":
				col1, col2 := "status", "n"
				results = append(results, hranaResultItem{
					Type: "ok",
					Response: &hranaRespEnvelope{
						Type: "execute",
						Result: &hranaExecResult{
							Cols: []hranaCol{{Name: &col1}, {Name: &col2}},
							Rows: [][]hranaValue{
								{{Type: "text", Value: "shortlisted"}, {Type: "integer", Value: "5"}},
								{{Type: "text", Value: "applied"}, {Type: "integer", Value: "2"}},
							},
						},
					},
				})
			default:
				rowID := "42"
				results = append(results, hranaResultItem{
					Type: "ok",
					Response: &hranaRespEnvelope{
						Type: "execute",
						Result: &hranaExecResult{
							AffectedRowCount: 1,
							LastInsertRowID:  &rowID,
						},
					},
				})
			}
		}
		baton := "baton-1"
		resp := hranaPipelineResp{Baton: &baton, Results: results}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	t.Setenv("JOBHUNT_DB", "")
	t.Setenv("TURSO_DATABASE_URL", srv.URL)
	t.Setenv("TURSO_AUTH_TOKEN", "test-turso-token")

	st, err := Open(OpenOptions{})
	if err != nil {
		t.Fatalf("Open turso: %v", err)
	}
	defer st.Close()
	if st.Backend != BackendTurso {
		t.Fatalf("expected BackendTurso, got %s", st.Backend)
	}

	counts, err := st.StatusCounts()
	if err != nil {
		t.Fatalf("StatusCounts: %v", err)
	}
	if counts["shortlisted"] != 5 || counts["applied"] != 2 {
		t.Fatalf("unexpected counts: %+v", counts)
	}
	if sawAuth != "Bearer test-turso-token" {
		t.Fatalf("expected Bearer auth header, got %q", sawAuth)
	}

	// Verify transaction sends BEGIN IMMEDIATE -> statement -> COMMIT.
	mu.Lock()
	executed = nil
	mu.Unlock()
	if err := st.WithTx(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO events (job_id, at, kind, actor, detail) VALUES (?, ?, ?, ?, ?)", 1, "2026-12-11T00:00:00Z", "note", "you", "hello")
		return err
	}); err != nil {
		t.Fatalf("WithTx: %v", err)
	}
	if len(executed) < 3 || executed[0] != "BEGIN IMMEDIATE" || executed[len(executed)-1] != "COMMIT" {
		t.Fatalf("unexpected executed SQL sequence: %v", executed)
	}
}

func TestResolveTursoConfigFromKeyringAndEnvPrecedence(t *testing.T) {
	secrets.MockInit()
	t.Setenv("JOBHUNT_NO_KEYRING", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")
	t.Setenv("JOBHUNT_TURSO_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := secrets.Set("TURSO_DATABASE_URL", "libsql://keyring-db.turso.io"); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Set("TURSO_AUTH_TOKEN", "keyring-jwt-token"); err != nil {
		t.Fatal(err)
	}

	u, tok, ok, err := resolveTursoConfig()
	if err != nil || !ok || u != "libsql://keyring-db.turso.io" || tok != "keyring-jwt-token" {
		t.Fatalf("expected Turso config from keyring, got u=%q tok=%q ok=%t err=%v", u, tok, ok, err)
	}

	// Process env takes precedence over keyring.
	t.Setenv("TURSO_DATABASE_URL", "libsql://env-db.turso.io")
	t.Setenv("TURSO_AUTH_TOKEN", "env-jwt-token")
	u, tok, ok, err = resolveTursoConfig()
	if err != nil || !ok || u != "libsql://env-db.turso.io" || tok != "env-jwt-token" {
		t.Fatalf("expected env precedence over keyring, got u=%q tok=%q ok=%t err=%v", u, tok, ok, err)
	}
}
