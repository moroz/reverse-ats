package inbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

func setCleanInboxEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	keys := []string{
		"IMAP_HOST", "IMAP_PORT", "IMAP_TLS", "IMAP_USER", "IMAP_PASSWORD", "IMAP_MAILBOXES",
		"FASTMAIL_API_TOKEN", "JMAP_TOKEN", "JMAP_SESSION_URL", "JMAP_MAILBOXES",
		"INBOX_PROVIDER", "INBOX_ALIAS_DOMAIN", "INBOX_PLUS_ADDRESS", "JOBHUNT_SECRETS",
	}
	for _, k := range keys {
		t.Setenv(k, "")
	}
	t.Setenv("JOBHUNT_SECRETS", "/nonexistent")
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
		"IMAP_HOST":     "127.0.0.1",
		"IMAP_PORT":     strconv.Itoa(port),
		"IMAP_TLS":      "false",
		"IMAP_USER":     "me",
		"IMAP_PASSWORD": `p"w`,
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
		"FASTMAIL_API_TOKEN": expectedToken,
		"JMAP_SESSION_URL":   srv.URL + "/jmap/session",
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
		"IMAP_HOST":     "127.0.0.1",
		"IMAP_PORT":     strconv.Itoa(port),
		"IMAP_TLS":      "false",
		"IMAP_USER":     "me",
		"IMAP_PASSWORD": "pw",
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
		if strings.Contains(strings.ToUpper(l), "UID MOVE") || strings.Contains(strings.ToUpper(l), "SELECT ") {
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
	var moveLines []string
	for _, l := range getLog() {
		if strings.Contains(strings.ToUpper(l), "UID MOVE") {
			moveLines = append(moveLines, l)
		}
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
		"FASTMAIL_API_TOKEN": "rw-token",
		"JMAP_SESSION_URL":   jmapSrv.URL + "/jmap/session",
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
	for k := range upd {
		archivedIDs = append(archivedIDs, k)
	}
	sort.Strings(archivedIDs)
	if !reflect.DeepEqual(archivedIDs, []string{"M1", "M3"}) {
		t.Fatalf("expected only M1 and M3 archived via JMAP Email/set, got %v", archivedIDs)
	}
}
