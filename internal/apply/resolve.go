package apply

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/moroz/reverse-ats/internal/config"
)

type JobTarget struct {
	ID                     int64
	Company                string
	Title                  string
	Score                  *int
	URL                    string
	ATS                    string
	ScrapedSource          string
	EmailAlias             string
	SalaryAsk              string
	CVPath                 string
	CVFilename             string
	CoverLetter            string
	CoverLetterPDFPath     string
	CoverLetterPDFFilename string
	CurrentCompany         string
	PreferredLocs          []string
	GreenhouseBoard        string
	GreenhouseToken        string
	CustomAnswers          map[string]any
	Schema                 *FormSchema
}

type ResolvedFieldAnswer struct {
	Value any
	Kind  string // text | number | date | location | boolean | select | multiselect
}

var (
	nonAlnumRE          = regexp.MustCompile(`[^a-z0-9]+`)
	nonFileSafeRE       = regexp.MustCompile(`[^a-zA-Z0-9]+`)
	legalConsentRE      = regexp.MustCompile(`(?i)privacy policy|privacy notice|consent|signature|sign your|retaining your data|data retention|gdpr|terms and conditions|politically exposed|\bpep\b|sanctions|background check|i certify|i declare|i acknowledge|i agree to|equal opportunity|gender identity|race/ethnicity|veteran status|disability status`)
	essayTitleRE        = regexp.MustCompile(`(?i)(why do you|why are you|why us\b|why this|why [a-z0-9][a-z0-9 ._-]{1,30}\?|tell us about|describe a\b|describe your|describe how|outline your|walk us through|share a\b|what excites|what interests|what motivates|what draws|what attracted|cover letter|motivation letter|motivational letter|letter of motivation|anything else|additional information|additional notes|about yourself|project you|proudest|proud of|challenge you|difficult problem|hardest problem|your experience with|experience building|how would you|how have you|in your own words|pitch yourself|favorite.*and why|what makes you)`)
	factualTitleRE      = regexp.MustCompile(`(?i)^(first name|last name|full name|legal name|preferred name|name|email|email address|phone|phone number|mobile|pronouns|preferred pronouns|location|city|country|timezone|time zone|address|mailing address|website|portfolio|github|linkedin|twitter|x url|current company|current employer|current title|notice period|start date|earliest start date|available start date|referred by|referral)\s*\*?$|\b(linkedin|github|portfolio url|website url|personal website|salary|compensation|expected pay|rate expectation|notice period|earliest start|start date|when can you start|when could you start|visa|sponsorship|work authori[sz]ation|authori[sz]ed to work|eligible to work|right to work|passport|pronouns|how many years|years of experience|how did you hear|where did you (find|hear|learn)|referred you|timezone|time zone|country of residence|currently located|currently based|where are you (located|based))\b`)
	highTierCompanyRE   = regexp.MustCompile(`(?i)(polar|clickhouse|ashby|alpaca|together|elevenlabs|linear|resend|depot|netbird|clipbook|coder)`)
	nlTierCompanyRE     = regexp.MustCompile(`(?i)(saas\.group|saasgroup|talk360|catawiki|fidamy|greenflux|flexport|nebius)`)
	hearAboutBoardRE    = regexp.MustCompile(`(?i)website|job board|career platform`)
	hearAboutUserRE     = regexp.MustCompile(`(?i)user`)
)

func CompanyEmail(company string, prof config.ApplicantProfile) string {
	if strings.EqualFold(prof.EmailMode, "static") && prof.Email != "" {
		return prof.Email
	}
	domain := strings.TrimLeft(strings.TrimSpace(prof.EmailDomain), "@")
	if domain == "" {
		return prof.Email
	}
	slug := nonAlnumRE.ReplaceAllString(strings.ToLower(company), "")
	if slug == "" {
		return prof.Email
	}
	return slug + "@" + domain
}

func CVFilename(title, company, prefix string) string {
	if strings.TrimSpace(prefix) == "" {
		prefix = "CV"
	}
	clean := func(s string) string {
		s = nonFileSafeRE.ReplaceAllString(strings.TrimSpace(s), "_")
		return strings.Trim(s, "_")
	}
	return fmt.Sprintf("%s_%s_%s.pdf", clean(prefix), clean(title), clean(company))
}

// IsManualOnlyField reports whether a form field is a legal, consent, signature, PEP,
// or voluntary demographic/EEO field that must never be auto-filled by AI or Playwright.
func IsManualOnlyField(title string) bool {
	return legalConsentRE.MatchString(strings.ToLower(strings.TrimSpace(title)))
}

// IsEssayTitle reports whether a question title looks like an open-ended essay,
// motivation, cover-letter, or project-story prompt.
func IsEssayTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" || IsManualOnlyField(t) {
		return false
	}
	return essayTitleRE.MatchString(t)
}

// IsEssayField distinguishes open-ended prose/essay/motivation/project-story fields
// from deterministic or factual fields (name, email, phone, links, salary, notice,
// location, timezone, visa/work auth, years of experience, referral, pronouns,
// booleans, selects/dropdowns with options, and file uploads).
func IsEssayField(f FormField) bool {
	if strings.HasPrefix(f.Path, "_systemfield_") {
		return false
	}
	title := strings.TrimSpace(f.Title)
	if IsManualOnlyField(title) {
		return false
	}
	if len(f.Options) > 0 {
		return false
	}
	ft := strings.ToLower(strings.TrimSpace(f.Type))
	switch ft {
	case "boolean", "checkbox", "file", "date", "number", "salary", "phone", "email", "location",
		"valueselect", "multiselect", "multi_value_single_select", "multi_value_multi_select",
		"select", "radio", "dropdown", "score":
		return false
	}
	if essayTitleRE.MatchString(title) {
		return true
	}
	if ft == "longtext" || ft == "textarea" || ft == "long_text" {
		if factualTitleRE.MatchString(title) {
			return false
		}
		return true
	}
	return false
}

// CountEssayFields computes total, required, and unanswered essay counts for a form schema
// against the raw saved answers map.
func CountEssayFields(fields []FormField, rawAnswers map[string]any) (total, required, unanswered int) {
	isAnswered := func(f FormField) bool {
		if len(rawAnswers) == 0 {
			return false
		}
		check := func(k string) bool {
			if k == "" {
				return false
			}
			v, ok := rawAnswers[k]
			if !ok || v == nil {
				return false
			}
			if s, ok := v.(string); ok {
				return strings.TrimSpace(s) != ""
			}
			return true
		}
		return check(f.Path) || check(f.Title)
	}
	for _, f := range fields {
		if !IsEssayField(f) {
			continue
		}
		total++
		if f.Required {
			required++
		}
		if !isAnswered(f) {
			unanswered++
		}
	}
	return total, required, unanswered
}

// CalibratedAnnualSalary computes the calibrated EUR/year salary ask for a company from ApplicantProfile tiers.
func CalibratedAnnualSalary(company string, prof config.ApplicantProfile) int {
	return calibratedAnnualSalary(company, prof)
}

func calibratedAnnualSalary(company string, prof config.ApplicantProfile) int {
	t := prof.SalaryTierAnnualEur
	if highTierCompanyRE.MatchString(company) && t.High > 0 {
		return t.High
	}
	if nlTierCompanyRE.MatchString(company) && t.NL > 0 {
		return t.NL
	}
	if t.Mid > 0 {
		return t.Mid
	}
	if prof.SalaryFloorEurYear > 0 {
		return prof.SalaryFloorEurYear
	}
	return 95000
}

func formatThousands(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
	}
	for i := rem; i < len(s); i += 3 {
		if len(out) > 0 {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	return string(out)
}

func findOption(opts []string, match func(lower string) bool) string {
	for _, o := range opts {
		if match(strings.ToLower(o)) {
			return o
		}
	}
	return ""
}

// ResolveAnswer deterministically resolves an ATS form field using saved DB answers first,
// then verified ApplicantProfile facts. Consent/privacy/signature fields always return nil.
func ResolveAnswer(prof config.ApplicantProfile, job JobTarget, field FormField) *ResolvedFieldAnswer {
	title := strings.TrimSpace(field.Title)
	tl := strings.ToLower(title)
	ftype := strings.ToLower(strings.TrimSpace(field.Type))
	opts := field.Options

	// Never auto-fill consent, privacy policy, or legal signature fields.
	if legalConsentRE.MatchString(tl) {
		return nil
	}

	// 1. Saved per-job DB answers (keyed by field.Path or exact field.Title).
	if job.CustomAnswers != nil {
		override, exists := job.CustomAnswers[field.Path]
		if !exists && title != "" {
			override, exists = job.CustomAnswers[title]
		}
		if exists && override != nil {
			switch v := override.(type) {
			case bool:
				return &ResolvedFieldAnswer{Value: v, Kind: "boolean"}
			case []any:
				strs := make([]string, 0, len(v))
				for _, item := range v {
					strs = append(strs, fmt.Sprint(item))
				}
				return &ResolvedFieldAnswer{Value: strs, Kind: "multiselect"}
			case []string:
				return &ResolvedFieldAnswer{Value: v, Kind: "multiselect"}
			default:
				if ftype == "valueselect" || ftype == "multi_value_single_select" || len(opts) > 0 {
					return &ResolvedFieldAnswer{Value: fmt.Sprint(v), Kind: "select"}
				}
				return &ResolvedFieldAnswer{Value: fmt.Sprint(v), Kind: "text"}
			}
		}
	}

	// Skip Ashby system fields handled explicitly.
	if strings.HasPrefix(field.Path, "_systemfield_") {
		return nil
	}

	// Links
	if strings.Contains(tl, "github") && prof.GitHub != "" {
		return &ResolvedFieldAnswer{Value: prof.GitHub, Kind: "text"}
	}
	if strings.Contains(tl, "linkedin") && prof.LinkedIn != "" {
		return &ResolvedFieldAnswer{Value: prof.LinkedIn, Kind: "text"}
	}
	if tl == "website" && prof.Website != "" {
		return &ResolvedFieldAnswer{Value: prof.Website, Kind: "text"}
	}

	// Legal name / address
	if strings.Contains(tl, "legal") && strings.Contains(tl, "name") {
		name := prof.LegalFullName
		if name == "" {
			name = prof.FullName
		}
		if name != "" {
			return &ResolvedFieldAnswer{Value: name, Kind: "text"}
		}
	}
	if (strings.Contains(tl, "mailing address") || strings.Contains(tl, "shipping")) && prof.MailingAddress != "" {
		return &ResolvedFieldAnswer{Value: prof.MailingAddress, Kind: "text"}
	}

	// Location / timezone / residence / passport
	if ftype == "location" && (tl == "location" || strings.Contains(tl, "where are you")) && prof.LocationDisplay != "" {
		return &ResolvedFieldAnswer{Value: prof.LocationDisplay, Kind: "location"}
	}
	if strings.Contains(tl, "preferred name") && prof.FullName != "" {
		return &ResolvedFieldAnswer{Value: prof.FullName, Kind: "text"}
	}
	if strings.Contains(tl, "location") && strings.Contains(tl, "timezone") && prof.LocationDisplay != "" {
		val := prof.LocationDisplay
		if prof.Timezone != "" {
			val += " (" + prof.Timezone + ")"
		}
		return &ResolvedFieldAnswer{Value: val, Kind: "text"}
	}
	if strings.Contains(tl, "passport country") && prof.PassportCountry != "" {
		return &ResolvedFieldAnswer{Value: prof.PassportCountry, Kind: "text"}
	}
	if strings.Contains(tl, "country of residence") && prof.Country != "" {
		kind := "text"
		if ftype == "location" {
			kind = "location"
		}
		return &ResolvedFieldAnswer{Value: prof.Country, Kind: kind}
	}
	if (strings.Contains(tl, "currently live in the emea") || strings.Contains(tl, "emea timezone")) && prof.LocationDisplay != "" {
		return &ResolvedFieldAnswer{Value: fmt.Sprintf("Yes — based in %s (%s).", prof.LocationDisplay, prof.Timezone), Kind: "text"}
	}
	if (strings.Contains(tl, "where are you located") || strings.Contains(tl, "where are you currently based")) && prof.LocationDisplay != "" {
		return &ResolvedFieldAnswer{Value: prof.LocationDisplay, Kind: "text"}
	}
	if strings.Contains(tl, "currently reside in the location") {
		return &ResolvedFieldAnswer{Value: "Yes", Kind: "select"}
	}
	if (strings.Contains(tl, "residing in europe") && prof.AuthorizedInEU) || (strings.Contains(tl, "based in the netherlands") && strings.EqualFold(prof.Country, "Netherlands")) {
		return &ResolvedFieldAnswer{Value: true, Kind: "boolean"}
	}

	// Phone
	if (ftype == "phone" || tl == "phone number") && prof.Phone != "" {
		return &ResolvedFieldAnswer{Value: prof.Phone, Kind: "text"}
	}

	// AI evaluation consent
	if strings.Contains(tl, "consenting to the use of ai") || strings.Contains(tl, "use of ai for evaluating") {
		return &ResolvedFieldAnswer{Value: prof.ConsentToAIEvaluation, Kind: "boolean"}
	}

	// Work authorization & sponsorship
	if strings.Contains(tl, "authorized to work") || strings.Contains(tl, "authorised to work") ||
		strings.Contains(tl, "eligible to work") || strings.Contains(tl, "allowed to work") ||
		strings.Contains(tl, "produce acceptable evidence") {
		if len(opts) > 0 {
			if prof.EUCitizen {
				if eu := findOption(opts, func(s string) bool { return strings.Contains(s, "eu citizen") }); eu != "" {
					return &ResolvedFieldAnswer{Value: eu, Kind: "select"}
				}
			}
			if yes := findOption(opts, func(s string) bool { return strings.HasPrefix(s, "yes") }); yes != "" {
				return &ResolvedFieldAnswer{Value: yes, Kind: "select"}
			}
		}
		return &ResolvedFieldAnswer{Value: prof.AuthorizedInNL || prof.AuthorizedInEU, Kind: "boolean"}
	}
	if strings.Contains(tl, "require sponsorship") || strings.Contains(tl, "visa sponsorship") ||
		strings.Contains(tl, "need visa") || strings.Contains(tl, "immigration assistance") || strings.Contains(tl, "sponsorship") {
		if ftype == "string" || ftype == "input_text" {
			if !prof.RequiresVisaSponsorship && prof.EUCitizen {
				return &ResolvedFieldAnswer{Value: fmt.Sprintf("No (EU citizen based in the %s)", prof.Country), Kind: "text"}
			}
			if !prof.RequiresVisaSponsorship {
				return &ResolvedFieldAnswer{Value: "No", Kind: "text"}
			}
			return &ResolvedFieldAnswer{Value: "Yes", Kind: "text"}
		}
		if len(opts) > 0 {
			wantPrefix := "no"
			if prof.RequiresVisaSponsorship {
				wantPrefix = "yes"
			}
			if opt := findOption(opts, func(s string) bool { return strings.HasPrefix(s, wantPrefix) }); opt != "" {
				return &ResolvedFieldAnswer{Value: opt, Kind: "select"}
			}
		}
		return &ResolvedFieldAnswer{Value: prof.RequiresVisaSponsorship, Kind: "boolean"}
	}

	// Relocation / hybrid
	if strings.Contains(tl, "relocate to berlin") {
		val := "No"
		if prof.WillingToRelocateAbroad {
			val = "Yes"
		}
		return &ResolvedFieldAnswer{Value: val, Kind: "select"}
	}
	if (strings.Contains(tl, "office in amsterdam") || strings.Contains(tl, "within 1 hour of amsterdam")) && strings.EqualFold(prof.Country, "Netherlands") {
		return &ResolvedFieldAnswer{Value: "Yes", Kind: "select"}
	}

	// Prior employment
	if strings.Contains(tl, "previously been employed") || strings.Contains(tl, "ever been employed") {
		return &ResolvedFieldAnswer{Value: "No", Kind: "select"}
	}

	// Age / education
	if strings.Contains(tl, "over the age of 18") {
		return &ResolvedFieldAnswer{Value: prof.Over18, Kind: "boolean"}
	}
	if strings.Contains(tl, "full-time education") {
		return &ResolvedFieldAnswer{Value: prof.InFullTimeEducation, Kind: "boolean"}
	}

	// Notice period & start date
	if strings.Contains(tl, "available to begin full-time employment immediately") {
		return &ResolvedFieldAnswer{Value: prof.AvailableImmediately, Kind: "boolean"}
	}
	if (strings.Contains(tl, "earliest starting date") || strings.Contains(tl, "when could you start") || strings.Contains(tl, "desired start date")) && prof.EarliestStartDate != "" {
		return &ResolvedFieldAnswer{Value: prof.EarliestStartDate, Kind: "date"}
	}
	if strings.Contains(tl, "notice period") && prof.NoticePeriod != "" {
		if len(opts) > 0 {
			if m := findOption(opts, func(s string) bool { return strings.Contains(s, "5-8") || strings.Contains(s, "4 weeks") }); m != "" {
				return &ResolvedFieldAnswer{Value: m, Kind: "select"}
			}
		}
		val := prof.NoticePeriod
		if prof.EarliestStartDate != "" {
			val = fmt.Sprintf("%s (earliest start: %s)", prof.NoticePeriod, prof.EarliestStartDate)
		}
		return &ResolvedFieldAnswer{Value: val, Kind: "text"}
	}

	// Salary
	if (strings.Contains(tl, "monthly gross") || strings.Contains(tl, "gross monthly salary")) && prof.SalaryMonthlyGrossNlEur > 0 {
		kind := "text"
		if ftype == "number" {
			kind = "number"
		}
		return &ResolvedFieldAnswer{Value: strconv.Itoa(prof.SalaryMonthlyGrossNlEur), Kind: kind}
	}
	if strings.Contains(tl, "salary") || strings.Contains(tl, "compensation") {
		if job.SalaryAsk != "" && ftype != "number" && ftype != "salary" {
			return &ResolvedFieldAnswer{Value: job.SalaryAsk, Kind: "text"}
		}
		annual := calibratedAnnualSalary(job.Company, prof)
		if ftype == "number" || ftype == "salary" {
			return &ResolvedFieldAnswer{Value: strconv.Itoa(annual), Kind: "number"}
		}
		return &ResolvedFieldAnswer{Value: fmt.Sprintf("€%s gross/year", formatThousands(annual)), Kind: "text"}
	}

	// Languages
	if strings.Contains(tl, "proficient in english") {
		return &ResolvedFieldAnswer{Value: true, Kind: "boolean"}
	}
	if strings.Contains(tl, "proficiency in english") {
		if c2 := findOption(opts, func(s string) bool { return s == "c2" }); c2 != "" {
			return &ResolvedFieldAnswer{Value: c2, Kind: "select"}
		}
		if c1 := findOption(opts, func(s string) bool { return s == "c1" }); c1 != "" {
			return &ResolvedFieldAnswer{Value: c1, Kind: "select"}
		}
		return &ResolvedFieldAnswer{Value: "C2", Kind: "select"}
	}
	if strings.Contains(tl, "which languages do you speak") && len(prof.Languages) > 0 {
		return &ResolvedFieldAnswer{Value: prof.Languages, Kind: "multiselect"}
	}

	// Experience & AI
	if strings.Contains(tl, "fintech") || strings.Contains(tl, "insurtech") {
		return &ResolvedFieldAnswer{Value: prof.FintechInsurtechExperience, Kind: "boolean"}
	}
	if strings.Contains(tl, "live coding interview without ai") {
		return &ResolvedFieldAnswer{Value: prof.ComfortableLiveCodingWithoutAI, Kind: "boolean"}
	}
	if strings.Contains(tl, "used elevenlabs") && ftype == "boolean" {
		return &ResolvedFieldAnswer{Value: prof.UsedElevenLabs, Kind: "boolean"}
	}
	if strings.Contains(tl, "actively use ai") {
		return &ResolvedFieldAnswer{Value: prof.UsesAIDaily, Kind: "boolean"}
	}
	if strings.Contains(tl, "years of experience") && strings.Contains(tl, "react") && prof.YearsReactTypeScript >= 5 {
		return &ResolvedFieldAnswer{Value: "5+", Kind: "select"}
	}
	if strings.Contains(tl, "years of experience") && strings.Contains(tl, "ruby on rails") && prof.YearsRubyOnRails >= 5 {
		return &ResolvedFieldAnswer{Value: "5+", Kind: "select"}
	}

	// How did you hear about us / where did you find this role — answer truthfully based on scraped source.
	if (strings.Contains(tl, "how did you") || strings.Contains(tl, "where did you")) &&
		(strings.Contains(tl, "hear") || strings.Contains(tl, "find") || strings.Contains(tl, "learn")) {
		label, direct := scrapedSourceLabel(job.ScrapedSource)
		if len(opts) > 0 {
			lowLabel := strings.ToLower(label)
			if !direct && lowLabel != "" {
				if exact := findOption(opts, func(s string) bool { return strings.Contains(s, lowLabel) }); exact != "" {
					return &ResolvedFieldAnswer{Value: exact, Kind: "select"}
				}
			}
			if direct {
				if site := findOption(opts, func(s string) bool {
					return strings.Contains(s, "career") || strings.Contains(s, "company website") || strings.Contains(s, "website")
				}); site != "" {
					return &ResolvedFieldAnswer{Value: site, Kind: "select"}
				}
			} else {
				if jb := findOption(opts, func(s string) bool {
					return strings.Contains(s, "job board") || strings.Contains(s, "career platform") || strings.Contains(s, "online job")
				}); jb != "" {
					return &ResolvedFieldAnswer{Value: jb, Kind: "select"}
				}
				if other := findOption(opts, func(s string) bool { return s == "other" || strings.HasPrefix(s, "other") }); other != "" {
					return &ResolvedFieldAnswer{Value: other, Kind: "select"}
				}
			}
			if jb := findOption(opts, func(s string) bool { return hearAboutBoardRE.MatchString(s) }); jb != "" {
				return &ResolvedFieldAnswer{Value: jb, Kind: "select"}
			}
			if other := findOption(opts, func(s string) bool { return s == "other" || strings.HasPrefix(s, "other") }); other != "" {
				return &ResolvedFieldAnswer{Value: other, Kind: "select"}
			}
			return &ResolvedFieldAnswer{Value: opts[0], Kind: "select"}
		}
		return &ResolvedFieldAnswer{Value: label, Kind: "text"}
	}

	return nil
}

func scrapedSourceLabel(raw string) (label string, isDirectCareers bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "greenhouse", "ashby", "lever", "recruitee", "workable", "smartrecruiters", "teamtailor", "careers", "direct", "manual":
		return "Company careers page", true
	case "arbeitnow":
		return "Arbeitnow", false
	case "weworkremotely", "wwr":
		return "We Work Remotely", false
	case "remotive":
		return "Remotive", false
	case "jobicy":
		return "Jobicy", false
	case "elixirjobs":
		return "ElixirJobs", false
	case "linkedin":
		return "LinkedIn", false
	case "indeed":
		return "Indeed", false
	case "hn", "hackernews", "hacker news":
		return "Hacker News", false
	default:
		return strings.TrimSpace(raw), false
	}
}
