package inbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/mailcrypto"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/secrets"
	"github.com/moroz/reverse-ats/internal/store"
)

func setCleanInboxEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	secrets.MockInit()
	keys := []string{
		"IMAP_HOST", "IMAP_PORT", "IMAP_TLS", "IMAP_USER", "IMAP_PASSWORD", "IMAP_PASS", "IMAP_MAILBOXES",
		"FASTMAIL_API_TOKEN", "JMAP_TOKEN", "JMAP_SESSION_URL", "JMAP_MAILBOXES",
		"INBOX_PROVIDER", "INBOX_ALIAS_DOMAIN", "INBOX_PLUS_ADDRESS",
		"JOBHUNT_SECRET_KEY_BASE", "SECRET_KEY_BASE",
	}
	for _, k := range keys {
		t.Setenv(k, "")
	}
	for k, v := range vars {
		t.Setenv(k, v)
	}
}

func makeRFC5322(id int, from, subject, body, extra, to string) string {
	if to == "" {
		to = "me@example.com"
	}
	return fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: Mon, 7 Dec 2026 10:00:00 +0100\r\nMessage-ID: <m%d@x>\r\n%s\r\n%s\r\n",
		from, to, subject, id, extra, body)
}

func startFakeImap(t *testing.T, messages []string) (port int, getLog func() []string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var cmdLog []string
	fetchRE := regexp.MustCompile(`(?i)^UID FETCH ([\d,]+) \(UID BODY\.PEEK\[([^\]]*)\](<0\.\d+>)?\)`)
	fieldsRE := regexp.MustCompile(`\((.*)\)`)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte("* OK fake imap ready\r\n"))
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					mu.Lock()
					cmdLog = append(cmdLog, line)
					mu.Unlock()

					parts := strings.SplitN(line, " ", 2)
					if len(parts) < 2 {
						continue
					}
					tag, cmd := parts[0], parts[1]
					upper := strings.ToUpper(cmd)
					switch {
					case strings.HasPrefix(upper, "CAPABILITY"):
						_, _ = fmt.Fprintf(c, "* CAPABILITY IMAP4rev1 AUTH=PLAIN SASL-IR MOVE UIDPLUS\r\n%s OK\r\n", tag)
					case strings.HasPrefix(upper, "LOGIN"):
						_, _ = fmt.Fprintf(c, "%s OK logged in\r\n", tag)
					case strings.HasPrefix(upper, "EXAMINE"):
						_, _ = fmt.Fprintf(c, "* %d EXISTS\r\n%s OK [READ-ONLY] done\r\n", len(messages), tag)
					case strings.HasPrefix(upper, "SELECT"):
						_, _ = fmt.Fprintf(c, "* %d EXISTS\r\n%s OK [READ-WRITE] done\r\n", len(messages), tag)
					case strings.HasPrefix(upper, "UID MOVE"):
						_, _ = fmt.Fprintf(c, "%s OK moved\r\n", tag)
					case strings.HasPrefix(upper, "UID STORE"):
						_, _ = fmt.Fprintf(c, "%s OK stored\r\n", tag)
					case strings.HasPrefix(upper, "UID SEARCH"):
						var ids []string
						for i := range messages {
							ids = append(ids, strconv.Itoa(i+1))
						}
						_, _ = fmt.Fprintf(c, "* SEARCH %s\r\n%s OK\r\n", strings.Join(ids, " "), tag)
					case strings.HasPrefix(upper, "UID FETCH"):
						m := fetchRE.FindStringSubmatch(cmd)
						if m == nil {
							_, _ = fmt.Fprintf(c, "%s BAD\r\n", tag)
							continue
						}
						for _, us := range strings.Split(m[1], ",") {
							uid, _ := strconv.Atoi(us)
							raw := messages[uid-1]
							part := raw
							if strings.HasPrefix(strings.ToUpper(m[2]), "HEADER.FIELDS") {
								fm := fieldsRE.FindStringSubmatch(m[2])
								want := make(map[string]bool)
								for _, f := range strings.Fields(strings.ToLower(fm[1])) {
									want[f] = true
								}
								hdrBlock := strings.SplitN(raw, "\r\n\r\n", 2)[0]
								var kept []string
								for _, l := range strings.Split(hdrBlock, "\r\n") {
									k := strings.ToLower(strings.SplitN(l, ":", 2)[0])
									if want[k] {
										kept = append(kept, l)
									}
								}
								part = strings.Join(kept, "\r\n") + "\r\n\r\n"
							}
							partSuffix := ""
							if m[3] != "" {
								partSuffix = "<0>"
							}
							_, _ = fmt.Fprintf(c, "* %d FETCH (BODY[%s]%s {%d}\r\n%s UID %d)\r\n", uid, m[2], partSuffix, len(part), part, uid)
						}
						_, _ = fmt.Fprintf(c, "%s OK fetch done\r\n", tag)
					case strings.HasPrefix(upper, "LOGOUT"):
						_, _ = fmt.Fprintf(c, "* BYE\r\n%s OK\r\n", tag)
						return
					default:
						_, _ = fmt.Fprintf(c, "%s BAD unsupported\r\n", tag)
					}
				}
			}(conn)
		}
	}()

	return ln.Addr().(*net.TCPAddr).Port, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), cmdLog...)
	}, func() { _ = ln.Close() }
}

func TestMimeAndClassifier(t *testing.T) {
	if got := DecodeWords("=?utf-8?Q?Caf=C3=A9_update?="); got != "Café update" {
		t.Fatalf("DecodeWords = %q", got)
	}
	addr := ParseAddress(`"Acme, Talent" <Careers@Acme.com>`)
	if addr.Name != "Acme, Talent" || addr.Address != "careers@acme.com" || addr.Domain != "acme.com" {
		t.Fatalf("ParseAddress = %+v", addr)
	}
	multipart := []byte("Content-Type: multipart/alternative; boundary=\"b\"\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHello =E2=82=AC world\r\n--b\r\nContent-Type: text/html\r\n\r\n<p>Hello</p>\r\n--b--\r\n")
	if got := strings.TrimSpace(ExtractText(multipart)); got != "Hello € world" {
		t.Fatalf("ExtractText = %q", got)
	}

	if got := Classify("Update", "We have decided to move forward with other candidates.").Label; got != LabelRejected {
		t.Fatalf("EN reject = %s", got)
	}
	if got := Classify("Je sollicitatie", "Helaas hebben we gekozen voor een andere kandidaat.").Label; got != LabelRejected {
		t.Fatalf("NL reject = %s", got)
	}
	ack := Classify("Thank you for applying", "We have received your application for Senior Engineer. Our team will review it and reach out with next steps if there is a fit.")
	if ack.Label != LabelReceived || ack.Confidence != "high" {
		t.Fatalf("ack = %+v", ack)
	}
	inv := Classify("Invitation to interview", "We would love to invite you for an introductory call. Please pick a time that works for you.")
	if inv.Label != LabelNextStep || inv.Confidence != "high" {
		t.Fatalf("invite = %+v", inv)
	}
}

func TestAliasGate(t *testing.T) {
	jobs := []AppliedJob{
		{ID: 1, Company: "ClickHouse", CompanyNorm: "clickhouse", Title: "Senior Engineer", CompanyDomain: "clickhouse.com", AppliedAt: "2026-12-01T10:00:00Z"},
		{ID: 2, Company: "Ashby", CompanyNorm: "ashby", Title: "Product Engineer", CompanyDomain: "ashbyhq.com", AppliedAt: "2026-12-02T10:00:00Z"},
		{ID: 3, Company: "Together AI", CompanyNorm: "together ai", Title: "SWE", CompanyDomain: "together.ai", AppliedAt: "2026-12-07T10:00:00Z"},
	}

	s1 := Stage1(
		ParseAddress("Ashby Recruiting <no-reply@ashbyhq.com>"),
		jobs,
		&Stage1Options{Recipients: ParseAddresses("clickhouse@example.dev"), AliasDomains: []string{"example.dev"}},
	)
	if s1 == nil || s1.Kind != "alias" || !reflect.DeepEqual(s1.JobIDs, []int64{1}) {
		t.Fatalf("expected alias match to ClickHouse, got %+v", s1)
	}
	s2 := Stage2(s1, jobs, "Thank you for applying", "We received your application. Powered by Ashby.")
	if len(s2) != 1 || s2[0].ID != 1 {
		t.Fatalf("stage2 should stay pinned to ClickHouse, got %+v", s2)
	}
	if hit := Stage1(ParseAddress("Bank <alerts@bank.nl>"), jobs, &Stage1Options{Recipients: ParseAddresses("bank@example.dev"), AliasDomains: []string{"example.dev"}}); hit != nil {
		t.Fatalf("unrelated alias must never match, got %+v", hit)
	}

	// Gmail +company subaddressing (with dot-insensitivity & googlemail.com equivalence).
	gHit := Stage1(
		ParseAddress("Ashby Recruiting <no-reply@ashbyhq.com>"),
		jobs,
		&Stage1Options{
			Recipients:    ParseAddresses("a.lice+clickhouse@googlemail.com"),
			PlusAddresses: []string{"alice@gmail.com"},
		},
	)
	if gHit == nil || gHit.Kind != "alias" || !reflect.DeepEqual(gHit.JobIDs, []int64{1}) {
		t.Fatalf("expected Gmail +clickhouse alias match to ClickHouse, got %+v", gHit)
	}
	gTogether := Stage1(
		ParseAddress("Greenhouse <no-reply@greenhouse.io>"),
		jobs,
		&Stage1Options{
			Recipients:    ParseAddresses("alice+together-ai@gmail.com"),
			PlusAddresses: []string{"alice@gmail.com"},
		},
	)
	if gTogether == nil || gTogether.Kind != "alias" || !reflect.DeepEqual(gTogether.JobIDs, []int64{3}) {
		t.Fatalf("expected Gmail +together-ai alias match to Together AI, got %+v", gTogether)
	}
	// Plain alice@gmail.com or unrelated +tag must never match as alias.
	if hit := Stage1(ParseAddress("Bank <alerts@bank.nl>"), jobs, &Stage1Options{
		Recipients:    ParseAddresses("alice@gmail.com, alice+bank@gmail.com"),
		PlusAddresses: []string{"alice@gmail.com"},
	}); hit != nil {
		t.Fatalf("plain or unrelated +tag must never match, got %+v", hit)
	}
}

func TestImapScanPrivacyCanary(t *testing.T) {
	nlSubj := "=?utf-8?B?" + base64.StdEncoding.EncodeToString([]byte("Je sollicitatie bij Globex")) + "?="
	nlBody := base64.StdEncoding.EncodeToString([]byte("Hoi,\r\n\r\nHelaas hebben we besloten om niet verder te gaan met je sollicitatie.\r\n"))
	mailbox := []string{
		makeRFC5322(1, `"Acme Talent" <careers@acme.com>`, "Your application", "Dear candidate, we regret to inform you that we will not be moving forward.", "", ""),
		makeRFC5322(2, "Greenhouse <no-reply@greenhouse.io>", nlSubj, nlBody, "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n", ""),
		makeRFC5322(3, "Mom <mom@gmail.com>", "PRIVATE-CANARY-SUBJECT-1", "PRIVATE-CANARY-BODY-1 unfortunately the recipe is secret", "", ""),
		makeRFC5322(4, "Bank <alerts@bank.nl>", "PRIVATE-CANARY-SUBJECT-2", "PRIVATE-CANARY-BODY-2", "", ""),
		makeRFC5322(5, "LinkedIn <messages-noreply@linkedin.com>", "PRIVATE-CANARY-SUBJECT-3 endorsed you", "PRIVATE-CANARY-BODY-3", "", ""),
		makeRFC5322(6, "Initech HR <jobs@initech.com>", "Next steps", "Hi! We would love to schedule a call with you next week.", "", ""),
		makeRFC5322(7, "Recruiter <bob@umbrella.com>", "PRIVATE-CANARY-SUBJECT-4", "Unfortunately PRIVATE-CANARY-BODY-4", "", ""),
	}

	port, getLog, closeFn := startFakeImap(t, mailbox)
	defer closeFn()

	setCleanInboxEnv(t, map[string]string{
		"IMAP_HOST":               "127.0.0.1",
		"IMAP_PORT":               strconv.Itoa(port),
		"IMAP_TLS":                "false",
		"IMAP_USER":               "me",
		"IMAP_PASSWORD":           `p"w`,
		"JOBHUNT_SECRET_KEY_BASE": "test-secret-key-base-for-imap-privacy-0123456789",
	})

	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "greenhouse", URL: "https://boards.greenhouse.io/acme/jobs/1", Title: "Senior Engineer", Company: "Acme"},
		{Source: "greenhouse", URL: "https://boards.greenhouse.io/globex/jobs/2", Title: "Fullstack Dev", Company: "Globex B.V."},
		{Source: "lever", URL: "https://jobs.lever.co/initech/3", Title: "Staff Engineer", Company: "Initech", CompanyDomain: "initech.com"},
		{Source: "lever", URL: "https://jobs.lever.co/hooli/4", Title: "Engineer", Company: "Hooli"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = st.SetStatus(id, model.StatusApplied, "cli", "")
	}

	res, err := Scan(context.Background(), st, ScanOptions{SinceDays: 30})
	if err != nil {
		t.Fatal(err)
	}
	outBytes, _ := json.Marshal(res)
	if strings.Contains(string(outBytes), "CANARY") {
		t.Fatalf("privacy leak: CANARY found in output: %s", outBytes)
	}
	if res.Scanned != 7 || len(res.Matches) != 3 {
		t.Fatalf("unexpected scan result: %+v", res)
	}

	// Protocol-level privacy checks:
	logs := getLog()
	uidsFor := func(pat string) []int {
		re := regexp.MustCompile(pat)
		idRE := regexp.MustCompile(`UID FETCH ([\d,]+)`)
		var out []int
		for _, l := range logs {
			if strings.Contains(l, "UID FETCH") && re.MatchString(l) {
				m := idRE.FindStringSubmatch(l)
				for _, s := range strings.Split(m[1], ",") {
					n, _ := strconv.Atoi(s)
					out = append(out, n)
				}
			}
		}
		sort.Ints(out)
		return out
	}
	if got := uidsFor(`HEADER\.FIELDS \(SUBJECT`); !reflect.DeepEqual(got, []int{1, 2, 5, 6}) {
		t.Fatalf("Stage 2 fetched unexpected UIDs: %v", got)
	}
	if got := uidsFor(`BODY\.PEEK\[\]`); !reflect.DeepEqual(got, []int{1, 2, 6}) {
		t.Fatalf("Stage 3 fetched unexpected UIDs: %v", got)
	}
	for _, l := range logs {
		if regexp.MustCompile(`\b(SELECT|STORE|COPY|MOVE|EXPUNGE)\b`).MatchString(l) {
			t.Fatalf("non-read-only IMAP command issued: %s", l)
		}
	}

	j1, _ := st.GetJob(1)
	j2, _ := st.GetJob(2)
	j3, _ := st.GetJob(3)
	if j1.Status != model.StatusRejected || j2.Status != model.StatusRejected || j3.Status != model.StatusApplied {
		t.Fatalf("unexpected statuses: j1=%s j2=%s j3=%s", j1.Status, j2.Status, j3.Status)
	}
}

func TestJmapScanAliasMatchingAndPrivacyCanary(t *testing.T) {
	type fakeEmail struct {
		ID           string
		Mailboxes    map[string]bool
		From         []map[string]string
		To           []map[string]string
		DeliveredTo  []string
		XDeliveredTo []string
		Subject      string
		ReceivedAt   string
		MessageID    []string
		TextBody     string
		HTMLBody     string
	}
	emails := []fakeEmail{
		{
			ID: "M1", Mailboxes: map[string]bool{"mb-archive": true},
			From: []map[string]string{{"name": "Ashby", "email": "no-reply@ashbyhq.com"}},
			To:   []map[string]string{{"name": "Alice", "email": "clickhouse@example.dev"}},
			Subject: "JMAP-CANARY-SUBJ-1 Application received", ReceivedAt: "2026-12-07T09:00:00Z", MessageID: []string{"m1@ashbyhq.com"},
			TextBody: "JMAP-CANARY-BODY-1 Thank you for applying! We have received your application and will be in touch with next steps.",
		},
		{
			ID: "M2", Mailboxes: map[string]bool{"mb-inbox": true},
			From: []map[string]string{{"name": "Recruiting", "email": "no-reply@greenhouse.io"}},
			DeliveredTo: []string{"togetherai@example.dev"},
			Subject: "JMAP-CANARY-SUBJ-2 Intro call", ReceivedAt: "2026-12-08T11:30:00Z", MessageID: []string{"m2@greenhouse.io"},
			HTMLBody: "<p>JMAP-CANARY-BODY-2 Hi! We would love to schedule an interview via https://calendly.com/together/30min.</p>",
		},
		{
			ID: "M3", Mailboxes: map[string]bool{"mb-inbox": true},
			From: []map[string]string{{"name": "Talent", "email": "notifications@recruitee.com"}},
			XDeliveredTo: []string{"saasgroup@example.dev"},
			Subject: "JMAP-CANARY-SUBJ-3 Update", ReceivedAt: "2026-12-09T14:00:00Z", MessageID: []string{"m3@recruitee.com"},
			TextBody: "JMAP-CANARY-BODY-3 Unfortunately we have decided not to move forward with your application.",
		},
		{
			ID: "M4", Mailboxes: map[string]bool{"mb-inbox": true},
			From: []map[string]string{{"name": "Mom", "email": "mom@gmail.com"}},
			To:   []map[string]string{{"name": "Alice", "email": "personal@example.dev"}},
			Subject: "JMAP-PRIVATE-CANARY-SUBJ-4", ReceivedAt: "2026-12-09T15:00:00Z", MessageID: []string{"m4@gmail.com"},
			TextBody: "JMAP-PRIVATE-CANARY-BODY-4 Unfortunately the secret recipe failed",
		},
		{
			ID: "M5", Mailboxes: map[string]bool{"mb-inbox": true},
			From: []map[string]string{{"name": "Hooli", "email": "careers@hooli.com"}},
			To:   []map[string]string{{"name": "Alice", "email": "hooli@example.dev"}},
			Subject: "JMAP-PRIVATE-CANARY-SUBJ-5", ReceivedAt: "2026-12-09T16:00:00Z", MessageID: []string{"m5@hooli.com"},
			TextBody: "JMAP-PRIVATE-CANARY-BODY-5",
		},
		{
			ID: "M6", Mailboxes: map[string]bool{"mb-trash": true},
			From: []map[string]string{{"name": "ClickHouse", "email": "careers@clickhouse.com"}},
			To:   []map[string]string{{"name": "Alice", "email": "clickhouse@example.dev"}},
			Subject: "JMAP-TRASH-CANARY-6", ReceivedAt: "2026-12-09T17:00:00Z", MessageID: []string{"m6@clickhouse.com"},
			TextBody: "JMAP-TRASH-CANARY-6 we regret to inform you",
		},
	}

	type recordedCall struct {
		Method string
		Args   map[string]any
	}
	var mu sync.Mutex
	var calls []recordedCall
	const expectedToken = "fmu1-test-readonly-token"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/jmap/session" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiUrl":          srv.URL + "/jmap/api",
				"primaryAccounts": map[string]string{jmapMailCap: "acc-1"},
				"accounts":        map[string]any{"acc-1": map[string]string{"name": "alice@example.dev"}},
			})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/jmap/api" {
			var body struct {
				MethodCalls [][]json.RawMessage `json:"methodCalls"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			var responses [][]any
			for _, mc := range body.MethodCalls {
				var method, callID string
				var args map[string]any
				_ = json.Unmarshal(mc[0], &method)
				_ = json.Unmarshal(mc[1], &args)
				_ = json.Unmarshal(mc[2], &callID)
				mu.Lock()
				calls = append(calls, recordedCall{Method: method, Args: args})
				mu.Unlock()

				switch method {
				case "Mailbox/get":
					responses = append(responses, []any{"Mailbox/get", map[string]any{
						"accountId": "acc-1",
						"list": []map[string]any{
							{"id": "mb-inbox", "name": "Inbox", "role": "inbox"},
							{"id": "mb-archive", "name": "Archive", "role": "archive"},
							{"id": "mb-trash", "name": "Trash", "role": "trash"},
						},
					}, callID})
				case "Email/query":
					rawFilter, _ := json.Marshal(args["filter"])
					fStr := string(rawFilter)
					var matched []string
					for _, e := range emails {
						for mb := range e.Mailboxes {
							if strings.Contains(fStr, `"`+mb+`"`) {
								matched = append(matched, e.ID)
								break
							}
						}
					}
					responses = append(responses, []any{"Email/query", map[string]any{"accountId": "acc-1", "ids": matched}, callID})
				case "Email/get":
					idsAny, _ := args["ids"].([]any)
					propsAny, _ := args["properties"].([]any)
					props := make(map[string]bool)
					for _, p := range propsAny {
						if ps, ok := p.(string); ok {
							props[ps] = true
						}
					}
					var list []map[string]any
					for _, idAny := range idsAny {
						id, _ := idAny.(string)
						for _, e := range emails {
							if e.ID != id {
								continue
							}
							item := map[string]any{"id": e.ID}
							if props["from"] {
								item["from"] = e.From
							}
							if props["to"] {
								item["to"] = e.To
							}
							if props["header:Delivered-To:all"] {
								item["header:Delivered-To:all"] = e.DeliveredTo
							}
							if props["header:X-Delivered-To:all"] {
								item["header:X-Delivered-To:all"] = e.XDeliveredTo
							}
							if props["subject"] {
								item["subject"] = e.Subject
							}
							if props["receivedAt"] {
								item["receivedAt"] = e.ReceivedAt
							}
							if props["messageId"] {
								item["messageId"] = e.MessageID
							}
							if props["mailboxIds"] {
								item["mailboxIds"] = e.Mailboxes
							}
							if props["bodyValues"] {
								bv := map[string]any{}
								if e.TextBody != "" {
									item["textBody"] = []map[string]string{{"partId": "p1"}}
									bv["p1"] = map[string]string{"value": e.TextBody}
								}
								if e.HTMLBody != "" {
									item["htmlBody"] = []map[string]string{{"partId": "p2"}}
									bv["p2"] = map[string]string{"value": e.HTMLBody}
								}
								item["bodyValues"] = bv
							}
							list = append(list, item)
						}
					}
					responses = append(responses, []any{"Email/get", map[string]any{"accountId": "acc-1", "list": list}, callID})
				case "Email/set":
					upd, _ := args["update"].(map[string]any)
					updated := map[string]any{}
					for id := range upd {
						updated[id] = nil
					}
					responses = append(responses, []any{"Email/set", map[string]any{"accountId": "acc-1", "updated": updated}, callID})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": responses})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	setCleanInboxEnv(t, map[string]string{
		"FASTMAIL_API_TOKEN":      expectedToken,
		"JMAP_SESSION_URL":        srv.URL + "/jmap/session",
		"JOBHUNT_SECRET_KEY_BASE": "test-secret-key-base-for-jmap-privacy-0123456789",
	})

	st, _ := store.OpenMemory()
	defer st.Close()
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/clickhouse/1", Title: "Senior Engineer", Company: "ClickHouse"},
		{Source: "greenhouse", URL: "https://boards.greenhouse.io/togetherai/2", Title: "SWE", Company: "Together AI"},
		{Source: "recruitee", URL: "https://saasgroup.recruitee.com/o/3", Title: "Staff Engineer", Company: "saas.group"},
		{Source: "lever", URL: "https://jobs.lever.co/hooli/4", Title: "Engineer", Company: "Hooli"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = st.SetStatus(id, model.StatusApplied, "cli", "")
	}

	res, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{
			AliasDomain:      "example.dev",
			Mailboxes:        []string{"INBOX", "Archive"},
			AutoInterviewing: true,
		},
		SinceDays: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Provider != "jmap" || !res.AliasMatching || res.Scanned != 5 || len(res.Matches) != 3 {
		t.Fatalf("unexpected JMAP scan result: %+v", res)
	}

	j1, _ := st.GetJob(1)
	j2, _ := st.GetJob(2)
	j3, _ := st.GetJob(3)
	if j1.Status != model.StatusApplied || j2.Status != model.StatusInterviewing || j3.Status != model.StatusRejected {
		t.Fatalf("unexpected statuses: j1=%s j2=%s j3=%s", j1.Status, j2.Status, j3.Status)
	}

	// Privacy canary check across output, DB events, and inbox_items.
	var evDetails []string
	rows, _ := st.DB.Query("SELECT detail FROM events")
	for rows.Next() {
		var d string
		_ = rows.Scan(&d)
		evDetails = append(evDetails, d)
	}
	rows.Close()
	inboxItems, _ := st.ListInboxItems("all", 100)
	combined, _ := json.Marshal(map[string]any{"res": res, "events": evDetails, "inboxItems": inboxItems})
	if strings.Contains(string(combined), "CANARY") || strings.Contains(string(combined), expectedToken) {
		t.Fatalf("privacy leak in JMAP output, events, or inbox_items: %s", combined)
	}
	if len(inboxItems) != 3 {
		t.Fatalf("expected 3 persisted inbox_items, got %d", len(inboxItems))
	}
	openItems, _ := st.ListInboxItems("open", 100)
	if len(openItems) != 1 || openItems[0].Label != string(LabelNextStep) {
		t.Fatalf("expected 1 open actionable item (next_step), got %+v", openItems)
	}

	// Protocol-level JMAP privacy verification.
	var emailGets []recordedCall
	for _, c := range calls {
		if c.Method != "Mailbox/get" && c.Method != "Email/query" && c.Method != "Email/get" {
			t.Fatalf("unexpected JMAP method %s", c.Method)
		}
		if c.Method == "Email/get" {
			emailGets = append(emailGets, c)
		}
	}
	if len(emailGets) != 3 {
		t.Fatalf("expected exactly 3 Email/get stages, got %d", len(emailGets))
	}
	toSortedStrs := func(v any) []string {
		arr, _ := v.([]any)
		out := make([]string, len(arr))
		for i, x := range arr {
			out[i], _ = x.(string)
		}
		sort.Strings(out)
		return out
	}
	if got := toSortedStrs(emailGets[1].Args["ids"]); !reflect.DeepEqual(got, []string{"M1", "M2", "M3"}) {
		t.Fatalf("Stage 2 leaked unrelated IDs: %v", got)
	}
	if got := toSortedStrs(emailGets[2].Args["ids"]); !reflect.DeepEqual(got, []string{"M1", "M2", "M3"}) {
		t.Fatalf("Stage 3 leaked unrelated IDs: %v", got)
	}

	// Re-running deduplicates via inbox_seen.
	res2, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{AliasDomain: "example.dev", Mailboxes: []string{"INBOX", "Archive"}},
		SinceDays:   30,
	})
	if err != nil || len(res2.Matches) != 0 {
		t.Fatalf("expected 0 new matches on rescan, got %+v err=%v", res2, err)
	}
}

func TestArchiveHandledConfirmationsAndRejections(t *testing.T) {
	// 1. IMAP archiving: archives confirmation (#1) + rejection (#2), leaves interview invite (#3) & unrelated (#4) untouched.
	imapMsgs := []string{
		makeRFC5322(1, "Acme <careers@acme.com>", "Application received", "Thank you for applying to Acme. We have received your application.", "", ""),
		makeRFC5322(2, "Globex <careers@globex.com>", "Application update", "We regret to inform you that we will not be moving forward.", "", ""),
		makeRFC5322(3, "Initech <jobs@initech.com>", "Interview invite", "We would love to schedule an interview next week.", "", ""),
		makeRFC5322(4, "Mom <mom@gmail.com>", "PRIVATE-CANARY-SUBJ", "PRIVATE-CANARY-BODY", "", ""),
	}
	port, getLog, closeFn := startFakeImap(t, imapMsgs)
	defer closeFn()

	setCleanInboxEnv(t, map[string]string{
		"IMAP_HOST":               "127.0.0.1",
		"IMAP_PORT":               strconv.Itoa(port),
		"IMAP_TLS":                "false",
		"IMAP_USER":               "me",
		"IMAP_PASSWORD":           "pw",
		"JOBHUNT_SECRET_KEY_BASE": "test-secret-key-base-for-imap-archive-0123456789",
	})

	st, _ := store.OpenMemory()
	defer st.Close()
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "manual", URL: "https://acme.com/jobs/1", Title: "Senior Engineer", Company: "Acme"},
		{Source: "manual", URL: "https://globex.com/jobs/2", Title: "Staff Engineer", Company: "Globex"},
		{Source: "manual", URL: "https://initech.com/jobs/3", Title: "Backend Engineer", Company: "Initech"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = st.SetStatus(id, model.StatusApplied, "cli", "")
	}

	// Dry run must NOT archive or SELECT read-write.
	dryRes, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{ArchiveHandled: true, ArchiveMailbox: "Archive"},
		SinceDays:   30,
		DryRun:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if dryRes.Archived != 0 {
		t.Fatalf("dry run should archive 0, got %d", dryRes.Archived)
	}
	for _, l := range getLog() {
		if strings.Contains(strings.ToUpper(l), "UID MOVE") || strings.Contains(strings.ToUpper(l), "UID STORE") || strings.Contains(strings.ToUpper(l), "SELECT ") {
			t.Fatalf("dry run issued write IMAP command: %s", l)
		}
	}

	// Real run archives ONLY UIDs 1 (received) and 2 (rejected), keeping 3 (next_step) and 4 (unrelated) in INBOX.
	res, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{ArchiveHandled: true, ArchiveMailbox: "Archive"},
		SinceDays:   30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Archived != 2 {
		t.Fatalf("expected 2 archived emails, got %d (%+v)", res.Archived, res.Matches)
	}
	var moveLines, storeLines []string
	for _, l := range getLog() {
		up := strings.ToUpper(l)
		if strings.Contains(up, "UID MOVE") {
			moveLines = append(moveLines, l)
		}
		if strings.Contains(up, "UID STORE") {
			storeLines = append(storeLines, l)
		}
	}
	if len(storeLines) != 1 || !strings.Contains(storeLines[0], `UID STORE 1,2 +FLAGS.SILENT (\Seen)`) {
		t.Fatalf("expected single UID STORE \\Seen for UIDs 1,2 only, got %v", storeLines)
	}
	if len(moveLines) != 1 || !strings.Contains(moveLines[0], `UID MOVE 1,2 "Archive"`) {
		t.Fatalf("expected single UID MOVE for UIDs 1,2 only, got %v", moveLines)
	}
	for _, m := range res.Matches {
		if m.Label == LabelNextStep && m.Archived {
			t.Fatalf("interview invite must stay in INBOX: %+v", m)
		}
		if (m.Label == LabelReceived || m.Label == LabelRejected) && !m.Archived {
			t.Fatalf("expected confirmation/rejection to be archived: %+v", m)
		}
	}

	// 2. JMAP archiving: archives INBOX confirmation (M1) + INBOX rejection (M3), skips already-archived (M4) and interview invite (M2).
	var mu sync.Mutex
	var setCalls []map[string]any
	var jmapSrv *httptest.Server
	jmapSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/jmap/session" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiUrl":          jmapSrv.URL + "/jmap/api",
				"primaryAccounts": map[string]string{jmapMailCap: "acc-1"},
			})
			return
		}
		var body struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var responses [][]any
		for _, mc := range body.MethodCalls {
			var method, callID string
			var args map[string]any
			_ = json.Unmarshal(mc[0], &method)
			_ = json.Unmarshal(mc[1], &args)
			_ = json.Unmarshal(mc[2], &callID)
			switch method {
			case "Mailbox/get":
				responses = append(responses, []any{"Mailbox/get", map[string]any{
					"list": []map[string]any{
						{"id": "mb-inbox", "name": "Inbox", "role": "inbox"},
						{"id": "mb-archive", "name": "Archive", "role": "archive"},
					},
				}, callID})
			case "Email/query":
				responses = append(responses, []any{"Email/query", map[string]any{"ids": []string{"M1", "M2", "M3", "M4"}}, callID})
			case "Email/get":
				propsAny, _ := args["properties"].([]any)
				props := map[string]bool{}
				for _, p := range propsAny {
					if ps, ok := p.(string); ok {
						props[ps] = true
					}
				}
				idsAny, _ := args["ids"].([]any)
				all := map[string]map[string]any{
					"M1": {
						"id": "M1", "from": []map[string]string{{"name": "Acme", "email": "careers@acme.com"}},
						"subject": "Received", "receivedAt": "2026-12-08T10:00:00Z", "messageId": []string{"j1@acme.com"},
						"mailboxIds": map[string]bool{"mb-inbox": true},
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "Thank you for applying. We have received your application."}},
					},
					"M2": {
						"id": "M2", "from": []map[string]string{{"name": "Initech", "email": "jobs@initech.com"}},
						"subject": "Interview", "receivedAt": "2026-12-08T11:00:00Z", "messageId": []string{"j2@initech.com"},
						"mailboxIds": map[string]bool{"mb-inbox": true},
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "We would love to schedule an interview next week."}},
					},
					"M3": {
						"id": "M3", "from": []map[string]string{{"name": "Globex", "email": "careers@globex.com"}},
						"subject": "Update", "receivedAt": "2026-12-08T12:00:00Z", "messageId": []string{"j3@globex.com"},
						"mailboxIds": map[string]bool{"mb-inbox": true},
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "We regret to inform you that we will not be moving forward."}},
					},
					"M4": {
						"id": "M4", "from": []map[string]string{{"name": "Acme", "email": "careers@acme.com"}},
						"subject": "Already archived", "receivedAt": "2026-12-07T10:00:00Z", "messageId": []string{"j4@acme.com"},
						"mailboxIds": map[string]bool{"mb-archive": true},
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "We have received your application."}},
					},
				}
				var list []map[string]any
				for _, idAny := range idsAny {
					id, _ := idAny.(string)
					if src, ok := all[id]; ok {
						item := map[string]any{"id": id}
						for k := range props {
							if v, exists := src[k]; exists {
								item[k] = v
							}
						}
						list = append(list, item)
					}
				}
				responses = append(responses, []any{"Email/get", map[string]any{"list": list}, callID})
			case "Email/set":
				mu.Lock()
				setCalls = append(setCalls, args)
				mu.Unlock()
				upd, _ := args["update"].(map[string]any)
				updated := map[string]any{}
				for id := range upd {
					updated[id] = nil
				}
				responses = append(responses, []any{"Email/set", map[string]any{"updated": updated}, callID})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": responses})
	}))
	defer jmapSrv.Close()

	setCleanInboxEnv(t, map[string]string{
		"FASTMAIL_API_TOKEN":      "rw-token",
		"JMAP_SESSION_URL":        jmapSrv.URL + "/jmap/session",
		"JOBHUNT_SECRET_KEY_BASE": "test-secret-key-base-for-jmap-archive-0123456789",
	})
	st2, _ := store.OpenMemory()
	defer st2.Close()
	_, _ = ingest.IngestRawJobs(st2, []model.RawJob{
		{Source: "manual", URL: "https://acme.com/jobs/1", Title: "Senior Engineer", Company: "Acme"},
		{Source: "manual", URL: "https://globex.com/jobs/2", Title: "Staff Engineer", Company: "Globex"},
		{Source: "manual", URL: "https://initech.com/jobs/3", Title: "Backend Engineer", Company: "Initech"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = st2.SetStatus(id, model.StatusApplied, "cli", "")
	}

	jRes, err := Scan(context.Background(), st2, ScanOptions{
		InboxConfig: config.InboxConfig{
			Mailboxes:      []string{"INBOX", "Archive"},
			ArchiveHandled: true,
			ArchiveMailbox: "Archive",
		},
		SinceDays: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if jRes.Archived != 2 || jRes.Actionable != 1 {
		t.Fatalf("expected 2 JMAP emails archived (M1, M3) and 1 actionable (M2), got archived=%d actionable=%d", jRes.Archived, jRes.Actionable)
	}
	openJ, _ := st2.ListInboxItems("open", 50)
	handledJ, _ := st2.ListInboxItems("handled", 50)
	if len(openJ) != 1 || openJ[0].Label != string(LabelNextStep) || len(handledJ) != 3 {
		t.Fatalf("unexpected persisted inbox items: open=%+v handled=%+v", openJ, handledJ)
	}
	if len(setCalls) != 1 {
		t.Fatalf("expected exactly 1 Email/set call, got %d", len(setCalls))
	}
	upd, _ := setCalls[0]["update"].(map[string]any)
	var archivedIDs []string
	for k, v := range upd {
		archivedIDs = append(archivedIDs, k)
		patch, _ := v.(map[string]any)
		if seen, _ := patch["keywords/$seen"].(bool); !seen {
			t.Fatalf("expected keywords/$seen=true for archived JMAP email %s, got %+v", k, patch)
		}
	}
	sort.Strings(archivedIDs)
	if !reflect.DeepEqual(archivedIDs, []string{"M1", "M3"}) {
		t.Fatalf("expected only M1 and M3 archived via JMAP Email/set, got %v", archivedIDs)
	}
}

func TestClassifierConfirmationFalsePositives(t *testing.T) {
	cases := []struct {
		name     string
		subject  string
		body     string
		wantLbl  Label
		wantConf string
	}{
		{
			name:     "Buffer conditional invite in confirmation",
			subject:  "Thank you for applying to Buffer",
			body:     "Thanks for applying! If your skills match what we need, we will invite you to interview with our team.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Databricks bare goodtime.io domain in confirmation",
			subject:  "Application confirmation — Databricks",
			body:     "We received your application. Please whitelist emails from @databricks.com and @goodtime.io so you don't miss updates.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "WunderGraph conditional set up a chat in confirmation",
			subject:  "Thanks for applying to WunderGraph",
			body:     "Thank you for your interest! If there's a fit, we'll reach out to set up a chat.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Ashby hiring process mentioning technical screen in confirmation",
			subject:  "Thank you for applying to Ashby",
			body:     "We appreciate your interest. Our hiring process typically includes an intro call and a technical screen.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "ATS security code verification email",
			subject:  "Security code for your application",
			body:     "Please paste this code into the security code field on your application: 849201",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "High-volume unfortunately disclaimer in confirmation",
			subject:  "Thank you for applying",
			body:     "Thank you for applying! Unfortunately, due to the high volume of applications, we cannot respond to every applicant.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Real interview invite with pick a time",
			subject:  "Ontzorgd — Kennismaking",
			body:     "Hi Karol, we liked your profile! Please pick a time that works for you next week.",
			wantLbl:  LabelNextStep,
			wantConf: "high",
		},
		{
			name:     "Real interview invite with Calendly URL",
			subject:  "Next steps at Acme",
			body:     "Hi! Let's chat — book here: https://calendly.com/acme-recruiting/30min",
			wantLbl:  LabelNextStep,
			wantConf: "high",
		},
		{
			name:     "Real rejection starting with thank you for applying",
			subject:  "Update on your application",
			body:     "Thank you for applying to Acme. We have decided not to move forward with your application at this time.",
			wantLbl:  LabelRejected,
			wantConf: "high",
		},
		{
			name:     "Coder conditional 'if you are not selected' in confirmation",
			subject:  "Thank you for applying to Coder",
			body:     "We have received your application for Software Engineer. If you are not selected for this role, we will let you know and keep your resume on file.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Even if you are not selected disclaimer in confirmation",
			subject:  "Application received",
			body:     "Thanks for applying! Even if you are not selected to move forward with this opening, we may reach out about future roles.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Dutch conditional niet geselecteerd in confirmation",
			subject:  "Bedankt voor je sollicitatie",
			body:     "We hebben je sollicitatie ontvangen. Mocht je niet geselecteerd worden, dan ontvang je daar bericht van.",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Real rejection after unrelated leading if-clause",
			subject:  "Your application",
			body:     "If you applied recently, please note that we have decided not to proceed with your candidacy.",
			wantLbl:  LabelRejected,
			wantConf: "high",
		},
		{
			name:     "WunderGraph exact landed + thanks again for applying confirmation",
			subject:  "🚀 Your Application Has Landed at WunderGraph! Let the Journey Begin! 🌍",
			body:     "Hi Karol,\n\nYour application just landed! You're officially on our radar.\nHere's what happens next:\n- Our team will personally review your application\n- If your experience aligns with our mission, we'll reach out to set up a chat within 2 to 3 days.\nThanks again for applying. You're awesome!",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Ashby exact thank you so much + we received your application",
			subject:  "Thanks for your interest in Ashby!",
			body:     "Hey Karol!\n\nThank you so much for applying to Ashby - we're letting you know that we received your application for the Staff Platform Engineer - EU role.\nWe review all applications and if there's a good fit we will be in touch shortly!",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Databricks exact application received + goodtime.io notice",
			subject:  "Thank you for applying to Databricks!",
			body:     "Hi Karol,\n\nThanks for applying to Databricks! Your application for the Senior Software Engineer - Fullstack role has been received. We will review it shortly and reach out if there is a fit.\nPlease note that all official communication from Databricks will come from email addresses ending with @databricks.com or @goodtime.io (our meeting tool).",
			wantLbl:  LabelReceived,
			wantConf: "high",
		},
		{
			name:     "Real unconditional not selected rejection",
			subject:  "Application status update",
			body:     "Thank you for applying. Unfortunately, you have not been selected for the Software Engineer role.",
			wantLbl:  LabelRejected,
			wantConf: "high",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.subject, tc.body)
			if got.Label != tc.wantLbl || got.Confidence != tc.wantConf {
				t.Fatalf("Classify = %+v, want label=%s conf=%s", got, tc.wantLbl, tc.wantConf)
			}
		})
	}
}

func TestEncryptedEmailStorageBackfillAndReclassify(t *testing.T) {
	mailbox := []string{
		makeRFC5322(1, `"Acme Talent" <careers@acme.com>`, "CANARY-SUBJ-1 Application received", "CANARY-BODY-1 We have received your application for Senior Engineer. If there is a fit we will set up a chat.", "", "acme@example.dev"),
		makeRFC5322(2, "Mom <mom@gmail.com>", "PRIVATE-CANARY-SUBJ", "PRIVATE-CANARY-BODY", "", "personal@example.dev"),
	}
	port, _, closeFn := startFakeImap(t, mailbox)
	defer closeFn()

	const keyBase = "test-secret-key-base-with-plenty-of-entropy-1234567890"
	setCleanInboxEnv(t, map[string]string{
		"IMAP_HOST":     "127.0.0.1",
		"IMAP_PORT":     strconv.Itoa(port),
		"IMAP_TLS":      "false",
		"IMAP_USER":     "me",
		"IMAP_PASSWORD": "pw",
	})

	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "manual", URL: "https://acme.com/jobs/1", Title: "Senior Engineer", Company: "Acme"},
	})
	_ = st.SetStatus(1, model.StatusApplied, "cli", "")

	// 0. Default scan WITHOUT JOBHUNT_SECRET_KEY_BASE must fail fast (no silent NULL encryption).
	if _, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{AliasDomain: "example.dev"},
		SinceDays:   30,
	}); !errors.Is(err, mailcrypto.ErrNoKey) {
		t.Fatalf("expected mailcrypto.ErrNoKey when JOBHUNT_SECRET_KEY_BASE is unset, got %v", err)
	}

	// 1. Scan WITHOUT key with explicit storeEmails = false -> stores metadata only, hasEmail=false.
	storeFalse := false
	res1, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{AliasDomain: "example.dev", StoreEmails: &storeFalse},
		SinceDays:   30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res1.StoredEmails || res1.Related != 1 {
		t.Fatalf("unexpected scan1 result: %+v", res1)
	}
	items1, _ := st.ListInboxItems("all", 10)
	if len(items1) != 1 || items1[0].HasEmail {
		t.Fatalf("expected 1 item without email blob, got %+v", items1)
	}

	// Simulate an old false-positive classification before backfill.
	if err := st.UpdateInboxItemClassification(items1[0].ID, string(LabelNextStep), "high", "set up a chat", "open"); err != nil {
		t.Fatal(err)
	}

	// 2. Scan WITH JOBHUNT_SECRET_KEY_BASE -> automatically backfills encrypted_email without duplicating rows.
	t.Setenv("JOBHUNT_SECRET_KEY_BASE", keyBase)
	res2, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{AliasDomain: "example.dev"},
		SinceDays:   30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res2.StoredEmails || res2.Backfilled != 1 || len(res2.Matches) != 0 {
		t.Fatalf("expected 1 backfilled encrypted email and 0 new matches, got %+v", res2)
	}

	// Raw DB blob must NOT contain plaintext subject/body, and must decrypt cleanly with per-row key.
	rec, err := st.GetInboxItemEmail(items1[0].ID)
	if err != nil || rec == nil || len(rec.EncryptedEmail) == 0 {
		t.Fatalf("expected encrypted email blob, got rec=%+v err=%v", rec, err)
	}
	if strings.Contains(string(rec.EncryptedEmail), "CANARY") {
		t.Fatal("plaintext CANARY leaked into encrypted_email blob")
	}
	cipher, err := mailcrypto.New(keyBase)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := cipher.OpenEmail(rec.Item.MessageHash, rec.EncryptedEmail)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(opened.Subject, "CANARY-SUBJ-1") || !strings.Contains(opened.TextBody, "CANARY-BODY-1") {
		t.Fatalf("decrypted email mismatch: %+v", opened)
	}
	if opened.From != "careers@acme.com" {
		t.Fatalf("unexpected From: %q", opened.From)
	}

	// 3. ReclassifyStored fixes the old false-positive open next_step -> received (done) offline.
	rcRes, err := ReclassifyStored(st, cipher, false)
	if err != nil {
		t.Fatal(err)
	}
	if rcRes.Checked != 1 || rcRes.Updated != 1 {
		t.Fatalf("unexpected reclassify result: %+v", rcRes)
	}
	itemsAfter, _ := st.ListInboxItems("all", 10)
	if len(itemsAfter) != 1 || itemsAfter[0].Label != string(LabelReceived) || itemsAfter[0].ActionState != "done" || !itemsAfter[0].HasEmail {
		t.Fatalf("expected reclassified received/done item with email, got %+v", itemsAfter)
	}
}

func TestAgentReviewExportStrictlyAliasOnly(t *testing.T) {
	const keyBase = "agent-review-secret-key-base-0123456789abcdef"
	setCleanInboxEnv(t, map[string]string{
		"JOBHUNT_SECRET_KEY_BASE": keyBase,
	})
	cipher, err := mailcrypto.New(keyBase)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/acme/1", Title: "Senior Go Engineer", Company: "Acme"},
		{Source: "ashby", URL: "https://jobs.ashbyhq.com/globex/2", Title: "Staff Engineer", Company: "Globex"},
	})
	_ = st.SetStatus(1, model.StatusApplied, "cli", "")
	_ = st.SetStatus(2, model.StatusApplied, "cli", "")

	seal := func(hash string, to []string, subj, body string) []byte {
		b, err := cipher.SealEmail(hash, mailcrypto.StoredEmail{
			From:     "careers@example.com",
			To:       to,
			Subject:  subj,
			Date:     "2026-12-12T10:00:00Z",
			TextBody: body,
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// Row 1: genuine job-specific alias (acme@example.dev, matched_via = 'alias') -> MUST be exported.
	b1 := seal("h-alias", []string{"acme@example.dev"}, "ALIAS-OK-SUBJ", "ALIAS-OK-BODY Thank you for applying.")
	// Row 2: non-alias company match (personal@example.dev, matched_via = 'company') -> MUST NOT be exported.
	b2 := seal("h-company", []string{"personal@example.dev"}, "NON-ALIAS-CANARY-SUBJ", "NON-ALIAS-CANARY-BODY")
	// Row 3: DB says matched_via='alias' but decrypted recipient is personal@example.dev (not matching Globex) -> MUST be blocked by defense-in-depth check!
	b3 := seal("h-tampered", []string{"personal@example.dev"}, "TAMPERED-CANARY-SUBJ", "TAMPERED-CANARY-BODY")

	for _, r := range []struct {
		hash       string
		jobID      int64
		company    string
		matchedVia string
		blob       []byte
	}{
		{"h-alias", 1, "Acme", "alias", b1},
		{"h-company", 2, "Globex", "company", b2},
		{"h-tampered", 2, "Globex", "alias", b3},
	} {
		if _, err := st.DB.Exec(
			`INSERT INTO inbox_items (message_hash, job_id, company, title, label, confidence, evidence, received_at, archived, action_state, created_at, encrypted_email, matched_via)
			 VALUES (?, ?, ?, 'Engineer', 'next_step', 'high', 'false positive', '2026-12-12T10:00:00Z', 0, 'open', '2026-12-12T10:00:00Z', ?, ?)`,
			r.hash, r.jobID, r.company, r.blob, r.matchedVia,
		); err != nil {
			t.Fatal(err)
		}
	}

	exp, err := ExportAgentReview(st, cipher, config.InboxConfig{AliasDomain: "example.dev"}, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	rawExp, _ := json.Marshal(exp)
	if strings.Contains(string(rawExp), "CANARY") {
		t.Fatalf("non-alias email leaked into agent review export: %s", rawExp)
	}
	if exp.Count != 1 || exp.Items[0].ID != 1 || exp.Items[0].Subject != "ALIAS-OK-SUBJ" || exp.SkippedNonAlias != 1 {
		t.Fatalf("unexpected export result: %+v", exp)
	}

	// Import verdict turning false-positive next_step (#1) into received (done).
	impRes, err := ImportAgentReview(st, []byte(`[{"id":1,"label":"received","confidence":"high","evidence":"Automated confirmation email"}]`), false)
	if err != nil {
		t.Fatal(err)
	}
	if impRes.Imported != 1 || impRes.Updated != 1 || len(impRes.Errors) != 0 {
		t.Fatalf("unexpected import result: %+v", impRes)
	}
	openAfter, _ := st.ListInboxItems("open", 50)
	for _, it := range openAfter {
		if it.ID == 1 {
			t.Fatalf("expected item #1 to be resolved as done, still open: %+v", it)
		}
	}
}

func TestRetroactiveArchiveAfterNoArchiveScan(t *testing.T) {
	var mu sync.Mutex
	mailboxes := map[string]map[string]bool{
		"M1": {"mb-inbox": true}, // received (job stays applied)
		"M2": {"mb-inbox": true}, // interview invite (must never be archived)
		"M3": {"mb-inbox": true}, // rejection (job transitions to rejected on run 1!)
		"M4": {"mb-inbox": true}, // personal canary (must never be touched)
	}
	var bodyFetches []string
	var setCalls []map[string]any

	var jmapSrv *httptest.Server
	jmapSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jmap/session" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiUrl":          jmapSrv.URL + "/jmap/api",
				"primaryAccounts": map[string]string{"urn:ietf:params:jmap:mail": "acc1"},
			})
			return
		}
		var req struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var responses []any
		for _, mc := range req.MethodCalls {
			var method, callID string
			var args map[string]any
			_ = json.Unmarshal(mc[0], &method)
			_ = json.Unmarshal(mc[1], &args)
			_ = json.Unmarshal(mc[2], &callID)
			switch method {
			case "Mailbox/get":
				responses = append(responses, []any{"Mailbox/get", map[string]any{
					"list": []map[string]any{
						{"id": "mb-inbox", "name": "Inbox", "role": "inbox"},
						{"id": "mb-archive", "name": "Archive", "role": "archive"},
					},
				}, callID})
			case "Email/query":
				responses = append(responses, []any{"Email/query", map[string]any{"ids": []string{"M1", "M2", "M3", "M4"}}, callID})
			case "Email/get":
				propsAny, _ := args["properties"].([]any)
				props := map[string]bool{}
				for _, p := range propsAny {
					if ps, ok := p.(string); ok {
						props[ps] = true
					}
				}
				idsAny, _ := args["ids"].([]any)
				mu.Lock()
				if props["bodyValues"] {
					for _, idAny := range idsAny {
						if id, ok := idAny.(string); ok {
							bodyFetches = append(bodyFetches, id)
						}
					}
				}
				all := map[string]map[string]any{
					"M1": {
						"id": "M1", "from": []map[string]string{{"name": "Acme", "email": "careers@acme.com"}},
						"subject": "Received", "receivedAt": "2026-12-08T10:00:00Z", "messageId": []string{"r1@acme.com"},
						"mailboxIds": mailboxes["M1"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "Thank you for applying. We have received your application."}},
					},
					"M2": {
						"id": "M2", "from": []map[string]string{{"name": "Initech", "email": "jobs@initech.com"}},
						"subject": "Interview", "receivedAt": "2026-12-08T11:00:00Z", "messageId": []string{"r2@initech.com"},
						"mailboxIds": mailboxes["M2"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "We would love to schedule an interview next week."}},
					},
					"M3": {
						"id": "M3", "from": []map[string]string{{"name": "Globex", "email": "careers@globex.com"}},
						"subject": "Update", "receivedAt": "2026-12-08T12:00:00Z", "messageId": []string{"r3@globex.com"},
						"mailboxIds": mailboxes["M3"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "We regret to inform you that we will not be moving forward."}},
					},
					"M4": {
						"id": "M4", "from": []map[string]string{{"name": "MyBank", "email": "alerts@bank.example"}},
						"subject": "CANARY-STATEMENT", "receivedAt": "2026-12-08T13:00:00Z", "messageId": []string{"r4@bank.example"},
						"mailboxIds": mailboxes["M4"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "CANARY-SECRET-BALANCE"}},
					},
				}
				var list []map[string]any
				for _, idAny := range idsAny {
					id, _ := idAny.(string)
					if src, ok := all[id]; ok {
						item := map[string]any{"id": id}
						for k := range props {
							if v, exists := src[k]; exists {
								item[k] = v
							}
						}
						list = append(list, item)
					}
				}
				mu.Unlock()
				responses = append(responses, []any{"Email/get", map[string]any{"list": list}, callID})
			case "Email/set":
				mu.Lock()
				setCalls = append(setCalls, args)
				upd, _ := args["update"].(map[string]any)
				updated := map[string]any{}
				for id := range upd {
					updated[id] = nil
					mailboxes[id] = map[string]bool{"mb-archive": true}
				}
				mu.Unlock()
				responses = append(responses, []any{"Email/set", map[string]any{"updated": updated}, callID})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": responses})
	}))
	defer jmapSrv.Close()

	setCleanInboxEnv(t, map[string]string{
		"FASTMAIL_API_TOKEN":      "rw-token",
		"JMAP_SESSION_URL":        jmapSrv.URL + "/jmap/session",
		"JOBHUNT_SECRET_KEY_BASE": "test-secret-key-base-for-jmap-archive-0123456789",
	})
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "manual", URL: "https://acme.com/jobs/1", Title: "Senior Engineer", Company: "Acme"},
		{Source: "manual", URL: "https://globex.com/jobs/2", Title: "Staff Engineer", Company: "Globex"},
		{Source: "manual", URL: "https://initech.com/jobs/3", Title: "Backend Engineer", Company: "Initech"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = st.SetStatus(id, model.StatusApplied, "cli", "")
	}

	// Run 1: --no-archive ingests M1 (received), M2 (next_step), M3 (rejected -> sets Globex job to rejected).
	r1, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{
			Mailboxes:      []string{"INBOX", "Archive"},
			ArchiveHandled: false,
			ArchiveMailbox: "Archive",
		},
		SinceDays: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Related != 3 || r1.Archived != 0 {
		t.Fatalf("run 1: expected related=3 archived=0, got %+v", r1)
	}
	// Confirm Globex (#2) already transitioned to rejected.
	globex, _ := st.GetJobDetail(2)
	if globex == nil || globex.Status != model.StatusRejected {
		t.Fatalf("expected Globex job to be rejected after run 1, got %+v", globex)
	}

	// Reset counters before Run 2.
	mu.Lock()
	bodyFetches = nil
	setCalls = nil
	mu.Unlock()

	// Run 2: --archive should retroactively archive BOTH M1 (applied job) and M3 (now-rejected job)
	// without re-fetching bodies or touching M2 (interview) or M4 (canary).
	r2, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{
			Mailboxes:      []string{"INBOX", "Archive"},
			ArchiveHandled: true,
			ArchiveMailbox: "Archive",
		},
		SinceDays: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Archived != 2 {
		t.Fatalf("run 2: expected 2 retroactively archived emails (M1, M3), got %d", r2.Archived)
	}
	if len(bodyFetches) != 0 {
		t.Fatalf("run 2: expected 0 Stage-3 body fetches for retroactive archive, got %v", bodyFetches)
	}
	if len(setCalls) != 1 {
		t.Fatalf("run 2: expected 1 Email/set call, got %d", len(setCalls))
	}
	upd, _ := setCalls[0]["update"].(map[string]any)
	var gotIDs []string
	for k := range upd {
		gotIDs = append(gotIDs, k)
	}
	sort.Strings(gotIDs)
	if !reflect.DeepEqual(gotIDs, []string{"M1", "M3"}) {
		t.Fatalf("run 2: expected M1 and M3 archived, got %v", gotIDs)
	}

	// Verify DB marks both as archived=1.
	var unarchived int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM inbox_items WHERE label IN ('received', 'rejected') AND archived = 0`).Scan(&unarchived); err != nil {
		t.Fatal(err)
	}
	if unarchived != 0 {
		t.Fatalf("expected 0 unarchived received/rejected rows after run 2, got %d", unarchived)
	}

	// Run 3: idempotent — nothing left to archive.
	r3, err := Scan(context.Background(), st, ScanOptions{
		InboxConfig: config.InboxConfig{
			Mailboxes:      []string{"INBOX", "Archive"},
			ArchiveHandled: true,
			ArchiveMailbox: "Archive",
		},
		SinceDays: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r3.Archived != 0 {
		t.Fatalf("run 3: expected 0 archived on idempotent rerun, got %d", r3.Archived)
	}
}

func TestInboxTriageModesAgentAndLLM(t *testing.T) {
	cipher, err := mailcrypto.New("test-secret-key-base-for-inbox-triage-modes-0123456789")
	if err != nil {
		t.Fatal(err)
	}

	// Fake JMAP server with alias-routed confirmation, putative rejection, interview invite,
	// plus a non-alias email and a personal canary.
	var mu sync.Mutex
	mailboxes := map[string]map[string]bool{
		"A1": {"mb-inbox": true}, // alias confirmation -> auto-archived
		"A2": {"mb-inbox": true}, // alias putative rejection -> needs triage
		"A3": {"mb-inbox": true}, // alias interview invite -> needs triage
		"A4": {"mb-inbox": true}, // personal canary -> untouched
	}
	var jmapSrv *httptest.Server
	jmapSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jmap/session" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiUrl":          jmapSrv.URL + "/jmap/api",
				"primaryAccounts": map[string]string{"urn:ietf:params:jmap:mail": "acc1"},
			})
			return
		}
		var req struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var responses []any
		for _, mc := range req.MethodCalls {
			var method, callID string
			var args map[string]any
			_ = json.Unmarshal(mc[0], &method)
			_ = json.Unmarshal(mc[1], &args)
			_ = json.Unmarshal(mc[2], &callID)
			switch method {
			case "Mailbox/get":
				responses = append(responses, []any{"Mailbox/get", map[string]any{
					"list": []map[string]any{
						{"id": "mb-inbox", "name": "Inbox", "role": "inbox"},
						{"id": "mb-archive", "name": "Archive", "role": "archive"},
					},
				}, callID})
			case "Email/query":
				responses = append(responses, []any{"Email/query", map[string]any{"ids": []string{"A1", "A2", "A3", "A4"}}, callID})
			case "Email/get":
				propsAny, _ := args["properties"].([]any)
				props := map[string]bool{}
				for _, p := range propsAny {
					if ps, ok := p.(string); ok {
						props[ps] = true
					}
				}
				idsAny, _ := args["ids"].([]any)
				mu.Lock()
				all := map[string]map[string]any{
					"A1": {
						"id": "A1", "from": []map[string]string{{"name": "Acme", "email": "no-reply@acme.com"}},
						"to":      []map[string]string{{"email": "acme@example.dev"}},
						"subject": "Application received", "receivedAt": "2026-12-10T10:00:00Z", "messageId": []string{"t1@acme.com"},
						"mailboxIds": mailboxes["A1"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "Thank you for applying. We have received your application."}},
					},
					"A2": {
						"id": "A2", "from": []map[string]string{{"name": "Globex", "email": "careers@globex.com"}},
						"to":      []map[string]string{{"email": "globex@example.dev"}},
						"subject": "Update on your application", "receivedAt": "2026-12-10T11:00:00Z", "messageId": []string{"t2@globex.com"},
						"mailboxIds": mailboxes["A2"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "We regret to inform you that we will not be moving forward."}},
					},
					"A3": {
						"id": "A3", "from": []map[string]string{{"name": "Initech", "email": "recruiting@initech.com"}},
						"to":      []map[string]string{{"email": "initech@example.dev"}},
						"subject": "Interview invitation", "receivedAt": "2026-12-10T12:00:00Z", "messageId": []string{"t3@initech.com"},
						"mailboxIds": mailboxes["A3"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "Please pick a time for an interview next week."}},
					},
					"A4": {
						"id": "A4", "from": []map[string]string{{"name": "Bank", "email": "alerts@bank.invalid"}},
						"to":      []map[string]string{{"email": "personal@gmail.com"}},
						"subject": "CANARY-BANK", "receivedAt": "2026-12-10T13:00:00Z", "messageId": []string{"t4@bank.invalid"},
						"mailboxIds": mailboxes["A4"],
						"textBody": []map[string]string{{"partId": "p1"}}, "bodyValues": map[string]any{"p1": map[string]string{"value": "CANARY-BODY"}},
					},
				}
				var list []map[string]any
				for _, idAny := range idsAny {
					id, _ := idAny.(string)
					if src, ok := all[id]; ok {
						item := map[string]any{"id": id}
						for k := range props {
							if v, exists := src[k]; exists {
								item[k] = v
							}
						}
						list = append(list, item)
					}
				}
				mu.Unlock()
				responses = append(responses, []any{"Email/get", map[string]any{"list": list}, callID})
			case "Email/set":
				mu.Lock()
				upd, _ := args["update"].(map[string]any)
				updated := map[string]any{}
				for id := range upd {
					updated[id] = nil
					mailboxes[id] = map[string]bool{"mb-archive": true}
				}
				mu.Unlock()
				responses = append(responses, []any{"Email/set", map[string]any{"updated": updated}, callID})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": responses})
	}))
	defer jmapSrv.Close()

	setCleanInboxEnv(t, map[string]string{
		"FASTMAIL_API_TOKEN":      "rw-token",
		"JMAP_SESSION_URL":        jmapSrv.URL + "/jmap/session",
		"JOBHUNT_SECRET_KEY_BASE": "test-secret-key-base-for-jmap-archive-0123456789",
	})

	// --- Subtest 1: triageMode = "agent" ---
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, _ = ingest.IngestRawJobs(st, []model.RawJob{
		{Source: "manual", URL: "https://acme.com/1", Title: "Engineer", Company: "Acme"},
		{Source: "manual", URL: "https://globex.com/2", Title: "Engineer", Company: "Globex"},
		{Source: "manual", URL: "https://initech.com/3", Title: "Engineer", Company: "Initech"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = st.SetStatus(id, model.StatusApplied, "cli", "")
	}

	cfg := config.InboxConfig{
		AliasDomain:    "example.dev",
		Mailboxes:      []string{"INBOX", "Archive"},
		ArchiveHandled: true,
		ArchiveMailbox: "Archive",
		TriageMode:     "agent",
	}
	r1, err := Scan(context.Background(), st, ScanOptions{InboxConfig: cfg, SinceDays: 30, Cipher: cipher})
	if err != nil {
		t.Fatal(err)
	}
	// Only A1 (simple confirmation) should be auto-archived; A2 (rejection) and A3 (interview) wait for agent triage!
	if r1.Archived != 1 || r1.PendingAgentReview != 2 {
		t.Fatalf("agent mode run 1: expected archived=1 pendingAgentReview=2, got %+v", r1)
	}
	// Globex (#2) must NOT be prematurely rejected before agent verifies it!
	globex, _ := st.GetJobDetail(2)
	if globex.Status != model.StatusApplied {
		t.Fatalf("expected Globex to remain applied until agent verifies, got %s", globex.Status)
	}

	// Export agent review: should contain A2 and A3 (not A1 which is done, not A4 canary).
	exp, err := ExportAgentReview(st, cipher, cfg, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	if exp.Count != 2 {
		t.Fatalf("expected 2 unverified items in export, got %d", exp.Count)
	}
	var verdicts []AgentReviewVerdict
	for _, it := range exp.Items {
		if it.Company == "Globex" {
			verdicts = append(verdicts, AgentReviewVerdict{ID: it.ID, Label: "rejected", Confidence: "high", Evidence: "Clear rejection"})
		} else {
			verdicts = append(verdicts, AgentReviewVerdict{ID: it.ID, Label: "next_step", Confidence: "high", Evidence: "Interview invite"})
		}
	}
	rawV, _ := json.Marshal(verdicts)
	if _, err := ImportAgentReview(st, rawV, false); err != nil {
		t.Fatal(err)
	}
	// Now Globex (#2) is rejected, and a second export skips already-verified Initech interview invite.
	globex, _ = st.GetJobDetail(2)
	if globex.Status != model.StatusRejected {
		t.Fatalf("expected Globex rejected after agent import, got %s", globex.Status)
	}
	exp2, err := ExportAgentReview(st, cipher, cfg, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	if exp2.Count != 0 {
		t.Fatalf("expected 0 unverified open items after import, got %d", exp2.Count)
	}
	// Next scan with --archive retroactively archives the agent-verified Globex rejection (A2), leaving Initech (A3) in INBOX!
	r2, err := Scan(context.Background(), st, ScanOptions{InboxConfig: cfg, SinceDays: 30, Cipher: cipher})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Archived != 1 {
		t.Fatalf("expected 1 retroactively archived item (A2) after agent verification, got %d", r2.Archived)
	}

	// --- Subtest 2: triageMode = "llm" verifies putative rejections too, skips simple confirmations ---
	mu.Lock()
	mailboxes["A1"] = map[string]bool{"mb-inbox": true}
	mailboxes["A2"] = map[string]bool{"mb-inbox": true}
	mailboxes["A3"] = map[string]bool{"mb-inbox": true}
	mu.Unlock()

	var llmCalls []string
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		userMsg := ""
		for _, m := range body.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		mu.Lock()
		llmCalls = append(llmCalls, userMsg)
		mu.Unlock()
		// Flip Globex putative rejection to "received" (simulating catching a false rejection!),
		// confirm Initech as "next_step".
		reply := `{"label":"next_step","evidence":"real interview"}`
		if strings.Contains(userMsg, "Company: Globex") {
			reply = `{"label":"received","evidence":"conditional disclaimer only"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
	}))
	defer llmSrv.Close()

	stLLM, _ := store.OpenMemory()
	defer stLLM.Close()
	_, _ = ingest.IngestRawJobs(stLLM, []model.RawJob{
		{Source: "manual", URL: "https://acme.com/1", Title: "Engineer", Company: "Acme"},
		{Source: "manual", URL: "https://globex.com/2", Title: "Engineer", Company: "Globex"},
		{Source: "manual", URL: "https://initech.com/3", Title: "Engineer", Company: "Initech"},
	})
	for _, id := range []int64{1, 2, 3} {
		_ = stLLM.SetStatus(id, model.StatusApplied, "cli", "")
	}
	t.Setenv("TEST_LLM_KEY", "dummy-key")
	llmCfg := config.LLMConfig{
		Provider:  "openai",
		BaseURL:   llmSrv.URL,
		Model:     "test-model",
		APIKeyEnv: "TEST_LLM_KEY",
	}
	cfgLLM := cfg
	cfgLLM.TriageMode = "llm"
	rLLM, err := Scan(context.Background(), stLLM, ScanOptions{InboxConfig: cfgLLM, SinceDays: 30, LLM: &llmCfg, Cipher: cipher})
	if err != nil {
		t.Fatal(err)
	}
	// LLM should have been called exactly twice (Globex + Initech), NOT for Acme simple confirmation or Bank canary!
	if len(llmCalls) != 2 {
		t.Fatalf("expected 2 LLM calls (Globex + Initech), got %d", len(llmCalls))
	}
	for _, c := range llmCalls {
		if strings.Contains(c, "Acme") || strings.Contains(c, "CANARY") {
			t.Fatalf("simple confirmation or canary should never be sent to LLM: %s", c)
		}
	}
	// Because LLM flipped Globex from rejection to received, Globex stays applied and both A1 + A2 are archived!
	globexLLM, _ := stLLM.GetJobDetail(2)
	if globexLLM.Status != model.StatusApplied {
		t.Fatalf("expected Globex to stay applied when LLM flipped false rejection to received, got %s", globexLLM.Status)
	}
	if rLLM.Archived != 2 || rLLM.Actionable != 1 {
		t.Fatalf("expected archived=2 (A1, A2) actionable=1 (A3), got %+v", rLLM)
	}
}
