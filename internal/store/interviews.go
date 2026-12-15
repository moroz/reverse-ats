package store

import (
	"database/sql"
	"time"
)

// Interview deliberately contains no subject, meeting URL, attendees or raw calendar data.
type Interview struct {
	ID      string `json:"id"`
	JobID   int64  `json:"jobId"`
	Company string `json:"company"`
	Title   string `json:"title"`
	Start   string `json:"start"`
	End     string `json:"end,omitempty"`
	Review  bool   `json:"review"`
	Source  string `json:"source"`
}

type Invitation struct {
	Interview
	Sequence  int
	Stamp     string
	Cancelled bool
}

// Keep cancellation tombstones even when mail arrives newest first. A re-scan
// can change the time but never override a user's choice of role or dismissal.
func SaveInvitation(tx *sql.Tx, v Invitation) error {
	_, err := tx.Exec(`INSERT INTO interviews(id,job_id,starts_at,ends_at,review,source,revision,stamp,cancelled)
 VALUES(?,?,?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET starts_at=excluded.starts_at,ends_at=excluded.ends_at,
 revision=excluded.revision,stamp=excluded.stamp,cancelled=excluded.cancelled
 WHERE excluded.revision>interviews.revision OR (excluded.revision=interviews.revision AND
 (excluded.stamp>interviews.stamp OR (excluded.stamp=interviews.stamp AND excluded.cancelled>interviews.cancelled)))`,
		v.ID, v.JobID, v.Start, v.End, v.Review, v.Source, v.Sequence, v.Stamp, v.Cancelled)
	return err
}

func (s *Store) Interviews() ([]Interview, error) {
	rows, err := s.DB.Query(`SELECT i.id,j.id,j.company,j.title,i.starts_at,i.ends_at,i.review,i.source
 FROM interviews i JOIN jobs j ON i.job_id=j.id
 WHERE i.cancelled=0 AND i.hidden=0 AND i.starts_at<>'' ORDER BY i.starts_at,i.job_id,
 CASE i.source WHEN 'invite' THEN 0 WHEN 'manual' THEN 1 ELSE 2 END, i.review, i.ends_at DESC, i.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Interview{}
	for rows.Next() {
		var i Interview
		if err := rows.Scan(&i.ID, &i.JobID, &i.Company, &i.Title, &i.Start, &i.End, &i.Review, &i.Source); err != nil {
			return nil, err
		}
		// A scheduler and an interviewer may issue separate UIDs for one slot.
		// Keep both rows for revision tracking but show the best source only once.
		if n := len(list); n > 0 && list[n-1].Start == i.Start && list[n-1].JobID == i.JobID {
			continue
		}
		list = append(list, i)
	}
	return list, rows.Err()
}

type InterviewRole struct {
	JobID   int64  `json:"jobId"`
	Company string `json:"company"`
	Title   string `json:"title"`
}

func (s *Store) InterviewRoles() ([]InterviewRole, error) {
	rows, err := s.DB.Query(`SELECT id,company,title FROM jobs WHERE status IN ('applied','interviewing','offer') OR id IN (SELECT job_id FROM interviews WHERE hidden=0 AND cancelled=0) ORDER BY company,title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := []InterviewRole{}
	for rows.Next() {
		var i InterviewRole
		if err := rows.Scan(&i.JobID, &i.Company, &i.Title); err != nil {
			return nil, err
		}
		roles = append(roles, i)
	}
	return roles, rows.Err()
}

func InterviewTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

const interviewsTable = `CREATE TABLE IF NOT EXISTS interviews (
  id TEXT PRIMARY KEY,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  starts_at TEXT NOT NULL,
  ends_at TEXT NOT NULL DEFAULT '',
  review INTEGER NOT NULL DEFAULT 0,
  source TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 0,
  stamp TEXT NOT NULL,
  cancelled INTEGER NOT NULL DEFAULT 0,
  hidden INTEGER NOT NULL DEFAULT 0
)`
const interviewsIndex = `CREATE INDEX IF NOT EXISTS interviews_job ON interviews(job_id, starts_at);`

// A newer CLI may be sharing an older CRM's already-open replica.
func (s *Store) EnsureInterviews() error {
	if _, err := s.DB.Exec(interviewsTable); err != nil {
		return err
	}
	_, err := s.DB.Exec(interviewsIndex)
	return err
}

// ChangeInterview applies a user decision to all visible copies of this role's slot.
func (s *Store) ChangeInterview(id string, jobID int64, hide bool) error {
	return s.WithTx(func(tx *sql.Tx) error {
		var current int64
		var start string
		if err := tx.QueryRow("SELECT job_id, starts_at FROM interviews WHERE id=? AND hidden=0 AND cancelled=0", id).Scan(&current, &start); err != nil {
			return err
		}
		if hide {
			jobID = current
		}
		_, err := tx.Exec("UPDATE interviews SET job_id=?, review=0, hidden=? WHERE job_id=? AND starts_at=? AND hidden=0 AND cancelled=0", jobID, hide, current, start)
		return err
	})
}
