package normalize

import (
	"crypto/sha1"
	"encoding/hex"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/moroz/reverse-ats/internal/model"
)

var (
	trackingParamsRE  = regexp.MustCompile(`(?i)^(utm_.*|trk|trackingid|refid|ref|src|source|from|gh_src|lever-source|lever-origin|fbclid|gclid|mc_.*|position|pagenum|currentjobid|ebp|eid|tk|vjk|advn|adid|sjdu|acatk|pub|xkcb|xpse|xfps|cmp|t)$`)
	hostPrefixRE      = regexp.MustCompile(`^(www|[a-z]{2})\.`)
	linkedinViewIDRE  = regexp.MustCompile(`/jobs/view/(?:[^/]*?-)?(\d{6,})`)
	indeedHostRE      = regexp.MustCompile(`(^|\.)indeed\.[a-z.]+$`)
	parensRE          = regexp.MustCompile(`\(.*?\)`)
	companyTLDRE      = regexp.MustCompile(`\.(com|io|nl|ai|co|eu|dev|app)\b`)
	nonCompanyCharRE  = regexp.MustCompile(`[^a-z0-9&+ ]+`)
	multiSpaceRE      = regexp.MustCompile(`\s+`)
	legalSuffixRE     = regexp.MustCompile(`(?i)\b(b v|n v|s a|b\.?v\.?|n\.?v\.?|inc|incorporated|ltd|limited|llc|l\.?l\.?c|gmbh|ag|s\.?a\.?|sas|sarl|plc|co|corp|corporation|company|group|holding|holdings|bv|nv|ab|as|oy|aps|srl|spa|pty|kg|se)\.?$`)
	nonTitleCharRE    = regexp.MustCompile(`[^a-z0-9#+ ]+`)
	remoteLocRE       = regexp.MustCompile(`\b(remote|anywhere|work from home|thuiswerk)\b`)
	remoteStripRE     = regexp.MustCompile(`remote[^,]*`)
	cityCommaRE       = regexp.MustCompile(`[a-z]{3,},`)
	locSplitRE        = regexp.MustCompile(`[,;|/(]`)
	nonLocCharRE      = regexp.MustCompile(`[^a-z' -]+`)
	hybridRE          = regexp.MustCompile(`\b(hybrid|hybride)\b`)
	remoteWordRE      = regexp.MustCompile(`\b(fully remote|100% remote|remote[- ]first|remote)\b`)
	onsiteRE          = regexp.MustCompile(`\b(on[- ]?site|in[- ]office|op kantoor)\b`)
	twoLevelTLDRE     = regexp.MustCompile(`^(co|com|org|net|ac|gov)\.[a-z]{2}$`)
	doubleEscHTMLRE   = regexp.MustCompile(`(?i)&lt;/?[a-z]`)
	rawTagRE          = regexp.MustCompile(`(?i)</?[a-z]`)
	scriptTagRE       = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	styleTagRE        = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	noscriptTagRE     = regexp.MustCompile(`(?is)<noscript\b[^>]*>.*?</noscript>`)
	liOpenRE          = regexp.MustCompile(`(?i)<li[^>]*>`)
	brTagRE           = regexp.MustCompile(`(?i)<br\s*/?>`)
	blockCloseRE      = regexp.MustCompile(`(?i)</(p|div|h[1-6]|li|ul|ol|tr|section|article)>`)
	anyTagRE          = regexp.MustCompile(`<[^>]+>`)
	horizSpaceRE      = regexp.MustCompile("[ \t\u00a0]+")
	spaceNewlineRE    = regexp.MustCompile(` *\n *`)
	manyNewlinesRE    = regexp.MustCompile(`\n{3,}`)
	nonFileTokenRE    = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

type titleSub struct {
	re  *regexp.Regexp
	rep string
}

var titleSubs = []titleSub{
	{regexp.MustCompile(`(?i)\((?:[mfwvdxhi]\s*/\s*)+[mfwvdxhi]\)|\b(?:[mfwvdx]\s*/\s*)+[mfwvdx]\b|\(all genders?\)|\(gn\)`), " "},
	{regexp.MustCompile(`\bsr\b\.?`), "senior"},
	{regexp.MustCompile(`\bjr\b\.?`), "junior"},
	{regexp.MustCompile(`\bfull[\s-]?stack\b`), "fullstack"},
	{regexp.MustCompile(`\bfront[\s-]?end\b`), "frontend"},
	{regexp.MustCompile(`\bback[\s-]?end\b`), "backend"},
	{regexp.MustCompile(`\bdev\b`), "developer"},
	{regexp.MustCompile(`\bengr?\b\.?`), "engineer"},
	{regexp.MustCompile(`\bswe\b`), "software engineer"},
	{regexp.MustCompile(`\bnode\.?js\b`), "node"},
	{regexp.MustCompile(`\breact\.?js\b`), "react"},
	{regexp.MustCompile(`\btypescript\b|\bts\b`), "typescript"},
	{regexp.MustCompile(`\b(remote|hybrid|on[\s-]?site)\b`), " "},
}

var cityAliases = map[string]string{
	"den haag":                   "the hague",
	"s gravenhage":               "the hague",
	"'s-gravenhage":              "the hague",
	"amsterdam area":             "amsterdam",
	"greater amsterdam area":     "amsterdam",
	"amsterdam metropolitan area": "amsterdam",
	"munchen":                    "munich",
	"koln":                       "cologne",
}

var stopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "in": {}, "at": {},
	"of": {}, "to": {}, "a": {}, "an": {}, "en": {}, "de": {}, "het": {}, "voor": {}, "team": {},
}

// JobPlatformDomains hosts postings for other companies; their domain doesn't identify the employer.
var JobPlatformDomains = map[string]struct{}{
	"linkedin.com": {}, "indeed.com": {}, "greenhouse.io": {}, "lever.co": {}, "ashbyhq.com": {},
	"recruitee.com": {}, "smartrecruiters.com": {}, "workable.com": {}, "myworkdayjobs.com": {},
	"workday.com": {}, "personio.de": {}, "personio.com": {}, "teamtailor.com": {}, "join.com": {},
	"homerun.co": {}, "bamboohr.com": {}, "breezy.hr": {}, "jobvite.com": {}, "icims.com": {},
	"glassdoor.com": {}, "werkzoeken.nl": {}, "nationalevacaturebank.nl": {}, "monsterboard.nl": {},
	"stepstone.de": {}, "stepstone.nl": {}, "successfactors.com": {}, "jobs.ch": {},
	"wearedevelopers.com": {}, "nofluffjobs.com": {}, "theprotocol.it": {}, "ycombinator.com": {},
	"recruitify.ai": {}, "rippling.com": {},
}

// StripDiacritics applies NFKD normalization and strips combining marks.
func StripDiacritics(s string) string {
	t := transform.Chain(norm.NFKD, runes.Remove(runes.In(unicode.Mn)))
	res, _, err := transform.String(t, s)
	if err != nil {
		return s
	}
	return res
}

// CanonicalURL strips tracking parameters and normalizes LinkedIn/Indeed job URLs.
func CanonicalURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return trimmed
	}
	u.Fragment = ""
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" {
		u.Host = hostname + ":" + port
	} else {
		u.Host = hostname
	}

	host := hostPrefixRE.ReplaceAllString(hostname, "")
	if host == "linkedin.com" || strings.HasSuffix(hostname, ".linkedin.com") {
		var id string
		if m := linkedinViewIDRE.FindStringSubmatch(u.Path); m != nil {
			id = m[1]
		} else {
			id = u.Query().Get("currentJobId")
		}
		if id != "" {
			return "https://www.linkedin.com/jobs/view/" + id + "/"
		}
	}
	if host == "indeed.com" || indeedHostRE.MatchString(hostname) {
		q := u.Query()
		jk := q.Get("jk")
		if jk == "" {
			jk = q.Get("vjk")
		}
		if jk != "" {
			return "https://" + hostname + "/viewjob?jk=" + url.QueryEscape(jk)
		}
	}

	q := u.Query()
	for k := range q {
		if trackingParamsRE.MatchString(k) {
			q.Del(k)
		}
	}
	u.RawQuery = encodeSortedQuery(q)

	out := u.String()
	if strings.HasSuffix(out, "/") && u.Path != "/" && u.RawQuery == "" {
		out = strings.TrimSuffix(out, "/")
	}
	return out
}

func encodeSortedQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range q[k] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	return b.String()
}

// SafeHTTPURL returns the URL string only if it is a valid http:// or https:// URL.
func SafeHTTPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

func NormCompany(s string) string {
	c := strings.ToLower(strings.TrimSpace(StripDiacritics(s)))
	c = parensRE.ReplaceAllString(c, " ")
	c = companyTLDRE.ReplaceAllString(c, " ")
	c = nonCompanyCharRE.ReplaceAllString(c, " ")
	c = strings.TrimSpace(multiSpaceRE.ReplaceAllString(c, " "))
	for range 3 {
		next := strings.TrimSpace(legalSuffixRE.ReplaceAllString(c, ""))
		if next == c || next == "" {
			break
		}
		c = next
	}
	return c
}

func NormTitle(s string) string {
	t := strings.ToLower(StripDiacritics(s))
	for _, sub := range titleSubs {
		t = sub.re.ReplaceAllString(t, sub.rep)
	}
	t = nonTitleCharRE.ReplaceAllString(t, " ")
	return strings.TrimSpace(multiSpaceRE.ReplaceAllString(t, " "))
}

func NormLocation(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	l := strings.ToLower(StripDiacritics(s))
	if remoteLocRE.MatchString(l) && !cityCommaRE.MatchString(remoteStripRE.ReplaceAllString(l, "")) {
		return "remote"
	}
	parts := locSplitRE.Split(l, 2)
	l = nonLocCharRE.ReplaceAllString(parts[0], " ")
	l = strings.TrimSpace(multiSpaceRE.ReplaceAllString(l, " "))
	if alias, ok := cityAliases[l]; ok {
		return alias
	}
	return l
}

func DetectRemote(texts ...string) model.RemoteMode {
	var parts []string
	for _, t := range texts {
		if strings.TrimSpace(t) != "" {
			parts = append(parts, t)
		}
	}
	joined := strings.ToLower(strings.Join(parts, " "))
	if hybridRE.MatchString(joined) {
		return model.RemoteHybrid
	}
	if remoteWordRE.MatchString(joined) {
		return model.RemoteRemote
	}
	if onsiteRE.MatchString(joined) {
		return model.RemoteOnsite
	}
	return model.RemoteUnknown
}

func TitleTokens(t string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, w := range strings.Split(t, " ") {
		if len(w) <= 1 {
			continue
		}
		if _, isStop := stopWords[w]; isStop {
			continue
		}
		out[w] = struct{}{}
	}
	return out
}

func Jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	denom := len(a) + len(b) - inter
	if denom == 0 {
		return 0
	}
	return float64(inter) / float64(denom)
}

func LocationsCompatible(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	if a == b {
		return true
	}
	if a == "remote" || b == "remote" {
		return true
	}
	return strings.Contains(a, b) || strings.Contains(b, a)
}

func Fingerprint(companyNorm, titleNorm, locationNorm string) string {
	sum := sha1.Sum([]byte(companyNorm + "|" + titleNorm + "|" + locationNorm))
	return hex.EncodeToString(sum[:])[:16]
}

// BaseDomain extracts a lower-case registrable-ish domain for matching sender domains.
func BaseDomain(host string) string {
	h := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "."), "www.")
	parts := strings.Split(h, ".")
	if len(parts) <= 2 {
		return h
	}
	lastTwo := strings.Join(parts[len(parts)-2:], ".")
	if twoLevelTLDRE.MatchString(lastTwo) {
		return strings.Join(parts[len(parts)-3:], ".")
	}
	return lastTwo
}

// EmployerDomainFromURL extracts the employer domain if the URL is on their own site.
func EmployerDomainFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	d := BaseDomain(u.Hostname())
	if d == "" || strings.HasPrefix(d, "indeed.") {
		return ""
	}
	if _, isPlatform := JobPlatformDomains[d]; isPlatform {
		return ""
	}
	return d
}

// HTMLToText converts HTML job descriptions or email bodies to clean plain text.
func HTMLToText(input string) string {
	if !strings.ContainsAny(input, "<&") {
		return strings.TrimSpace(input)
	}
	s := input
	// Handle double-escaped HTML (e.g. from Greenhouse).
	if doubleEscHTMLRE.MatchString(s) && !rawTagRE.MatchString(s) {
		s = html.UnescapeString(s)
	}
	s = scriptTagRE.ReplaceAllString(s, " ")
	s = styleTagRE.ReplaceAllString(s, " ")
	s = noscriptTagRE.ReplaceAllString(s, " ")
	s = liOpenRE.ReplaceAllString(s, "\n• ")
	s = brTagRE.ReplaceAllString(s, "\n")
	s = blockCloseRE.ReplaceAllString(s, "\n")
	s = anyTagRE.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = horizSpaceRE.ReplaceAllString(s, " ")
	s = spaceNewlineRE.ReplaceAllString(s, "\n")
	s = manyNewlinesRE.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// TruncateRunes truncates s to at most n runes, appending an ellipsis if truncated.
func TruncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// FileToken sanitizes text into an ASCII filesystem-safe token.
func FileToken(s string) string {
	clean := StripDiacritics(s)
	clean = strings.ReplaceAll(clean, "&", " and ")
	clean = nonFileTokenRE.ReplaceAllString(clean, "_")
	return strings.Trim(clean, "_")
}
