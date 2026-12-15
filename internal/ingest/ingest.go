package ingest

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
	"github.com/moroz/reverse-ats/internal/store"
)

const (
	FuzzyTitleThreshold = 0.8
	FuzzyWindowDays     = 60
)

var aggURLRE = regexp.MustCompile(`(?i)linkedin|indeed`)

type Stats struct {
	Inserted int      `json:"inserted"`
	Merged   int      `json:"merged"`
	Invalid  int      `json:"invalid"`
	Files    int      `json:"files,omitempty"`
	Errors   []string `json:"errors"`
}

func parseFlexibleFloat(v any) *float64 {
	switch n := v.(type) {
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return &n
		}
	case json.Number:
		if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f
		}
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return nil
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f
		}
	}
	return nil
}

func parseFlexibleDate(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
		time.RFC1123Z,
		time.RFC1123,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	}
	return ""
}

func ValidateRawMap(o map[string]any) (*model.RawJob, string) {
	if o == nil {
		return nil, "not an object"
	}
	getStr := func(k string) string {
		if v, ok := o[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	for _, k := range []string{"source", "url", "title", "company"} {
		if getStr(k) == "" {
			return nil, "missing " + k
		}
	}
	rawURL := getStr("url")
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || (u.Host == "" && u.Opaque == "" && u.Path == "") {
		return nil, "bad url " + rawURL
	}

	j := &model.RawJob{
		Source:  strings.ToLower(getStr("source")),
		URL:     rawURL,
		Title:   trimRunes(getStr("title"), 300),
		Company: trimRunes(getStr("company"), 200),
	}
	if v, ok := o["externalId"]; ok && v != nil {
		j.ExternalID = fmt.Sprint(v)
	}
	if loc := getStr("location"); loc != "" {
		j.Location = trimRunes(loc, 200)
	}
	if rem := getStr("remote"); model.IsValidRemote(rem) {
		j.Remote = rem
	}
	if desc, ok := o["description"].(string); ok && desc != "" {
		j.Description = trimRunes(normalize.HTMLToText(desc), 40000)
	}
	j.SalaryMin = parseFlexibleFloat(o["salaryMin"])
	j.SalaryMax = parseFlexibleFloat(o["salaryMax"])
	if cur := strings.ToUpper(getStr("salaryCurrency")); cur != "" {
		if len(cur) > 3 {
			cur = cur[:3]
		}
		j.SalaryCurrency = cur
	}
	if per := getStr("salaryPeriod"); per == "year" || per == "month" || per == "hour" {
		j.SalaryPeriod = per
	}
	if posted := getStr("postedAt"); posted != "" {
		j.PostedAt = parseFlexibleDate(posted)
	}
	if cd := getStr("companyDomain"); cd != "" {
		cd = strings.TrimPrefix(strings.TrimPrefix(cd, "https://"), "http://")
		cd = strings.SplitN(cd, "/", 2)[0]
		j.CompanyDomain = normalize.BaseDomain(cd)
	}
	j.EmploymentType = getStr("employmentType")
	j.ScrapedAt = getStr("scrapedAt")
	return j, ""
}

func trimRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

type dupQuery struct {
	URL          string
	Source       string
	ExternalID   string
	FP           string
	CompanyNorm  string
	TitleNorm    string
	LocationNorm string
}

func findDuplicateTx(q store.DBTX, j dupQuery) (int64, error) {
	var id int64
	err := q.QueryRow("SELECT job_id FROM sightings WHERE url = ? LIMIT 1", j.URL).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	if j.ExternalID != "" {
		err = q.QueryRow("SELECT job_id FROM sightings WHERE source = ? AND external_id = ? LIMIT 1", j.Source, j.ExternalID).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}

	err = q.QueryRow("SELECT id FROM jobs WHERE fingerprint = ? ORDER BY id LIMIT 1", j.FP).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	since := time.Now().UTC().AddDate(0, 0, -FuzzyWindowDays).Format("2006-01-02T15:04:05.000Z")
	rows, err := q.Query(
		`SELECT id, title_norm, location_norm FROM jobs
		 WHERE (company_norm = ? OR company_norm LIKE ? || ' %' OR ? LIKE company_norm || ' %') AND last_seen >= ?`,
		j.CompanyNorm, j.CompanyNorm, j.CompanyNorm, since,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	mine := normalize.TitleTokens(j.TitleNorm)
	var bestID int64
	bestSim := 0.0
	for rows.Next() {
		var cid int64
		var ctitle string
		var cloc sql.NullString
		if err := rows.Scan(&cid, &ctitle, &cloc); err != nil {
			return 0, err
		}
		if !normalize.LocationsCompatible(cloc.String, j.LocationNorm) {
			continue
		}
		sim := normalize.Jaccard(mine, normalize.TitleTokens(ctitle))
		if sim >= FuzzyTitleThreshold && (bestID == 0 || sim > bestSim) {
			bestID = cid
			bestSim = sim
		}
	}
	return bestID, rows.Err()
}

// IngestMaps validates, normalizes, deduplicates, and inserts/merges raw JSON objects.
func IngestMaps(st *store.Store, raws []map[string]any) (Stats, error) {
	stats := Stats{Errors: []string{}}
	now := store.NowISO()
	err := st.WithTx(func(tx *sql.Tx) error {
		for _, r := range raws {
			job, vErr := ValidateRawMap(r)
			if job == nil {
				stats.Invalid++
				if len(stats.Errors) < 20 {
					stats.Errors = append(stats.Errors, vErr)
				}
				continue
			}

			canonURL := normalize.CanonicalURL(job.URL)
			companyNorm := normalize.NormCompany(job.Company)
			titleNorm := normalize.NormTitle(job.Title)
			locationNorm := normalize.NormLocation(job.Location)
			fp := normalize.Fingerprint(companyNorm, titleNorm, locationNorm)
			remote := job.Remote
			if remote == "" {
				remote = string(normalize.DetectRemote(job.Location, job.Title))
			}
			domain := job.CompanyDomain
			if domain == "" {
				domain = normalize.EmployerDomainFromURL(canonURL)
			}

			dupID, err := findDuplicateTx(tx, dupQuery{
				URL: canonURL, Source: job.Source, ExternalID: job.ExternalID,
				FP: fp, CompanyNorm: companyNorm, TitleNorm: titleNorm, LocationNorm: locationNorm,
			})
			if err != nil {
				return err
			}
			if dupID > 0 {
				ex, err := store.GetJobTx(tx, dupID)
				if err != nil {
					return err
				}
				exDesc := ""
				if ex.Description != nil {
					exDesc = *ex.Description
				}
				longerDesc := exDesc
				descChanged := 0
				if len(job.Description) > len(exDesc) {
					longerDesc = job.Description
					descChanged = 1
				}

				preferURL := ex.PrimaryURL
				if job.Source != "linkedin" && job.Source != "indeed" && aggURLRE.MatchString(ex.PrimaryURL) {
					preferURL = canonURL
				}

				_, err = tx.Exec(
					`UPDATE jobs SET last_seen = ?, description = ?, primary_url = ?,
					   location = COALESCE(location, ?), location_norm = COALESCE(NULLIF(location_norm, ''), ?),
					   remote = CASE WHEN remote IS NULL OR remote = 'unknown' THEN ? ELSE remote END,
					   salary_min = COALESCE(salary_min, ?), salary_max = COALESCE(salary_max, ?),
					   salary_currency = COALESCE(salary_currency, ?), salary_period = COALESCE(salary_period, ?),
					   posted_at = COALESCE(posted_at, ?), company_domain = COALESCE(company_domain, ?),
					   prefilter = CASE WHEN ? THEN NULL ELSE prefilter END,
					   updated_at = ?
					 WHERE id = ?`,
					now, optStr(longerDesc), preferURL,
					optStr(job.Location), locationNorm, remote,
					job.SalaryMin, job.SalaryMax, optStr(job.SalaryCurrency), optStr(job.SalaryPeriod),
					optStr(job.PostedAt), optStr(domain), descChanged, now, dupID,
				)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(
					"INSERT OR IGNORE INTO sightings (job_id, source, url, external_id, seen_at) VALUES (?, ?, ?, ?, ?)",
					dupID, job.Source, canonURL, optStr(job.ExternalID), now,
				); err != nil {
					return err
				}
				stats.Merged++
				continue
			}

			res, err := tx.Exec(
				`INSERT INTO jobs (fingerprint, company, company_norm, title, title_norm, location, location_norm, remote, description,
				   salary_min, salary_max, salary_currency, salary_period, company_domain, primary_url, posted_at, first_seen, last_seen, status, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'new', ?)`,
				fp, job.Company, companyNorm, job.Title, titleNorm, optStr(job.Location), locationNorm, remote, optStr(job.Description),
				job.SalaryMin, job.SalaryMax, optStr(job.SalaryCurrency), optStr(job.SalaryPeriod), optStr(domain),
				canonURL, optStr(job.PostedAt), now, now, now,
			)
			if err != nil {
				return err
			}
			newID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(
				"INSERT OR IGNORE INTO sightings (job_id, source, url, external_id, seen_at) VALUES (?, ?, ?, ?, ?)",
				newID, job.Source, canonURL, optStr(job.ExternalID), now,
			); err != nil {
				return err
			}
			stats.Inserted++
		}
		return nil
	})
	return stats, err
}

// IngestRawJobs convenience helper for strongly typed RawJob slices.
func IngestRawJobs(st *store.Store, jobs []model.RawJob) (Stats, error) {
	raws := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		b, err := json.Marshal(j)
		if err != nil {
			return Stats{}, err
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return Stats{}, err
		}
		raws = append(raws, m)
	}
	return IngestMaps(st, raws)
}

// IngestReader parses JSONL from an io.Reader (file or stdin) and ingests into the store.
func IngestReader(st *store.Store, r io.Reader, label string) (Stats, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	var raws []map[string]any
	invalid := 0
	var parseErrs []string
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var m map[string]any
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			invalid++
			if len(parseErrs) < 20 {
				parseErrs = append(parseErrs, fmt.Sprintf("%s:%d invalid JSON", label, lineNo))
			}
			continue
		}
		raws = append(raws, m)
	}
	if err := scanner.Err(); err != nil {
		return Stats{}, err
	}
	stats, err := IngestMaps(st, raws)
	if err != nil {
		return Stats{}, err
	}
	stats.Invalid += invalid
	for i, e := range stats.Errors {
		stats.Errors[i] = fmt.Sprintf("%s: %s", label, e)
	}
	stats.Errors = append(parseErrs, stats.Errors...)
	if len(stats.Errors) > 20 {
		stats.Errors = stats.Errors[:20]
	}
	return stats, nil
}

// IngestFiles reads specified JSONL files (or all *.jsonl in rawDir) and moves processed rawDir files to rawDir/ingested/.
func IngestFiles(st *store.Store, rawDir string, files []string) (Stats, error) {
	var list []string
	if len(files) > 0 {
		list = files
	} else {
		if err := os.MkdirAll(rawDir, 0o755); err != nil {
			return Stats{}, err
		}
		entries, err := os.ReadDir(rawDir)
		if err != nil {
			return Stats{}, err
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
				list = append(list, filepath.Join(rawDir, e.Name()))
			}
		}
		sort.Strings(list)
	}

	absRaw, _ := filepath.Abs(rawDir)
	total := Stats{Errors: []string{}}
	for _, f := range list {
		var r io.ReadCloser
		var label string
		if f == "-" {
			r = io.NopCloser(os.Stdin)
			label = "stdin"
		} else {
			fp, err := os.Open(f)
			if err != nil {
				return total, err
			}
			r = fp
			label = filepath.Base(f)
		}
		s, err := IngestReader(st, r, label)
		_ = r.Close()
		if err != nil {
			return total, err
		}
		total.Inserted += s.Inserted
		total.Merged += s.Merged
		total.Invalid += s.Invalid
		total.Errors = append(total.Errors, s.Errors...)
		total.Files++

		if f != "-" {
			absFile, _ := filepath.Abs(f)
			if absRaw != "" && strings.HasPrefix(absFile, absRaw+string(os.PathSeparator)) {
				ingestedDir := filepath.Join(absRaw, "ingested")
				if err := os.MkdirAll(ingestedDir, 0o755); err == nil {
					_ = os.Rename(absFile, filepath.Join(ingestedDir, filepath.Base(absFile)))
				}
			}
		}
		slog.Info("ingested source", "source", label, "inserted", s.Inserted, "merged", s.Merged, "invalid", s.Invalid)
	}
	return total, nil
}

// MergeJobs merges dropID into keepID, preserving the most advanced CRM status and all sightings/events.
func MergeJobs(st *store.Store, keepID, dropID int64) error {
	return st.WithTx(func(tx *sql.Tx) error {
		keep, err := store.GetJobTx(tx, keepID)
		if err != nil {
			return err
		}
		drop, err := store.GetJobTx(tx, dropID)
		if err != nil {
			return err
		}
		if keep == nil || drop == nil {
			return nil
		}
		if _, err := tx.Exec("UPDATE OR IGNORE sightings SET job_id = ? WHERE job_id = ?", keepID, dropID); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE events SET job_id = ? WHERE job_id = ?", keepID, dropID); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE interviews SET job_id = ? WHERE job_id = ?", keepID, dropID); err != nil {
			return err
		}
		status := keep.Status
		if model.StatusRank(drop.Status) > model.StatusRank(keep.Status) {
			status = drop.Status
		}
		desc := keep.Description
		keepLen := 0
		if keep.Description != nil {
			keepLen = len(*keep.Description)
		}
		if drop.Description != nil && len(*drop.Description) > keepLen {
			desc = drop.Description
		}
		_, err = tx.Exec(
			`UPDATE jobs SET status = ?, description = ?, applied_at = COALESCE(applied_at, ?), score = COALESCE(score, ?),
			   triage_json = COALESCE(triage_json, ?), company_domain = COALESCE(company_domain, ?),
			   first_seen = MIN(first_seen, ?), last_seen = MAX(last_seen, ?), updated_at = ?
			 WHERE id = ?`,
			string(status), desc, drop.AppliedAt, drop.Score, drop.TriageJSON, drop.CompanyDomain,
			drop.FirstSeen, drop.LastSeen, store.NowISO(), keepID,
		)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM jobs WHERE id = ?", dropID); err != nil {
			return err
		}
		return store.AddEventTx(tx, keepID, "note", "dedup", fmt.Sprintf("merged duplicate #%d (%s — %s)", dropID, drop.Company, drop.Title))
	})
}

// DedupPass re-runs fuzzy duplicate detection across the entire database.
func DedupPass(st *store.Store) (int, error) {
	type liteJob struct {
		ID           int64
		CompanyNorm  string
		TitleNorm    string
		LocationNorm string
		Fingerprint  string
	}
	rows, err := st.DB.Query("SELECT id, company_norm, title_norm, COALESCE(location_norm, ''), fingerprint FROM jobs ORDER BY id")
	if err != nil {
		return 0, err
	}
	var jobs []liteJob
	for rows.Next() {
		var j liteJob
		if err := rows.Scan(&j.ID, &j.CompanyNorm, &j.TitleNorm, &j.LocationNorm, &j.Fingerprint); err != nil {
			rows.Close()
			return 0, err
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	alive := make(map[int64]bool, len(jobs))
	byCompany := make(map[string][]liteJob)
	for _, j := range jobs {
		alive[j.ID] = true
		key := strings.SplitN(j.CompanyNorm, " ", 2)[0]
		byCompany[key] = append(byCompany[key], j)
	}

	merged := 0
	for _, group := range byCompany {
		for i := 0; i < len(group); i++ {
			a := group[i]
			if !alive[a.ID] {
				continue
			}
			for k := i + 1; k < len(group); k++ {
				b := group[k]
				if !alive[b.ID] {
					continue
				}
				sameCo := a.CompanyNorm == b.CompanyNorm ||
					strings.HasPrefix(a.CompanyNorm, b.CompanyNorm+" ") ||
					strings.HasPrefix(b.CompanyNorm, a.CompanyNorm+" ")
				if !sameCo {
					continue
				}
				same := a.Fingerprint == b.Fingerprint ||
					(normalize.LocationsCompatible(a.LocationNorm, b.LocationNorm) &&
						normalize.Jaccard(normalize.TitleTokens(a.TitleNorm), normalize.TitleTokens(b.TitleNorm)) >= FuzzyTitleThreshold)
				if same {
					if err := MergeJobs(st, a.ID, b.ID); err != nil {
						return merged, err
					}
					delete(alive, b.ID)
					merged++
				}
			}
		}
	}
	return merged, nil
}

func optStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
