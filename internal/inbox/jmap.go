package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/normalize"
)

const (
	FastmailJMAPSessionURL = "https://api.fastmail.com/jmap/session"
	jmapCoreCap            = "urn:ietf:params:jmap:core"
	jmapMailCap            = "urn:ietf:params:jmap:mail"
	jmapUserAgent          = "jobhunt/1.0 (read-only inbox scan)"
)

type JmapMailbox struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type JmapRoutingRecord struct {
	ID         string
	From       Address
	Recipients []Address
}

type JmapMetadataRecord struct {
	ID         string
	Subject    string
	Date       string
	MessageID  string
	MailboxIDs map[string]bool
}

// JmapClient is a tiny JMAP client (RFC 8620/8621).
// It issues Mailbox/get, Email/query, Email/get, and (only when archiving is enabled)
// Email/set update to move matched confirmations/rejections from INBOX to Archive.
// It never destroys/deletes mail, sends mail, or modifies read flags.
type JmapClient struct {
	sessionURL  string
	token       string
	client      *http.Client
	downloadURL string
	apiURL      string
	accountID   string
}

func NewJmapClient(token, sessionURL string) *JmapClient {
	if sessionURL == "" {
		sessionURL = FastmailJMAPSessionURL
	}
	return &JmapClient{
		sessionURL: sessionURL,
		token:      token,
		client:     &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *JmapClient) Connect(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.sessionURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", jmapUserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("JMAP authentication failed (%d) — check FASTMAIL_API_TOKEN", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("JMAP session failed: %s", resp.Status)
	}
	var session struct {
		DownloadURL     string            `json:"downloadUrl"`
		APIURL          string            `json:"apiUrl"`
		PrimaryAccounts map[string]string `json:"primaryAccounts"`
		Accounts        map[string]any    `json:"accounts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		return err
	}
	if session.APIURL == "" {
		return errors.New("JMAP session response missing apiUrl")
	}
	accID := session.PrimaryAccounts[jmapMailCap]
	if accID == "" {
		for k := range session.Accounts {
			accID = k
			break
		}
	}
	if accID == "" {
		return errors.New("JMAP session has no mail account")
	}
	c.downloadURL = session.DownloadURL
	c.apiURL = session.APIURL
	c.accountID = accID
	return nil
}

func (c *JmapClient) call(ctx context.Context, method string, args map[string]any) (map[string]any, error) {
	if method != "Mailbox/get" && method != "Email/query" && method != "Email/get" && method != "Email/set" {
		return nil, fmt.Errorf("JMAP method %q forbidden", method)
	}
	if c.apiURL == "" || c.accountID == "" {
		return nil, errors.New("JmapClient not connected")
	}
	fullArgs := make(map[string]any, len(args)+1)
	fullArgs["accountId"] = c.accountID
	for k, v := range args {
		fullArgs[k] = v
	}
	payload := map[string]any{
		"using":       []string{jmapCoreCap, jmapMailCap},
		"methodCalls": [][]any{{method, fullArgs, "c0"}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", jmapUserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("JMAP authentication failed (%d) — check FASTMAIL_API_TOKEN", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("JMAP %s failed: %s", method, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var parsed struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.MethodResponses) == 0 || len(parsed.MethodResponses[0]) < 2 {
		return nil, fmt.Errorf("JMAP %s: empty methodResponses", method)
	}
	var respName string
	_ = json.Unmarshal(parsed.MethodResponses[0][0], &respName)
	var respData map[string]any
	if err := json.Unmarshal(parsed.MethodResponses[0][1], &respData); err != nil {
		return nil, err
	}
	if respName == "error" {
		return nil, fmt.Errorf("JMAP %s error: %v", method, respData["type"])
	}
	return respData, nil
}

func (c *JmapClient) GetMailboxes(ctx context.Context) ([]JmapMailbox, error) {
	res, err := c.call(ctx, "Mailbox/get", map[string]any{
		"properties": []string{"id", "name", "role"},
	})
	if err != nil {
		return nil, err
	}
	list, _ := res["list"].([]any)
	var out []JmapMailbox
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		if id == "" {
			continue
		}
		name, _ := m["name"].(string)
		role, _ := m["role"].(string)
		out = append(out, JmapMailbox{ID: id, Name: name, Role: role})
	}
	return out, nil
}

func (c *JmapClient) ResolveMailboxFilterFrom(boxes []JmapMailbox, requested []string) (includeIDs []string, excludeIDs []string) {
	var norm []string
	allMode := false
	for _, r := range requested {
		s := strings.ToLower(strings.TrimSpace(r))
		if s == "" {
			continue
		}
		if s == "*" || s == "all" {
			allMode = true
		}
		norm = append(norm, s)
	}
	if len(norm) == 0 || allMode {
		for _, b := range boxes {
			switch b.Role {
			case "trash", "junk", "drafts", "sent":
				excludeIDs = append(excludeIDs, b.ID)
			}
		}
		return nil, excludeIDs
	}
	seen := make(map[string]struct{})
	for _, want := range norm {
		for _, b := range boxes {
			if strings.ToLower(b.Name) == want || strings.ToLower(b.Role) == want {
				if _, ok := seen[b.ID]; !ok {
					seen[b.ID] = struct{}{}
					includeIDs = append(includeIDs, b.ID)
				}
			}
		}
	}
	return includeIDs, nil
}

func (c *JmapClient) ResolveMailboxFilter(ctx context.Context, requested []string) (includeIDs []string, excludeIDs []string, err error) {
	boxes, err := c.GetMailboxes(ctx)
	if err != nil {
		return nil, nil, err
	}
	inc, exc := c.ResolveMailboxFilterFrom(boxes, requested)
	return inc, exc, nil
}

// ResolveArchiveMailboxes finds the inbox and archive mailbox IDs from the account mailbox list.
func ResolveArchiveMailboxes(boxes []JmapMailbox, archiveName string) (inboxID string, archiveID string) {
	wantArchive := strings.ToLower(strings.TrimSpace(archiveName))
	if wantArchive == "" {
		wantArchive = "archive"
	}
	for _, b := range boxes {
		if inboxID == "" && (strings.EqualFold(b.Role, "inbox") || strings.EqualFold(b.Name, "INBOX")) {
			inboxID = b.ID
		}
		if strings.EqualFold(b.Name, wantArchive) {
			archiveID = b.ID
		}
	}
	if archiveID == "" && wantArchive == "archive" {
		for _, b := range boxes {
			if strings.EqualFold(b.Role, "archive") {
				archiveID = b.ID
				break
			}
		}
	}
	return inboxID, archiveID
}

// ArchiveEmails marks the specified email IDs as read ($seen) and moves them out of inboxID into archiveID.
func (c *JmapClient) ArchiveEmails(ctx context.Context, ids []string, inboxID, archiveID string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if inboxID == "" || archiveID == "" {
		return nil, errors.New("cannot archive: inbox or archive mailbox not found")
	}
	var archived []string
	for i := 0; i < len(ids); i += 100 {
		chunk := ids[i:min(i+100, len(ids))]
		updates := make(map[string]any, len(chunk))
		for _, id := range chunk {
			updates[id] = map[string]any{
				"mailboxIds/" + inboxID:   nil,
				"mailboxIds/" + archiveID: true,
				"keywords/$seen":          true,
			}
		}
		res, err := c.call(ctx, "Email/set", map[string]any{
			"update": updates,
		})
		if err != nil {
			return archived, err
		}
		updated, _ := res["updated"].(map[string]any)
		for _, id := range chunk {
			if _, ok := updated[id]; ok {
				archived = append(archived, id)
			}
		}
		if notUpdated, ok := res["notUpdated"].(map[string]any); ok && len(notUpdated) > 0 && len(archived) == 0 {
			return archived, fmt.Errorf("JMAP Email/set rejected %d email(s)", len(notUpdated))
		}
	}
	return archived, nil
}

func (c *JmapClient) QueryEmailIDs(ctx context.Context, since time.Time, includeIDs, excludeIDs []string, maxIDs int) ([]string, error) {
	if maxIDs <= 0 {
		maxIDs = 5000
	}
	conditions := []map[string]any{
		{"after": since.UTC().Format("2006-01-02T15:04:05Z")},
	}
	if len(includeIDs) == 1 {
		conditions = append(conditions, map[string]any{"inMailbox": includeIDs[0]})
	} else if len(includeIDs) > 1 {
		orConds := make([]map[string]any, len(includeIDs))
		for i, id := range includeIDs {
			orConds[i] = map[string]any{"inMailbox": id}
		}
		conditions = append(conditions, map[string]any{"operator": "OR", "conditions": orConds})
	}
	if len(excludeIDs) > 0 {
		notConds := make([]map[string]any, len(excludeIDs))
		for i, id := range excludeIDs {
			notConds[i] = map[string]any{"inMailbox": id}
		}
		conditions = append(conditions, map[string]any{"operator": "NOT", "conditions": notConds})
	}
	var filter map[string]any
	if len(conditions) == 1 {
		filter = conditions[0]
	} else {
		filter = map[string]any{"operator": "AND", "conditions": conditions}
	}

	var ids []string
	pageSize := 500
	position := 0
	for len(ids) < maxIDs {
		lim := min(pageSize, maxIDs-len(ids))
		res, err := c.call(ctx, "Email/query", map[string]any{
			"filter":   filter,
			"sort":     []map[string]any{{"property": "receivedAt", "isAscending": false}},
			"position": position,
			"limit":    lim,
		})
		if err != nil {
			return nil, err
		}
		batchAny, _ := res["ids"].([]any)
		for _, v := range batchAny {
			if s, ok := v.(string); ok {
				ids = append(ids, s)
			}
		}
		if len(batchAny) < pageSize {
			break
		}
		position += len(batchAny)
	}
	return ids, nil
}

func jmapAddresses(raw any) []Address {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var out []Address
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		email, _ := m["email"].(string)
		email = strings.ToLower(strings.TrimSpace(email))
		if email == "" {
			continue
		}
		name, _ := m["name"].(string)
		domain := ""
		if at := strings.LastIndexByte(email, '@'); at >= 0 && at+1 < len(email) {
			domain = email[at+1:]
		}
		out = append(out, Address{Name: strings.TrimSpace(name), Address: email, Domain: domain})
	}
	return out
}

func jmapHeaderAddresses(raw any) []Address {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var out []Address
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, ParseAddresses(s)...)
		}
	}
	return out
}

// FetchRouting fetches routing headers ONLY (Stage 1: never subject, preview, or body).
func (c *JmapClient) FetchRouting(ctx context.Context, ids []string, includeRecipients bool) ([]JmapRoutingRecord, error) {
	props := []string{"id", "from"}
	if includeRecipients {
		props = []string{"id", "from", "to", "header:Delivered-To:all", "header:X-Delivered-To:all"}
	}
	var out []JmapRoutingRecord
	for i := 0; i < len(ids); i += 200 {
		chunk := ids[i:min(i+200, len(ids))]
		res, err := c.call(ctx, "Email/get", map[string]any{"ids": chunk, "properties": props})
		if err != nil {
			return nil, err
		}
		list, _ := res["list"].([]any)
		for _, item := range list {
			e, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id, _ := e["id"].(string)
			if id == "" {
				continue
			}
			var from Address
			if fl := jmapAddresses(e["from"]); len(fl) > 0 {
				from = fl[0]
			}
			var recs []Address
			if includeRecipients {
				recs = append(recs, jmapAddresses(e["to"])...)
				recs = append(recs, jmapHeaderAddresses(e["header:Delivered-To:all"])...)
				recs = append(recs, jmapHeaderAddresses(e["header:X-Delivered-To:all"])...)
			}
			out = append(out, JmapRoutingRecord{ID: id, From: from, Recipients: recs})
		}
	}
	return out, nil
}

// FetchMetadata fetches Subject, receivedAt, Message-ID, and mailboxIds for Stage-1 hits only (Stage 2).
func (c *JmapClient) FetchMetadata(ctx context.Context, ids []string) ([]JmapMetadataRecord, error) {
	var out []JmapMetadataRecord
	for i := 0; i < len(ids); i += 200 {
		chunk := ids[i:min(i+200, len(ids))]
		res, err := c.call(ctx, "Email/get", map[string]any{
			"ids":        chunk,
			"properties": []string{"id", "subject", "receivedAt", "messageId", "mailboxIds"},
		})
		if err != nil {
			return nil, err
		}
		list, _ := res["list"].([]any)
		for _, item := range list {
			e, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id, _ := e["id"].(string)
			if id == "" {
				continue
			}
			subj, _ := e["subject"].(string)
			date, _ := e["receivedAt"].(string)
			var mid string
			if mids, ok := e["messageId"].([]any); ok && len(mids) > 0 {
				mid, _ = mids[0].(string)
			}
			var mbIDs map[string]bool
			if rawMB, ok := e["mailboxIds"].(map[string]any); ok {
				mbIDs = make(map[string]bool, len(rawMB))
				for k, v := range rawMB {
					if b, ok := v.(bool); ok && b {
						mbIDs[k] = true
					}
				}
			}
			out = append(out, JmapMetadataRecord{ID: id, Subject: subj, Date: date, MessageID: mid, MailboxIDs: mbIDs})
		}
	}
	return out, nil
}

// FetchBodies fetches body text and optional HTML ONLY for plausible application mail (Stage 3).
func (c *JmapClient) FetchBodies(ctx context.Context, ids []string, maxBytes int) (map[string]EmailBody, error) {
	if maxBytes <= 0 {
		maxBytes = 150000
	}
	out := make(map[string]EmailBody, len(ids))
	for i := 0; i < len(ids); i += 50 {
		chunk := ids[i:min(i+50, len(ids))]
		res, err := c.call(ctx, "Email/get", map[string]any{
			"ids":                 chunk,
			"properties":          []string{"id", "textBody", "htmlBody", "bodyValues", "bodyStructure", "attachments"},
			"fetchTextBodyValues": true,
			"fetchHTMLBodyValues": true,
			"maxBodyValueBytes":   maxBytes,
		})
		if err != nil {
			return nil, err
		}
		list, _ := res["list"].([]any)
		for _, item := range list {
			e, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id, _ := e["id"].(string)
			if id == "" {
				continue
			}
			bvMap, _ := e["bodyValues"].(map[string]any)
			readParts := func(partsRaw any) string {
				parts, ok := partsRaw.([]any)
				if !ok {
					return ""
				}
				var segs []string
				for _, p := range parts {
					pm, ok := p.(map[string]any)
					if !ok {
						continue
					}
					pid, _ := pm["partId"].(string)
					if pid == "" {
						continue
					}
					if bv, ok := bvMap[pid].(map[string]any); ok {
						if val, ok := bv["value"].(string); ok && val != "" {
							segs = append(segs, val)
						}
					}
				}
				return strings.Join(segs, "\n")
			}
			plain := strings.TrimSpace(readParts(e["textBody"]))
			htmlBody := strings.TrimSpace(readParts(e["htmlBody"]))
			if plain == "" && htmlBody != "" {
				plain = strings.TrimSpace(normalize.HTMLToText(htmlBody))
			}
			calendars, err := c.readCalendars(ctx, e, bvMap, maxBytes)
			if err != nil {
				return nil, err
			}
			out[id] = EmailBody{Text: plain, HTML: htmlBody, Calendars: calendars}
		}
	}
	return out, nil
}

func calendarPart(typ, name string) bool {
	typ, _, _ = strings.Cut(strings.ToLower(typ), ";")
	return typ == "text/calendar" || typ == "application/ics" || typ == "application/icalendar" || strings.HasSuffix(strings.ToLower(name), ".ics")
}

// JMAP can expose a calendar inline or as a separate attachment. Only fetch
// calendar blobs from the authenticated session's download template.
func (c *JmapClient) readCalendars(ctx context.Context, email, values map[string]any, limit int) ([]string, error) {
	var parts []map[string]any
	var walk func(any)
	walk = func(raw any) {
		p, ok := raw.(map[string]any)
		if !ok {
			return
		}
		typ, _ := p["type"].(string)
		name, _ := p["name"].(string)
		if strings.EqualFold(typ, "message/rfc822") {
			return
		}
		if calendarPart(typ, name) {
			parts = append(parts, p)
		}
		subs, _ := p["subParts"].([]any)
		for _, sub := range subs {
			walk(sub)
		}
	}
	walk(email["bodyStructure"])
	attachments, _ := email["attachments"].([]any)
	for _, a := range attachments {
		walk(a)
	}
	seen := map[string]bool{}
	var out []string
	skipped := 0
	for _, p := range parts {
		pid, _ := p["partId"].(string)
		blob, _ := p["blobId"].(string)
		size, _ := p["size"].(float64)
		if size > float64(limit) || len(out) >= 8 {
			continue
		}
		key := blob
		if key == "" {
			key = pid
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		bv, _ := values[pid].(map[string]any)
		if val, ok := bv["value"].(string); ok && val != "" && bv["isTruncated"] != true {
			out = append(out, val)
			continue
		}
		if c.downloadURL == "" || blob == "" {
			continue
		}
		u := strings.NewReplacer("{accountId}", url.PathEscape(c.accountID), "{blobId}", url.PathEscape(blob), "{name}", "invite.ics", "{type}", "text%2Fcalendar").Replace(c.downloadURL)
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			skipped++
			continue
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		client := *c.client
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			skipped++
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			skipped++
			continue
		}
		if len(data) <= limit {
			out = append(out, string(data))
		}
	}
	if skipped > 0 {
		slog.Warn("skipped unavailable calendar attachments", "count", skipped)
	}
	return out, nil
}
