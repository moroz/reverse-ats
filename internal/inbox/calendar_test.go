package inbox

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/moroz/reverse-ats/internal/ingest"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/store"
)

const sampleInvite = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:CANARY-PRIVATE-ID\r\nSEQUENCE:1\r\nSUMMARY:CANARY-SECRET\r\nDTSTART;TZID=Europe/Amsterdam:20260716T14\r\n 3000\r\nDTEND;TZID=Europe/Amsterdam:20260716T153000\r\nEND:VEVENT\r\nEND:VCALENDAR"

func TestCalendarLifecycle(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err = ingest.IngestRawJobs(st, []model.RawJob{{Source: "ashby", URL: "https://example.org/a", Company: "Acme", Title: "Engineer"}}); err != nil {
		t.Fatal(err)
	}
	save := func(raw string) {
		vs := invitations(EmailBody{Calendars: []string{raw}}, stage2Msg{Date: "2026-07-01T10:00:00Z"}, AppliedJob{ID: 1, CompanyNorm: "acme"}, false)
		if len(vs) != 1 {
			t.Fatalf("expected one invitation, got %d", len(vs))
		}
		if err := st.WithTx(func(tx *sql.Tx) error { return store.SaveInvitation(tx, vs[0]) }); err != nil {
			t.Fatal(err)
		}
	}
	save(sampleInvite)
	save(sampleInvite)
	check := func(start string) {
		list, err := st.Interviews()
		if err != nil {
			t.Fatal(err)
		}
		if start == "" && len(list) == 0 {
			return
		}
		if len(list) != 1 || list[0].Start != start || list[0].End != "2026-07-16T13:30:00Z" {
			t.Fatalf("unexpected events: %+v", list)
		}
		b, _ := json.Marshal(list)
		if strings.Contains(string(b), "CANARY") {
			t.Fatal("calendar data leaked")
		}
	}
	check("2026-07-16T12:30:00Z")
	update := strings.NewReplacer("SEQUENCE:1", "SEQUENCE:2", "T14", "T13").Replace(sampleInvite)
	save(update)
	save(sampleInvite)
	check("2026-07-16T11:30:00Z")
	save("BEGIN:VCALENDAR\nMETHOD:CANCEL\nBEGIN:VEVENT\nUID:CANARY-PRIVATE-ID\nSEQUENCE:3\nEND:VEVENT\nEND:VCALENDAR")
	save(update)
	check("")
	for _, raw := range []string{strings.Replace(sampleInvite, "REQUEST", "REPLY", 1), strings.Replace(sampleInvite, "Europe/Amsterdam", "Unknown/TZ", 1), strings.Replace(sampleInvite, ";TZID=Europe/Amsterdam", "", 1)} {
		if len(calendarEvents(raw, "")) != 0 {
			t.Fatal("unexpected event")
		}
	}
}

func TestCalendarIMAP(t *testing.T) {
	body := "--test\r\nContent-Type: text/plain\r\n\r\nInterview\r\n--test\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"invite.ics\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(sampleInvite)) + "\r\n--test--"
	msgs := []string{makeRFC5322(1, "HR <hr@acme.com>", "Interview: Backend Engineer", body, "Content-Type: multipart/mixed; boundary=test\r\n", ""), makeRFC5322(2, "Personal <me@other.org>", "Private", strings.Replace(sampleInvite, "PRIVATE", "OTHER", 1), "Content-Type: text/calendar\r\n", "")}
	port, _, closeFn := startFakeImap(t, msgs)
	defer closeFn()
	setCleanInboxEnv(t, map[string]string{"IMAP_HOST": "127.0.0.1", "IMAP_PORT": strconv.Itoa(port), "IMAP_TLS": "false", "IMAP_USER": "me", "IMAP_PASSWORD": "test", "JOBHUNT_SECRET_KEY_BASE": "test-only-secret-for-calendar-canary-1234567"})
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = ingest.IngestRawJobs(st, []model.RawJob{{Source: "ashby", URL: "https://example.org/a", Company: "Acme", Title: "Frontend Engineer"}, {Source: "ashby", URL: "https://example.org/b", Company: "Acme", Title: "Backend Engineer"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2} {
		if err = st.SetStatus(id, model.StatusApplied, "cli", ""); err != nil {
			t.Fatal(err)
		}
	}
	for i, opts := range []ScanOptions{{DryRun: true}, {CalendarOnly: true}, {}, {CalendarOnly: true}} {
		res, err := Scan(context.Background(), st, opts)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(res)
		if strings.Contains(string(raw), "CANARY") {
			t.Fatal("raw calendar leaked")
		}
		list, err := st.Interviews()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if len(list) > 0 {
				t.Fatal("dry run wrote events")
			}
			continue
		}
		if len(list) != 1 || list[0].JobID != 2 || list[0].Review {
			t.Fatalf("unexpected events %+v", list)
		}
		if i == 1 {
			var n int
			if err := st.DB.QueryRow("SELECT count(*) FROM inbox_seen").Scan(&n); err != nil || n != 0 {
				t.Fatal("calendar scan changed inbox state")
			}
		}
	}
}

func TestCalendarJMAP(t *testing.T) {
	calls := 0
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/event" {
			calls++
			w.Write([]byte(sampleInvite))
			return
		}
		t.Error("unexpected download")
	}))
	defer h.Close()
	c := NewJmapClient("test", h.URL)
	c.downloadURL = h.URL + "/{blobId}"
	part := map[string]any{"partId": "1", "type": "text/calendar", "blobId": "event"}
	mail := map[string]any{"bodyStructure": map[string]any{"subParts": []any{part}}, "attachments": []any{map[string]any{"type": "text/calendar", "blobId": "missing"}, part, map[string]any{"type": "application/pdf", "blobId": "private"}}}
	out, err := c.readCalendars(context.Background(), mail, nil, 150000)
	if err != nil || len(out) != 1 || calls != 1 || out[0] != sampleInvite {
		t.Fatal("calendar download failed")
	}
}

func TestConfirmedTime(t *testing.T) {
	for _, s := range []string{"Interview confirmed for 16 July 2026 at 14:30 CEST", "Your interview is scheduled for July 16, 2026 at 12:30 PM UTC", "Meeting booked for 2026-07-16T12:30:00Z", "Interview confirmed for 16 July 2026 at 14:30 GMT+2", "Meeting confirmed for 2026-07-16 14:30 +02:00"} {
		when, ok := proseTime(s)
		if !ok || store.InterviewTime(when) != "2026-07-16T12:30:00Z" {
			t.Errorf("unrecognized: %s", s)
		}
	}
	if _, ok := proseTime("Schedule your interview by 16 July 2026 at 14:30 CEST"); ok {
		t.Fatal("deadline mistaken for invite")
	}
}

func TestCalendarRoleScope(t *testing.T) {
	jobs := []AppliedJob{{ID: 1, CompanyNorm: "acme", Title: "Engineer"}, {ID: 2, CompanyNorm: "acme", Title: "Senior Engineer"}}
	if Stage1(Address{Domain: "calendly.com"}, jobs, nil) != nil {
		t.Fatal("personal booking admitted")
	}
	body := EmailBody{Calendars: []string{"SUMMARY;LANGUAGE=en-US:Senior Engineer\r\n"}}
	if job, review := calendarRole(jobs[0], jobs, "company", "Invitation", body); job.ID != 2 || review {
		t.Fatal("failed to choose specific role")
	}
	if job, review := calendarRole(jobs[0], jobs, "alias", "Invitation", body); !review || job.ID != 1 {
		t.Fatal("summary overrode alias match")
	}
	if _, review := calendarRole(jobs[0], jobs, "alias", "Invitation", EmailBody{}); !review {
		t.Fatal("ambiguous roles should require review")
	}
	if _, review := calendarRole(jobs[0], jobs[:1], "platform", "Invitation", EmailBody{}); !review {
		t.Fatal("weak role match should require review")
	}
}
