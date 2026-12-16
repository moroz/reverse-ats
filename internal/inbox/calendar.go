package inbox

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/moroz/reverse-ats/internal/store"
)

var (
	folded  = regexp.MustCompile("\\r?\\n[ \\t]")
	tzParam = regexp.MustCompile(`(?i);TZID=(?:"([^"]+)"|([^;]+))`)
	// Only accept explicit dates with a zone in prose. Never infer a slot from an availability link.
	zoneOffset = regexp.MustCompile(`(?i)\b(?:GMT|UTC)\s*([+-])(\d{1,2})(?::?(\d{2}))?\b`)
	confirmed  = regexp.MustCompile(`(?i)\b(interview|screening|introductory call|video call|meeting)\b.{0,45}\b(confirmed|scheduled|booked)\b|\b(confirmed|scheduled|booked)\b.{0,45}\b(interview|screening|meeting|call)\b`)
	cleanDate  = regexp.MustCompile(`(?i)\b(?:\d{4}-\d\d-\d\d|\d{1,2} [a-z]+ \d{4}|[a-z]+ \d{1,2},? \d{4})(?:T| (?:at )?)\d{1,2}:\d\d(?::\d\d)?(?: ?[AP]M)? ?(?:Z|UTC|GMT|CEST|CET|[+-]\d\d:?\d\d)\b`)
)

func fingerprint(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func calendarTime(header, value string) (time.Time, bool) {
	if strings.HasSuffix(value, "Z") {
		t, err := time.Parse("20060102T150405Z", value)
		return t, err == nil
	}
	m := tzParam.FindStringSubmatch(header)
	if m == nil {
		return time.Time{}, false
	}
	name := m[1] + m[2]
	switch name {
	case "W. Europe Standard Time":
		name = "Europe/Amsterdam"
	case "Romance Standard Time":
		name = "Europe/Paris"
	case "Central Europe Standard Time":
		name = "Europe/Budapest"
	case "GMT Standard Time":
		name = "Europe/London"
	case "Eastern Standard Time":
		name = "America/New_York"
	case "Pacific Standard Time":
		name = "America/Los_Angeles"
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102T150405", value, loc)
	return t, err == nil && t.Format("20060102T150405") == value
}

// Parse one-off VEVENTs. Skip floating and all-day dates instead of inventing a timezone.
func calendarEvents(raw, received string) []store.Invitation {
	var events []store.Invitation
	var method, uid, occurrence string
	var v store.Invitation
	active, skip := false, false
	for _, line := range strings.Split(folded.ReplaceAllString(raw, ""), "\n") {
		header, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		key, _, _ := strings.Cut(strings.ToUpper(header), ";")
		if key == "METHOD" && !active {
			method = strings.ToUpper(value)
		}
		if strings.EqualFold(strings.TrimSpace(line), "BEGIN:VEVENT") {
			active, skip = true, false
			uid, occurrence = "", ""
			v = store.Invitation{Interview: store.Interview{Source: "invite"}, Stamp: received, Cancelled: method == "CANCEL"}
			continue
		}
		if !active {
			continue
		}
		switch key {
		case "UID":
			uid = value
		case "RECURRENCE-ID":
			occurrence = value
		case "RRULE":
			skip = true
		case "SEQUENCE":
			v.Sequence, _ = strconv.Atoi(value)
		case "STATUS":
			v.Cancelled = v.Cancelled || strings.EqualFold(value, "CANCELLED")
		case "DTSTART", "DTEND", "DTSTAMP":
			if t, valid := calendarTime(header, value); valid {
				switch key {
				case "DTSTART":
					v.Start = store.InterviewTime(t)
				case "DTEND":
					v.End = store.InterviewTime(t)
				case "DTSTAMP":
					v.Stamp = t.UTC().Format("2006-01-02T15:04:05.000Z")
				}
			}
		case "END":
			if !strings.EqualFold(value, "VEVENT") {
				continue
			}
			active = false
			if skip || uid == "" || (!v.Cancelled && v.Start == "") || (method != "" && method != "REQUEST" && method != "PUBLISH" && method != "CANCEL") {
				continue
			}
			if v.End <= v.Start {
				v.End = ""
			}
			v.ID = fingerprint(uid + "\x00" + occurrence)
			events = append(events, v)
		}
	}
	return events
}

func proseTime(text string) (time.Time, bool) {
	if !confirmed.MatchString(text) || strings.Contains(strings.ToLower(text), "cancel") {
		return time.Time{}, false
	}
	text = zoneOffset.ReplaceAllStringFunc(text, func(z string) string {
		parts := zoneOffset.FindStringSubmatch(z)
		hours, _ := strconv.Atoi(parts[2])
		minutes, _ := strconv.Atoi(parts[3])
		return fmt.Sprintf("%s%02d%02d", parts[1], hours, minutes)
	})
	dates := cleanDate.FindAllString(text, 2)
	if len(dates) != 1 {
		return time.Time{}, false
	}
	s := strings.NewReplacer(" at ", " ", ",", "", " CEST", " +0200", " CET", " +0100", " UTC", " +0000", " GMT", " +0000").Replace(dates[0])
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	for _, d := range []string{"2006-01-02", "2 January 2006", "January 2 2006", "2 Jan 2006", "Jan 2 2006"} {
		for _, clock := range []string{"15:04", "3:04 PM", "3:04PM"} {
			for _, offset := range []string{" -0700", " -07:00"} {
				if t, err := time.Parse(d+" "+clock+offset, s); err == nil {
					return t, true
				}
			}
		}
	}
	return time.Time{}, false
}

func invitations(body EmailBody, m stage2Msg, job AppliedJob, ambiguous bool) []store.Invitation {
	received := parseEmailDate(m.Date)
	var events []store.Invitation
	for _, part := range body.Calendars {
		events = append(events, calendarEvents(part, received)...)
	}
	if len(body.Calendars) == 0 {
		if t, ok := proseTime(m.Subject + "\n" + body.Text); ok {
			events = append(events, store.Invitation{Interview: store.Interview{ID: fingerprint(store.InterviewTime(t) + job.Title), Start: store.InterviewTime(t), Source: "email", Review: true}, Stamp: received})
		}
	}
	for k := range events {
		v := &events[k]
		v.ID = fingerprint(job.CompanyNorm + "\x00" + v.ID)
		v.JobID = job.ID
		v.Review = v.Review || ambiguous
	}
	return events
}

// Only refine the role within an already matched company. Calendar content must
// never influence email classification, status changes or archive decisions.
func calendarRole(fallback AppliedJob, jobs []AppliedJob, kind, subject string, body EmailBody) (AppliedJob, bool) {
	text := subject + " " + body.Text
	for _, part := range body.Calendars {
		for _, line := range strings.Split(folded.ReplaceAllString(part, ""), "\n") {
			header, value, ok := strings.Cut(line, ":")
			name, _, _ := strings.Cut(header, ";")
			if ok && strings.EqualFold(name, "SUMMARY") {
				text += " " + strings.TrimSpace(value)
			}
		}
	}
	hay := wordsPadded(text)
	chosen := fallback
	count, longest, ties := 0, 0, 0
	for _, j := range jobs {
		if j.CompanyNorm != fallback.CompanyNorm {
			continue
		}
		count++
		title := wordsPadded(j.Title)
		if len(title) <= 2 || !strings.Contains(hay, title) {
			continue
		}
		if len(title) > longest {
			chosen, longest, ties = j, len(title), 1
		} else if len(title) == longest {
			ties++
		}
	}
	if longest == 0 {
		return fallback, count > 1 || kind != "alias"
	}
	if chosen.ID != fallback.ID && (kind == "alias" || kind == "stored") {
		return fallback, true
	}
	return chosen, ties != 1
}
