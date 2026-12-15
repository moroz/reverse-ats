package inbox

import (
	"regexp"
	"sort"
	"strings"

	"github.com/moroz/reverse-ats/internal/normalize"
)

type AppliedJob struct {
	ID            int64
	Company       string
	CompanyNorm   string
	Title         string
	CompanyDomain string
	AppliedAt     string
	Status        string
}

var ATSSenderDomains = map[string]struct{}{
	"calendly.com": {}, "cal.com": {}, "goodtime.io": {}, "scheduling.com": {},
	"greenhouse.io": {}, "greenhouse-mail.io": {}, "lever.co": {}, "hire.lever.co": {},
	"ashbyhq.com": {}, "ashby.com": {}, "workablemail.com": {}, "workable.com": {},
	"recruitee.com": {}, "recruiteemail.com": {}, "recruitee.io": {},
	"smartrecruiters.com": {}, "smartrecruitersmail.com": {}, "myworkday.com": {}, "workday.com": {},
	"personio.de": {}, "personio.com": {}, "teamtailor.com": {}, "teamtailor-mail.com": {},
	"bamboohr.com": {}, "successfactors.com": {}, "successfactors.eu": {},
	"icims.com": {}, "jobvite.com": {}, "homerun.co": {}, "join.com": {},
	"breezy.hr": {}, "pinpointhq.com": {}, "comeet.co": {}, "jazzhr.com": {},
	"applytojob.com": {}, "rippling.com": {}, "dover.com": {}, "gem.com": {},
	"welcometothejungle.com": {}, "wellfound.com": {}, "otta.com": {},
	"linkedin.com": {}, "indeed.com": {}, "indeedemail.com": {},
}

type Stage1Hit struct {
	Kind   string // "alias" | "company" | "platform"
	JobIDs []int64
}

type Stage1Options struct {
	Recipients    []Address
	AliasDomains  []string
	PlusAddresses []string
	Aliases       map[string]string
}

var (
	nonWordCharRE  = regexp.MustCompile(`[^a-z0-9&+]+`)
	nonCompactRE   = regexp.MustCompile(`[^a-z0-9]+`)
	companySlugTLD = regexp.MustCompile(`(?i)\.(com|io|nl|ai|co|eu|dev|app|sh|group|hq)\b`)
)

func wordsPadded(s string) string {
	clean := strings.TrimSpace(nonWordCharRE.ReplaceAllString(strings.ToLower(normalize.StripDiacritics(s)), " "))
	return " " + clean + " "
}

func compactSlug(s string) string {
	return nonCompactRE.ReplaceAllString(strings.ToLower(normalize.StripDiacritics(s)), "")
}

func NormalizeAliasDomains(domains []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, d := range domains {
		clean := strings.TrimLeft(strings.ToLower(strings.TrimSpace(d)), "@.")
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; !ok {
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
	}
	return out
}

func CompanySlugs(job AppliedJob) map[string]struct{} {
	out := make(map[string]struct{})
	add := func(s string) {
		if s == "" {
			return
		}
		c := compactSlug(s)
		if len(c) >= 3 {
			out[c] = struct{}{}
		}
	}
	add(job.CompanyNorm)
	add(job.Company)
	add(companySlugTLD.ReplaceAllString(job.Company, ""))
	if job.CompanyDomain != "" {
		bd := normalize.BaseDomain(job.CompanyDomain)
		add(strings.SplitN(bd, ".", 2)[0])
		add(bd)
	}
	return out
}

func ExtractAliasLocalParts(recipients []Address, aliasDomains []string) []string {
	doms := NormalizeAliasDomains(aliasDomains)
	if len(doms) == 0 || len(recipients) == 0 {
		return nil
	}
	domSet := make(map[string]struct{}, len(doms))
	for _, d := range doms {
		domSet[d] = struct{}{}
	}
	seen := make(map[string]struct{})
	var locals []string
	for _, r := range recipients {
		addr := strings.ToLower(r.Address)
		at := strings.LastIndexByte(addr, '@')
		if at <= 0 {
			continue
		}
		domain := addr[at+1:]
		if _, ok := domSet[domain]; !ok {
			continue
		}
		local := strings.SplitN(addr[:at], "+", 2)[0]
		if local == "" {
			continue
		}
		if _, ok := seen[local]; !ok {
			seen[local] = struct{}{}
			locals = append(locals, local)
		}
	}
	return locals
}

type plusBase struct {
	local   string
	domain  string
	isGmail bool
}

func normalizeGmailDomain(d string) (string, bool) {
	d = strings.ToLower(strings.TrimSpace(d))
	if d == "gmail.com" || d == "googlemail.com" {
		return "gmail.com", true
	}
	return d, false
}

func normalizePlusBases(addrs []string) []plusBase {
	seen := make(map[string]struct{})
	var out []plusBase
	for _, raw := range addrs {
		s := strings.ToLower(strings.TrimSpace(raw))
		at := strings.LastIndexByte(s, '@')
		if at <= 0 || at+1 >= len(s) {
			continue
		}
		local := strings.SplitN(s[:at], "+", 2)[0]
		dom, isGmail := normalizeGmailDomain(s[at+1:])
		if isGmail {
			local = strings.ReplaceAll(local, ".", "")
		}
		if local == "" || dom == "" {
			continue
		}
		key := local + "@" + dom
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, plusBase{local: local, domain: dom, isGmail: isGmail})
		}
	}
	return out
}

func NormalizePlusAddresses(addrs []string) []string {
	bases := normalizePlusBases(addrs)
	out := make([]string, len(bases))
	for i, b := range bases {
		out[i] = b.local + "@" + b.domain
	}
	return out
}

// ExtractPlusTags extracts the +tag suffix from recipients matching any configured base address
// (e.g. alice+clickhouse@gmail.com or a.lice+clickhouse@googlemail.com -> "clickhouse").
func ExtractPlusTags(recipients []Address, plusAddresses []string) []string {
	bases := normalizePlusBases(plusAddresses)
	if len(bases) == 0 || len(recipients) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var tags []string
	for _, r := range recipients {
		addr := strings.ToLower(strings.TrimSpace(r.Address))
		at := strings.LastIndexByte(addr, '@')
		if at <= 0 || at+1 >= len(addr) {
			continue
		}
		localPart := addr[:at]
		plusIdx := strings.IndexByte(localPart, '+')
		if plusIdx <= 0 || plusIdx+1 >= len(localPart) {
			continue
		}
		recBase := localPart[:plusIdx]
		tag := strings.TrimSpace(localPart[plusIdx+1:])
		recDom, isGmail := normalizeGmailDomain(addr[at+1:])
		if isGmail {
			recBase = strings.ReplaceAll(recBase, ".", "")
		}
		if tag == "" {
			continue
		}
		for _, b := range bases {
			if b.domain == recDom && b.local == recBase {
				if _, ok := seen[tag]; !ok {
					seen[tag] = struct{}{}
					tags = append(tags, tag)
				}
				break
			}
		}
	}
	return tags
}

func MatchAlias(recipients []Address, jobs []AppliedJob, aliasDomains []string, aliases map[string]string, plusAddresses ...[]string) []AppliedJob {
	locals := ExtractAliasLocalParts(recipients, aliasDomains)
	if len(plusAddresses) > 0 && len(plusAddresses[0]) > 0 {
		locals = append(locals, ExtractPlusTags(recipients, plusAddresses[0])...)
	}
	if len(locals) == 0 {
		return nil
	}
	aliasMap := make(map[string]string)
	for k, v := range aliases {
		key := strings.SplitN(strings.ToLower(strings.TrimSpace(k)), "@", 2)[0]
		val := strings.TrimSpace(v)
		if key != "" && val != "" {
			aliasMap[key] = val
			if ck := compactSlug(key); ck != "" {
				aliasMap[ck] = val
			}
		}
	}

	matched := make(map[int64]AppliedJob)
	var order []int64
	addJob := func(j AppliedJob) {
		if _, ok := matched[j.ID]; !ok {
			matched[j.ID] = j
			order = append(order, j.ID)
		}
	}
	for _, local := range locals {
		slug := compactSlug(local)
		explicit := aliasMap[local]
		if explicit == "" {
			explicit = aliasMap[slug]
		}
		if explicit != "" {
			targetNorm := normalize.NormCompany(explicit)
			targetCompact := compactSlug(explicit)
			for _, j := range jobs {
				slugs := CompanySlugs(j)
				if j.CompanyNorm == targetNorm {
					addJob(j)
				} else if _, ok := slugs[targetCompact]; ok {
					addJob(j)
				}
			}
			continue
		}
		if len(slug) < 3 {
			continue
		}
		for _, j := range jobs {
			if _, ok := CompanySlugs(j)[slug]; ok {
				addJob(j)
			}
		}
	}
	out := make([]AppliedJob, 0, len(order))
	for _, id := range order {
		out = append(out, matched[id])
	}
	return out
}

func MentionsCompany(text string, job AppliedJob) bool {
	c := job.CompanyNorm
	if len(c) < 3 {
		return false
	}
	w := wordsPadded(text)
	return strings.Contains(w, " "+c+" ") || strings.Contains(w, " "+strings.ReplaceAll(c, " ", "")+" ")
}

func Stage1(from Address, jobs []AppliedJob, opts *Stage1Options) *Stage1Hit {
	if opts != nil && len(opts.Recipients) > 0 && (len(opts.AliasDomains) > 0 || len(opts.PlusAddresses) > 0) {
		byAlias := MatchAlias(opts.Recipients, jobs, opts.AliasDomains, opts.Aliases, opts.PlusAddresses)
		if len(byAlias) > 0 {
			ids := make([]int64, len(byAlias))
			for i, j := range byAlias {
				ids[i] = j.ID
			}
			return &Stage1Hit{Kind: "alias", JobIDs: ids}
		}
	}
	if from.Domain == "" {
		return nil
	}
	dom := normalize.BaseDomain(from.Domain)
	label := strings.SplitN(dom, ".", 2)[0]
	var byDomain []int64
	for _, j := range jobs {
		if (j.CompanyDomain != "" && normalize.BaseDomain(j.CompanyDomain) == dom) ||
			(len(label) >= 3 && strings.ReplaceAll(j.CompanyNorm, " ", "") == label) {
			byDomain = append(byDomain, j.ID)
		}
	}
	if len(byDomain) > 0 {
		return &Stage1Hit{Kind: "company", JobIDs: byDomain}
	}
	if _, isATS := ATSSenderDomains[dom]; isATS {
		var byName []int64
		for _, j := range jobs {
			if MentionsCompany(from.Name, j) {
				byName = append(byName, j.ID)
			}
		}
		return &Stage1Hit{Kind: "platform", JobIDs: byName}
	}
	return nil
}

func Stage2(s1 *Stage1Hit, jobs []AppliedJob, subject, body string) []AppliedJob {
	if s1 == nil {
		return nil
	}
	idSet := make(map[int64]struct{}, len(s1.JobIDs))
	for _, id := range s1.JobIDs {
		idSet[id] = struct{}{}
	}
	var pool []AppliedJob
	if len(s1.JobIDs) > 0 {
		for _, j := range jobs {
			if _, ok := idSet[j.ID]; ok {
				pool = append(pool, j)
			}
		}
	} else {
		pool = jobs
	}

	var hits []AppliedJob
	if s1.Kind == "company" || s1.Kind == "alias" {
		hits = pool
	} else {
		for _, j := range pool {
			_, inIDs := idSet[j.ID]
			if inIDs || MentionsCompany(subject, j) || (body != "" && MentionsCompany(body, j)) {
				hits = append(hits, j)
			}
		}
	}
	if len(hits) <= 1 {
		return hits
	}
	hay := wordsPadded(subject + "\n" + body)
	for _, j := range hits {
		if strings.Contains(hay, " "+normalize.NormTitle(j.Title)+" ") {
			return []AppliedJob{j}
		}
	}
	sorted := append([]AppliedJob(nil), hits...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].AppliedAt > sorted[j].AppliedAt
	})
	return sorted[:1]
}
