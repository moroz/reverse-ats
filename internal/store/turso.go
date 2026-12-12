package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const tursoDriverName = "jobhunt_turso_hrana"

func init() {
	sql.Register(tursoDriverName, &tursoDriver{})
}

type tursoDriver struct{}

func (d *tursoDriver) Open(dsn string) (driver.Conn, error) {
	c, err := d.OpenConnector(dsn)
	if err != nil {
		return nil, err
	}
	return c.Connect(context.Background())
}

func (d *tursoDriver) OpenConnector(dsn string) (driver.Connector, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid turso url: %w", err)
	}
	q := u.Query()
	token := q.Get("authToken")
	q.Del("authToken")
	u.RawQuery = q.Encode()

	switch strings.ToLower(u.Scheme) {
	case "libsql":
		u.Scheme = "https"
	case "https", "http":
		// keep as-is
	case "unix":
		sockPath := u.Path
		if sockPath == "" {
			return nil, errors.New("unix turso URL requires a socket path")
		}
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, "unix", sockPath)
			},
			MaxIdleConns:    4,
			IdleConnTimeout: 30 * time.Second,
		}
		return &tursoConnector{
			baseURL: "http://unix",
			token:   token,
			client:  &http.Client{Transport: tr, Timeout: 30 * time.Second},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported turso URL scheme %q (expected libsql://, https://, http://, or unix://)", u.Scheme)
	}
	baseURL := strings.TrimRight(u.String(), "/")
	return &tursoConnector{
		baseURL: baseURL,
		token:   token,
		client:  &http.Client{Timeout: 30 * time.Second},
	}, nil
}

type tursoConnector struct {
	baseURL string
	token   string
	client  *http.Client
}

func (c *tursoConnector) Connect(_ context.Context) (driver.Conn, error) {
	return &tursoConn{
		baseURL: c.baseURL,
		token:   c.token,
		client:  c.client,
	}, nil
}

func (c *tursoConnector) Driver() driver.Driver {
	return &tursoDriver{}
}

type tursoConn struct {
	baseURL  string
	token    string
	client   *http.Client
	baton    string
	txURL    string
	inTx     bool
	isClosed bool
}

type hranaValue struct {
	Type   string `json:"type"`
	Value  any    `json:"value,omitempty"`
	Base64 string `json:"base64,omitempty"`
}

type hranaStmt struct {
	SQL  string       `json:"sql"`
	Args []hranaValue `json:"args,omitempty"`
}

type hranaReq struct {
	Type string     `json:"type"`
	Stmt *hranaStmt `json:"stmt,omitempty"`
}

type hranaPipelineReq struct {
	Baton    *string    `json:"baton,omitempty"`
	Requests []hranaReq `json:"requests"`
}

type hranaCol struct {
	Name *string `json:"name"`
	Type *string `json:"decltype"`
}

type hranaExecResult struct {
	Cols             []hranaCol     `json:"cols"`
	Rows             [][]hranaValue `json:"rows"`
	AffectedRowCount int64          `json:"affected_row_count"`
	LastInsertRowID  *string        `json:"last_insert_rowid"`
}

type hranaRespEnvelope struct {
	Type   string           `json:"type"`
	Result *hranaExecResult `json:"result,omitempty"`
}

type hranaError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

type hranaResultItem struct {
	Type     string             `json:"type"`
	Response *hranaRespEnvelope `json:"response,omitempty"`
	Error    *hranaError        `json:"error,omitempty"`
}

type hranaPipelineResp struct {
	Baton   *string           `json:"baton"`
	BaseURL *string           `json:"base_url"`
	Results []hranaResultItem `json:"results"`
}

func encodeHranaArgs(args []driver.NamedValue) ([]hranaValue, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make([]hranaValue, len(args))
	for i, a := range args {
		if a.Name != "" {
			return nil, fmt.Errorf("named SQL parameters not supported by turso hrana driver: %s", a.Name)
		}
		switch v := a.Value.(type) {
		case nil:
			out[i] = hranaValue{Type: "null"}
		case int64:
			out[i] = hranaValue{Type: "integer", Value: strconv.FormatInt(v, 10)}
		case float64:
			out[i] = hranaValue{Type: "float", Value: v}
		case bool:
			if v {
				out[i] = hranaValue{Type: "integer", Value: "1"}
			} else {
				out[i] = hranaValue{Type: "integer", Value: "0"}
			}
		case string:
			out[i] = hranaValue{Type: "text", Value: v}
		case []byte:
			out[i] = hranaValue{Type: "blob", Base64: base64.StdEncoding.EncodeToString(v)}
		case time.Time:
			out[i] = hranaValue{Type: "text", Value: v.UTC().Format(time.RFC3339Nano)}
		default:
			out[i] = hranaValue{Type: "text", Value: fmt.Sprint(v)}
		}
	}
	return out, nil
}

func decodeHranaValue(v hranaValue) (driver.Value, error) {
	switch v.Type {
	case "null":
		return nil, nil
	case "integer":
		switch val := v.Value.(type) {
		case string:
			return strconv.ParseInt(val, 10, 64)
		case float64:
			return int64(val), nil
		default:
			return strconv.ParseInt(fmt.Sprint(val), 10, 64)
		}
	case "float":
		switch val := v.Value.(type) {
		case float64:
			return val, nil
		case string:
			return strconv.ParseFloat(val, 64)
		default:
			return nil, fmt.Errorf("unexpected float value %T", v.Value)
		}
	case "text":
		if s, ok := v.Value.(string); ok {
			return s, nil
		}
		return fmt.Sprint(v.Value), nil
	case "blob":
		return base64.StdEncoding.DecodeString(v.Base64)
	default:
		return nil, fmt.Errorf("unknown hrana value type %q", v.Type)
	}
}

func (c *tursoConn) pipeline(ctx context.Context, stmts []hranaStmt, closeStream bool) ([]*hranaExecResult, error) {
	if c.isClosed {
		return nil, driver.ErrBadConn
	}
	reqs := make([]hranaReq, 0, len(stmts)+1)
	for i := range stmts {
		st := stmts[i]
		reqs = append(reqs, hranaReq{Type: "execute", Stmt: &st})
	}
	if closeStream {
		reqs = append(reqs, hranaReq{Type: "close"})
	}
	var batonPtr *string
	if c.baton != "" {
		b := c.baton
		batonPtr = &b
	}
	bodyBytes, err := json.Marshal(hranaPipelineReq{
		Baton:    batonPtr,
		Requests: reqs,
	})
	if err != nil {
		return nil, err
	}

	endpoint := c.baseURL
	if c.txURL != "" {
		endpoint = c.txURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v2/pipeline", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBytes))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("turso HTTP %d: %s", resp.StatusCode, msg)
	}

	var parsed hranaPipelineResp
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("decode turso response: %w", err)
	}

	if closeStream {
		c.baton = ""
		c.txURL = ""
	} else {
		if parsed.Baton != nil {
			c.baton = *parsed.Baton
		}
		if parsed.BaseURL != nil && *parsed.BaseURL != "" {
			c.txURL = strings.TrimRight(*parsed.BaseURL, "/")
		}
	}

	results := make([]*hranaExecResult, 0, len(stmts))
	for i := 0; i < len(parsed.Results) && i < len(stmts); i++ {
		item := parsed.Results[i]
		if item.Type == "error" {
			if item.Error != nil {
				return nil, fmt.Errorf("turso SQL error (%s): %s", item.Error.Code, item.Error.Message)
			}
			return nil, errors.New("turso SQL error")
		}
		if item.Response != nil && item.Response.Result != nil {
			results = append(results, item.Response.Result)
		} else {
			results = append(results, &hranaExecResult{})
		}
	}
	return results, nil
}

func (c *tursoConn) Prepare(query string) (driver.Stmt, error) {
	return &tursoStmt{conn: c, query: query}, nil
}

func (c *tursoConn) Close() error {
	c.isClosed = true
	if c.baton != "" {
		_, _ = c.pipeline(context.Background(), nil, true)
	}
	c.inTx = false
	return nil
}

func (c *tursoConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *tursoConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if c.inTx {
		return nil, errors.New("turso: nested transaction not supported")
	}
	if _, err := c.pipeline(ctx, []hranaStmt{{SQL: "BEGIN IMMEDIATE"}}, false); err != nil {
		return nil, err
	}
	c.inTx = true
	return &tursoTx{conn: c}, nil
}

func (c *tursoConn) Ping(ctx context.Context) error {
	_, err := c.pipeline(ctx, []hranaStmt{{SQL: "SELECT 1"}}, !c.inTx)
	return err
}

func (c *tursoConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if len(args) == 0 {
		stmts := splitSQLStatements(query)
		if len(stmts) > 1 {
			hStmts := make([]hranaStmt, len(stmts))
			for i, s := range stmts {
				hStmts[i] = hranaStmt{SQL: s}
			}
			res, err := c.pipeline(ctx, hStmts, !c.inTx)
			if err != nil {
				return nil, err
			}
			return &tursoResult{res: res[len(res)-1]}, nil
		}
	}
	hArgs, err := encodeHranaArgs(args)
	if err != nil {
		return nil, err
	}
	res, err := c.pipeline(ctx, []hranaStmt{{SQL: query, Args: hArgs}}, !c.inTx)
	if err != nil {
		return nil, err
	}
	return &tursoResult{res: res[0]}, nil
}

func (c *tursoConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	hArgs, err := encodeHranaArgs(args)
	if err != nil {
		return nil, err
	}
	res, err := c.pipeline(ctx, []hranaStmt{{SQL: query, Args: hArgs}}, !c.inTx)
	if err != nil {
		return nil, err
	}
	return &tursoRows{res: res[0]}, nil
}

type tursoTx struct {
	conn *tursoConn
}

func (t *tursoTx) Commit() error {
	t.conn.inTx = false
	_, err := t.conn.pipeline(context.Background(), []hranaStmt{{SQL: "COMMIT"}}, true)
	return err
}

func (t *tursoTx) Rollback() error {
	t.conn.inTx = false
	_, err := t.conn.pipeline(context.Background(), []hranaStmt{{SQL: "ROLLBACK"}}, true)
	return err
}

type tursoStmt struct {
	conn  *tursoConn
	query string
}

func (s *tursoStmt) Close() error  { return nil }
func (s *tursoStmt) NumInput() int { return -1 }

func (s *tursoStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.conn.ExecContext(context.Background(), s.query, valuesToNamed(args))
}

func (s *tursoStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.conn.QueryContext(context.Background(), s.query, valuesToNamed(args))
}

func (s *tursoStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.conn.ExecContext(ctx, s.query, args)
}

func (s *tursoStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.conn.QueryContext(ctx, s.query, args)
}

func valuesToNamed(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, v := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return out
}

type tursoResult struct {
	res *hranaExecResult
}

func (r *tursoResult) LastInsertId() (int64, error) {
	if r.res == nil || r.res.LastInsertRowID == nil || *r.res.LastInsertRowID == "" {
		return 0, nil
	}
	return strconv.ParseInt(*r.res.LastInsertRowID, 10, 64)
}

func (r *tursoResult) RowsAffected() (int64, error) {
	if r.res == nil {
		return 0, nil
	}
	return r.res.AffectedRowCount, nil
}

type tursoRows struct {
	res *hranaExecResult
	idx int
}

func (r *tursoRows) Columns() []string {
	if r.res == nil {
		return nil
	}
	cols := make([]string, len(r.res.Cols))
	for i, c := range r.res.Cols {
		if c.Name != nil {
			cols[i] = *c.Name
		}
	}
	return cols
}

func (r *tursoRows) Close() error { return nil }

func (r *tursoRows) Next(dest []driver.Value) error {
	if r.res == nil || r.idx >= len(r.res.Rows) {
		return io.EOF
	}
	row := r.res.Rows[r.idx]
	r.idx++
	for i := 0; i < len(dest) && i < len(row); i++ {
		val, err := decodeHranaValue(row[i])
		if err != nil {
			return err
		}
		dest[i] = val
	}
	return nil
}

func splitSQLStatements(sqlText string) []string {
	var stmts []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	for i := 0; i < len(sqlText); i++ {
		c := sqlText[i]
		var next byte
		if i+1 < len(sqlText) {
			next = sqlText[i+1]
		}
		if !inSingle && !inDouble && c == '-' && next == '-' {
			for i < len(sqlText) && sqlText[i] != '\n' {
				i++
			}
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		}
		if c == ';' && !inSingle && !inDouble {
			s := strings.TrimSpace(cur.String())
			if s != "" {
				stmts = append(stmts, s)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}
