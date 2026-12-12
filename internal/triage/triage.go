package triage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	jobhunt "github.com/moroz/reverse-ats"
	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
	"github.com/moroz/reverse-ats/internal/store"
)

func ProfileText(p config.Profile) string {
	l := p.Location
	boolStr := func(b bool) string {
		if b {
			return "ok"
		}
		return "no"
	}
	onsiteStr := boolStr(l.AcceptOnsite)
	if len(l.OnsiteCities) > 0 {
		onsiteStr = "only in " + strings.Join(l.OnsiteCities, ", ")
	}
	var lines []string
	if p.Summary != "" {
		lines = append(lines, p.Summary)
	}
	lines = append(lines, "Target titles: "+strings.Join(p.TargetTitles, ", "))
	if len(p.MustHave) > 0 {
		lines = append(lines, "Must have: "+strings.Join(p.MustHave, "; "))
	}
	if len(p.NiceToHave) > 0 {
		lines = append(lines, "Nice to have: "+strings.Join(p.NiceToHave, "; "))
	}
	if len(p.Dealbreakers) > 0 {
		lines = append(lines, "Dealbreakers: "+strings.Join(p.Dealbreakers, "; "))
	}
	lines = append(lines, fmt.Sprintf("Location: hybrid in %s; remote %s, hybrid %s, on-site %s",
		strings.Join(l.Cities, ", "), boolStr(l.AcceptRemote), boolStr(l.AcceptHybrid), onsiteStr))
	if p.Salary != nil && p.Salary.MinYearly > 0 {
		lines = append(lines, fmt.Sprintf("Minimum salary: %.0f %s/year", p.Salary.MinYearly, p.Salary.Currency))
	}
	return strings.Join(lines, "\n")
}

func JobText(j model.JobRow, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 7000
	}
	sal := "not stated"
	if j.SalaryMin != nil || j.SalaryMax != nil {
		sMin, sMax := "?", "?"
		if j.SalaryMin != nil {
			sMin = fmt.Sprintf("%.0f", *j.SalaryMin)
		}
		if j.SalaryMax != nil {
			sMax = fmt.Sprintf("%.0f", *j.SalaryMax)
		}
		cur, per := "", "?"
		if j.SalaryCurrency != nil {
			cur = *j.SalaryCurrency
		}
		if j.SalaryPeriod != nil && *j.SalaryPeriod != "" {
			per = *j.SalaryPeriod
		}
		sal = fmt.Sprintf("%s–%s %s/%s", sMin, sMax, cur, per)
	}
	loc := "?"
	if j.Location != nil && *j.Location != "" {
		loc = *j.Location
	}
	rem := "unknown"
	if j.Remote != nil && *j.Remote != "" {
		rem = *j.Remote
	}
	posted := "?"
	if j.PostedAt != nil && len(*j.PostedAt) >= 10 {
		posted = (*j.PostedAt)[:10]
	}
	desc := "(no description provided)"
	if j.Description != nil && strings.TrimSpace(*j.Description) != "" {
		desc = normalize.TruncateRunes(strings.TrimSpace(*j.Description), maxChars)
	}
	return strings.Join([]string{
		fmt.Sprintf(`<job_posting id="%d">`, j.ID),
		"Title: " + j.Title,
		"Company: " + j.Company,
		fmt.Sprintf("Location: %s (%s)", loc, rem),
		"Salary: " + sal,
		"Posted: " + posted,
		"",
		desc,
		"</job_posting>",
	}, "\n")
}

func loadTemplate(paths config.Paths) string {
	p := filepath.Join(paths.PromptDir, "triage.md")
	if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
		return string(b)
	}
	return jobhunt.DefaultTriagePrompt
}

func loadCV(paths config.Paths, p config.Profile) string {
	if p.CVPath == "" {
		return ""
	}
	cvPath := p.CVPath
	if !filepath.IsAbs(cvPath) {
		cvPath = filepath.Join(paths.Home, cvPath)
	}
	b, err := os.ReadFile(cvPath)
	if err != nil {
		return ""
	}
	return normalize.TruncateRunes(string(b), 6000)
}

func BuildPrompt(paths config.Paths, p config.Profile, j model.JobRow, cfg *config.LLMConfig) (system string, user string) {
	tmpl := loadTemplate(paths)
	cv := loadCV(paths, p)
	if cv == "" {
		cv = "(none)"
	}
	system = strings.ReplaceAll(tmpl, "{{PROFILE}}", ProfileText(p))
	system = strings.ReplaceAll(system, "{{CV}}", cv)
	maxChars := 7000
	if cfg != nil && cfg.MaxDescriptionChars > 0 {
		maxChars = cfg.MaxDescriptionChars
	}
	return system, JobText(j, maxChars)
}

func ParseTriage(text string) (model.TriageResult, error) {
	s := strings.IndexByte(text, '{')
	e := strings.LastIndexByte(text, '}')
	if s < 0 || e <= s {
		return model.TriageResult{}, fmt.Errorf("no JSON in model output: %s", normalize.TruncateRunes(text, 200))
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(text[s:e+1]), &raw); err != nil {
		return model.TriageResult{}, err
	}
	scoreFloat, ok := toFloat(raw["score"])
	if !ok || math.IsNaN(scoreFloat) || math.IsInf(scoreFloat, 0) {
		return model.TriageResult{}, errors.New("score missing")
	}
	score := int(math.Round(scoreFloat))
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}

	verdict, _ := raw["verdict"].(string)
	if verdict != "apply" && verdict != "maybe" && verdict != "skip" {
		switch {
		case score >= 75:
			verdict = "apply"
		case score >= 50:
			verdict = "maybe"
		default:
			verdict = "skip"
		}
	}

	oneLiner := ""
	if v, ok := raw["oneLiner"].(string); ok {
		oneLiner = normalize.TruncateRunes(v, 300)
	}

	var subscores map[string]int
	if m, ok := raw["subscores"].(map[string]any); ok {
		subscores = make(map[string]int, len(m))
		for k, v := range m {
			if f, ok := toFloat(v); ok {
				subscores[k] = int(math.Round(f))
			}
		}
	}

	toStrSlice := func(v any) []string {
		arr, ok := v.([]any)
		if !ok {
			return []string{}
		}
		out := make([]string, 0, min(len(arr), 8))
		for i, item := range arr {
			if i >= 8 {
				break
			}
			out = append(out, fmt.Sprint(item))
		}
		return out
	}

	return model.TriageResult{
		Score:     score,
		Verdict:   verdict,
		OneLiner:  oneLiner,
		Subscores: subscores,
		Pros:      toStrSlice(raw["pros"]),
		Cons:      toStrSlice(raw["cons"]),
		RedFlags:  toStrSlice(raw["redFlags"]),
	}, nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func SaveTriage(st *store.Store, jobID int64, r model.TriageResult, modelName string, p config.Profile) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	now := store.NowISO()
	if _, err := st.DB.Exec(
		"UPDATE jobs SET score = ?, triage_json = ?, triaged_at = ?, triage_model = ?, updated_at = ? WHERE id = ?",
		r.Score, string(b), now, modelName, now, jobID,
	); err != nil {
		return err
	}
	if err := st.AddEvent(jobID, "triage", "triage:"+modelName, fmt.Sprintf("%d %s — %s", r.Score, r.Verdict, r.OneLiner)); err != nil {
		return err
	}
	job, err := st.GetJob(jobID)
	if err != nil || job == nil {
		return err
	}
	if job.Status == model.StatusNew && r.Verdict == "skip" && r.Score < p.EffectiveAutoSkipBelow() {
		return st.SetStatus(jobID, model.StatusSkipped, "triage:"+modelName, fmt.Sprintf("score %d", r.Score))
	}
	return nil
}

func PendingTriage(st *store.Store, limit int) ([]model.JobRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := st.DB.Query(
		`SELECT id, fingerprint, company, company_norm, title, title_norm, location, location_norm, remote, description,
		   salary_min, salary_max, salary_currency, salary_period, company_domain, primary_url, posted_at, first_seen, last_seen,
		   status, prefilter, score, triage_json, triaged_at, triage_model, applied_at, queue_rank, updated_at
		 FROM jobs WHERE status = 'new' AND prefilter = 'pass' AND score IS NULL
		 ORDER BY first_seen DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.JobRow
	for rows.Next() {
		j, err := store.ScanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

type RunResult struct {
	Done   int `json:"done"`
	Failed int `json:"failed"`
}

func RunTriage(ctx context.Context, st *store.Store, paths config.Paths, p config.Profile, cfg config.LLMConfig, limit int) (RunResult, error) {
	jobs, err := PendingTriage(st, limit)
	if err != nil {
		return RunResult{}, err
	}
	modelLabel := cfg.Model
	if modelLabel == "" && len(cfg.Command) > 0 {
		modelLabel = strings.Join(cfg.Command, " ")
	}
	if modelLabel == "" {
		modelLabel = "default"
	}
	fullModel := cfg.Provider + ":" + modelLabel

	concurrency := cfg.Concurrency
	if concurrency < 1 {
		concurrency = 3
	}
	if concurrency > len(jobs) && len(jobs) > 0 {
		concurrency = len(jobs)
	}

	var mu sync.Mutex
	var res RunResult
	ch := make(chan model.JobRow, len(jobs))
	for _, j := range jobs {
		ch <- j
	}
	close(ch)

	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				sys, usr := BuildPrompt(paths, p, j, &cfg)
				raw, err := Complete(ctx, cfg, sys, usr)
				if err == nil {
					var tr model.TriageResult
					tr, err = ParseTriage(raw)
					if err == nil {
						mu.Lock()
						err = SaveTriage(st, j.ID, tr, fullModel, p)
						if err == nil {
							res.Done++
							slog.Info("triaged job", "job_id", j.ID, "score", tr.Score, "verdict", tr.Verdict, "company", j.Company, "title", j.Title)
						} else {
							res.Failed++
							slog.Error("save triage failed", "job_id", j.ID, "company", j.Company, "err", err)
						}
						mu.Unlock()
						continue
					}
				}
				mu.Lock()
				res.Failed++
				slog.Error("triage failed", "job_id", j.ID, "company", j.Company, "err", err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return res, nil
}

type ExportBatchResult struct {
	File        string `json:"file"`
	ResultsFile string `json:"resultsFile"`
	Count       int    `json:"count"`
}

var replyOnlyRE = regexp.MustCompile(`(?s)Reply with ONLY a JSON object.*$`)

func ExportBatch(st *store.Store, paths config.Paths, p config.Profile, limit int) (ExportBatchResult, error) {
	if limit <= 0 {
		limit = 25
	}
	jobs, err := PendingTriage(st, limit)
	if err != nil {
		return ExportBatchResult{}, err
	}
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	dir := filepath.Join(paths.DataDir, "triage")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ExportBatchResult{}, err
	}
	file := filepath.Join(dir, "batch-"+stamp+".md")
	resultsFile := filepath.Join(dir, "results-"+stamp+".json")

	cv := loadCV(paths, p)
	if cv == "" {
		cv = "(none)"
	}
	sys := loadTemplate(paths)
	sys = strings.ReplaceAll(sys, "{{PROFILE}}", ProfileText(p))
	sys = strings.ReplaceAll(sys, "{{CV}}", cv)
	sys = strings.TrimSpace(replyOnlyRE.ReplaceAllString(sys, ""))

	var b strings.Builder
	fmt.Fprintf(&b, "# Triage batch (%d postings)\n\n", len(jobs))
	b.WriteString("Score every posting below using the rubric. Write the results as a JSON **array** to:\n\n")
	fmt.Fprintf(&b, "    %s\n\n", resultsFile)
	b.WriteString(`Each element: {"id": <posting id>, "score": 0-100, "verdict": "apply"|"maybe"|"skip", "oneLiner": "...", "subscores": {...}, "pros": [], "cons": [], "redFlags": []}` + "\n\n")
	fmt.Fprintf(&b, "Then run: jobhunt triage import %s\n\n", resultsFile)
	b.WriteString("## Rubric\n")
	b.WriteString(sys + "\n\n")
	b.WriteString("## Postings\n")
	for _, j := range jobs {
		b.WriteString(JobText(j, 5000) + "\n\n")
	}

	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		return ExportBatchResult{}, err
	}
	return ExportBatchResult{File: file, ResultsFile: resultsFile, Count: len(jobs)}, nil
}

type ImportResult struct {
	Imported int      `json:"imported"`
	Errors   []string `json:"errors"`
}

func ImportResults(st *store.Store, p config.Profile, file, modelName string) (ImportResult, error) {
	if modelName == "" {
		modelName = "agent"
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ImportResult{}, err
	}
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err != nil {
		return ImportResult{}, errors.New("results file must be a JSON array")
	}
	res := ImportResult{Errors: []string{}}
	for _, o := range arr {
		idF, ok := toFloat(o["id"])
		if !ok || idF <= 0 {
			res.Errors = append(res.Errors, fmt.Sprintf("invalid id %v", o["id"]))
			continue
		}
		id := int64(idF)
		job, err := st.GetJob(id)
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
			continue
		}
		if job == nil {
			res.Errors = append(res.Errors, fmt.Sprintf("unknown id %d", id))
			continue
		}
		encoded, _ := json.Marshal(o)
		tr, err := ParseTriage(string(encoded))
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
			continue
		}
		if err := SaveTriage(st, id, tr, modelName, p); err != nil {
			res.Errors = append(res.Errors, err.Error())
			continue
		}
		res.Imported++
	}
	return res, nil
}

// Shortlist selects the top N scored new/shortlisted jobs, optionally marks them shortlisted, and writes data/shortlist.md.
func Shortlist(st *store.Store, paths config.Paths, n int, mark bool) ([]model.JobRow, error) {
	if n <= 0 {
		n = 20
	}
	rows, err := st.DB.Query(
		`SELECT id, fingerprint, company, company_norm, title, title_norm, location, location_norm, remote, description,
		   salary_min, salary_max, salary_currency, salary_period, company_domain, primary_url, posted_at, first_seen, last_seen,
		   status, prefilter, score, triage_json, triaged_at, triage_model, applied_at, queue_rank, updated_at
		 FROM jobs
		 WHERE status IN ('new', 'shortlisted') AND score IS NOT NULL
		 ORDER BY score DESC, first_seen DESC LIMIT ?`,
		n,
	)
	if err != nil {
		return nil, err
	}
	var jobs []model.JobRow
	for rows.Next() {
		j, err := store.ScanJobRow(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if mark {
		for i := range jobs {
			if jobs[i].Status == model.StatusNew {
				scoreVal := 0
				if jobs[i].Score != nil {
					scoreVal = *jobs[i].Score
				}
				if err := st.SetStatus(jobs[i].ID, model.StatusShortlisted, "shortlist", fmt.Sprintf("score %d", scoreVal)); err != nil {
					return nil, err
				}
				jobs[i].Status = model.StatusShortlisted
			}
		}
	}

	esc := func(v string) string { return strings.ReplaceAll(v, "|", `\|`) }
	var b strings.Builder
	fmt.Fprintf(&b, "# Shortlist — %s\n\n", time.Now().UTC().Format("2006-01-02"))
	b.WriteString("| # | Score | Company | Role | Location | Why |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	for _, j := range jobs {
		scoreStr := "–"
		if j.Score != nil {
			scoreStr = fmt.Sprintf("%d", *j.Score)
		}
		loc := ""
		if j.Location != nil {
			loc = *j.Location
		}
		if j.Remote != nil && *j.Remote != "" && *j.Remote != string(model.RemoteUnknown) {
			if loc != "" {
				loc += " "
			}
			loc += "(" + *j.Remote + ")"
		}
		oneLiner := ""
		if tr := store.ParseTriageJSON(j.TriageJSON); tr != nil {
			oneLiner = tr.OneLiner
		}
		fmt.Fprintf(&b, "| %d | %s | %s | [%s](%s) | %s | %s |\n",
			j.ID, scoreStr, esc(j.Company), esc(j.Title), j.PrimaryURL, esc(loc), esc(oneLiner))
	}
	b.WriteString("\nMark as applied: `jobhunt applied <id>`, or use the CRM: `jobhunt crm`\n")

	if err := os.MkdirAll(paths.DataDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(paths.DataDir, "shortlist.md"), []byte(b.String()), 0o644); err != nil {
		return nil, err
	}
	return jobs, nil
}
