package triage

import (
	"database/sql"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/model"
	"github.com/moroz/reverse-ats/internal/normalize"
	"github.com/moroz/reverse-ats/internal/store"
)

type langSpec struct {
	name   *regexp.Regexp
	words  map[string]struct{}
	native *regexp.Regexp
}

func makeWordSet(words ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(words))
	for _, w := range words {
		m[w] = struct{}{}
	}
	return m
}

var langSpecs = map[string]langSpec{
	"dutch": {
		name:   regexp.MustCompile(`\b(dutch|nederlands|nederlandse)\b`),
		words:  makeWordSet("de", "het", "een", "van", "je", "jij", "jouw", "wij", "ons", "onze", "bij", "voor", "met", "zijn", "naar", "wordt", "werken", "ervaring", "kennis"),
		native: regexp.MustCompile(`vloeiend nederlands|beheersing van de nederlandse|nederlandse taal|nederlandstalig|nederlands (in woord en geschrift|is een must|vereist)`),
	},
	"german": {
		name:   regexp.MustCompile(`\b(german|deutsch|deutschkenntnisse)\b`),
		words:  makeWordSet("der", "die", "das", "und", "mit", "fur", "wir", "sie", "ihre", "eine", "einen", "bei", "zu", "uns", "erfahrung", "kenntnisse"),
		native: regexp.MustCompile(`flie(ss|ß)end(e)? deutsch|sehr gute deutschkenntnisse|deutsch in wort und schrift`),
	},
	"french": {
		name:   regexp.MustCompile(`\b(french|francais)\b`),
		words:  makeWordSet("le", "la", "les", "des", "et", "une", "pour", "avec", "nous", "vous", "votre", "dans", "sur", "experience"),
		native: regexp.MustCompile(`francais courant|maitrise du francais`),
	},
}

var (
	requiredWordRE  = regexp.MustCompile(`\b(fluent|fluency|native|excellent|proficien\w*|required|must|mandatory|essential|business[- ]level|vereist|verplicht)\b`)
	optionalWordRE  = regexp.MustCompile(`\b(plus|bonus|nice to have|advantage|preferred|welcome|helpful|pre)\b`)
	alphaWordsRE    = regexp.MustCompile(`[a-z]+`)
	sentenceSplitRE = regexp.MustCompile(`[.\n•;!?]`)
)

// RequiredLanguage returns the language a posting requires (or is written in), if it is in reject.
func RequiredLanguage(text string, reject []string) string {
	if len(reject) == 0 {
		return ""
	}
	t := strings.ToLower(normalize.StripDiacritics(text))
	words := alphaWordsRE.FindAllString(t, -1)
	sentences := sentenceSplitRE.Split(t, -1)
	for _, lang := range reject {
		spec, ok := langSpecs[strings.ToLower(lang)]
		if !ok {
			continue
		}
		if spec.native.MatchString(t) {
			return lang
		}
		for _, sentence := range sentences {
			if spec.name.MatchString(sentence) && requiredWordRE.MatchString(sentence) && !optionalWordRE.MatchString(sentence) {
				return lang
			}
		}
		if len(words) >= 60 {
			hits := 0
			for _, w := range words {
				if _, found := spec.words[w]; found {
					hits++
				}
			}
			if float64(hits)/float64(len(words)) > 0.12 {
				return lang
			}
		}
	}
	return ""
}

func ToYearly(amount float64, period string) float64 {
	switch period {
	case "month":
		return amount * 12
	case "hour":
		return amount * 1800
	case "":
		if amount < 20000 {
			return amount * 12
		}
	}
	return amount
}

func hasWord(hay, needle string) bool {
	if needle == "" {
		return false
	}
	re := regexp.MustCompile(`(^|[^a-z0-9])` + regexp.QuoteMeta(needle) + `([^a-z0-9]|$)`)
	return re.MatchString(hay)
}

func PrefilterJob(job model.JobRow, p config.Profile, now time.Time) []string {
	var reasons []string
	title := job.TitleNorm
	if title == "" {
		title = normalize.NormTitle(job.Title)
	}
	locRaw := ""
	if job.Location != nil {
		locRaw = *job.Location
	}
	loc := strings.ToLower(locRaw)
	locNorm := ""
	if job.LocationNorm != nil {
		locNorm = *job.LocationNorm
	}
	if locNorm == "" {
		locNorm = normalize.NormLocation(locRaw)
	}
	desc := ""
	if job.Description != nil {
		desc = *job.Description
	}

	for _, c := range p.ExcludeCompanies {
		if normalize.NormCompany(c) == job.CompanyNorm {
			reasons = append(reasons, "excluded company")
			break
		}
	}

	for _, kw := range p.ExcludeTitleKeywords {
		if hasWord(title, normalize.NormTitle(kw)) {
			reasons = append(reasons, fmt.Sprintf(`title has "%s"`, kw))
			break
		}
	}
	if len(p.RequireTitleKeywords) > 0 {
		matched := false
		for _, kw := range p.RequireTitleKeywords {
			if hasWord(title, normalize.NormTitle(kw)) {
				matched = true
				break
			}
		}
		if !matched {
			reasons = append(reasons, "title not a target role")
		}
	}

	cities := make([]string, len(p.Location.Cities))
	for i, c := range p.Location.Cities {
		cities[i] = normalize.NormLocation(c)
	}
	onsiteCities := make([]string, len(p.Location.OnsiteCities))
	for i, c := range p.Location.OnsiteCities {
		onsiteCities[i] = normalize.NormLocation(c)
	}
	locStripped := normalize.StripDiacritics(loc)
	inCity := false
	for _, c := range cities {
		if c != "" && (strings.Contains(locNorm, c) || strings.Contains(locStripped, c)) {
			inCity = true
			break
		}
	}
	inOnsiteCity := false
	for _, c := range onsiteCities {
		if c != "" && (strings.Contains(locNorm, c) || strings.Contains(locStripped, c)) {
			inOnsiteCity = true
			break
		}
	}

	for _, k := range p.Location.ExcludeLocationKeywords {
		if strings.Contains(loc, strings.ToLower(k)) {
			reasons = append(reasons, fmt.Sprintf(`location "%s"`, k))
			break
		}
	}

	mode := string(model.RemoteUnknown)
	if job.Remote != nil && *job.Remote != "" {
		mode = *job.Remote
	}
	if mode == string(model.RemoteRemote) || locNorm == "remote" {
		if !p.Location.AcceptRemote {
			reasons = append(reasons, "remote not wanted")
		}
	} else if mode == string(model.RemoteHybrid) {
		if !p.Location.AcceptHybrid {
			reasons = append(reasons, "hybrid not wanted")
		} else if len(cities) > 0 && locNorm != "" && !inCity {
			reasons = append(reasons, fmt.Sprintf("hybrid in %s", locRaw))
		}
	} else if mode == string(model.RemoteOnsite) {
		if len(onsiteCities) > 0 {
			if !inOnsiteCity {
				displayLoc := locRaw
				if displayLoc == "" {
					displayLoc = "unknown"
				}
				reasons = append(reasons, fmt.Sprintf("on-site outside local area (%s)", displayLoc))
			}
		} else if !p.Location.AcceptOnsite {
			reasons = append(reasons, "on-site not wanted")
		} else if len(cities) > 0 && locNorm != "" && !inCity {
			reasons = append(reasons, fmt.Sprintf("on-site in %s", locRaw))
		}
	} else if len(cities) > 0 && locNorm != "" && !inCity {
		reasons = append(reasons, fmt.Sprintf("location %s", locRaw))
	}

	if p.Salary != nil && p.Salary.MinYearly > 0 {
		rejectBelow := p.Salary.RejectIfBelow == nil || *p.Salary.RejectIfBelow
		if rejectBelow && job.SalaryMax != nil {
			jobCur := ""
			if job.SalaryCurrency != nil {
				jobCur = *job.SalaryCurrency
			}
			sameCur := jobCur == "" || p.Salary.Currency == "" || jobCur == p.Salary.Currency
			per := ""
			if job.SalaryPeriod != nil {
				per = *job.SalaryPeriod
			}
			yearly := ToYearly(*job.SalaryMax, per)
			if sameCur && yearly < p.Salary.MinYearly {
				reasons = append(reasons, fmt.Sprintf("salary max %d < %d", int(math.Round(yearly)), int(math.Round(p.Salary.MinYearly))))
			}
		}
	}

	if p.Languages != nil && len(p.Languages.RejectIfRequired) > 0 {
		if lang := RequiredLanguage(job.Title+"\n"+desc, p.Languages.RejectIfRequired); lang != "" {
			reasons = append(reasons, "requires "+lang)
		}
	}

	if p.MaxPostingAgeDays > 0 && job.PostedAt != nil && *job.PostedAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, *job.PostedAt); err == nil {
			ageDays := now.Sub(parsed).Hours() / 24
			if ageDays > float64(p.MaxPostingAgeDays) {
				reasons = append(reasons, fmt.Sprintf("posted %dd ago", int(math.Round(ageDays))))
			}
		}
	}
	return reasons
}

type PrefilterResult struct {
	Passed int `json:"passed"`
	Failed int `json:"failed"`
}

func RunPrefilter(st *store.Store, p config.Profile, all bool) (PrefilterResult, error) {
	q := "SELECT id, fingerprint, company, company_norm, title, title_norm, location, location_norm, remote, description, salary_min, salary_max, salary_currency, salary_period, company_domain, primary_url, posted_at, first_seen, last_seen, status, prefilter, score, triage_json, triaged_at, triage_model, applied_at, updated_at FROM jobs WHERE status = 'new'"
	if !all {
		q += " AND prefilter IS NULL"
	}
	rows, err := st.DB.Query(q)
	if err != nil {
		return PrefilterResult{}, err
	}
	var jobs []model.JobRow
	for rows.Next() {
		j, err := store.ScanJobRow(rows)
		if err != nil {
			rows.Close()
			return PrefilterResult{}, err
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return PrefilterResult{}, err
	}
	rows.Close()

	now := time.Now().UTC()
	var res PrefilterResult
	err = st.WithTx(func(tx *sql.Tx) error {
		nowStr := store.NowISO()
		for _, j := range jobs {
			reasons := PrefilterJob(j, p, now)
			if len(reasons) > 0 {
				res.Failed++
				joined := strings.Join(reasons, "; ")
				if _, err := tx.Exec(
					"UPDATE jobs SET prefilter = ?, status = 'skipped', updated_at = ? WHERE id = ?",
					"fail: "+joined, nowStr, j.ID,
				); err != nil {
					return err
				}
				if err := store.AddEventTx(tx, j.ID, "status", "prefilter", "new → skipped — "+joined); err != nil {
					return err
				}
			} else {
				res.Passed++
				if _, err := tx.Exec("UPDATE jobs SET prefilter = 'pass', updated_at = ? WHERE id = ?", nowStr, j.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return res, err
}
