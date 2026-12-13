package apply

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
)

// ErrNoCoverLetterSource is returned when neither DB cover letter text nor a per-company
// cv/cover-<slug>.{typ,pdf} file exists for a job.
var ErrNoCoverLetterSource = errors.New("no cover letter source found")

// CoverLetterPDFRequest contains the inputs needed to materialize a per-company cover letter PDF.
type CoverLetterPDFRequest struct {
	CoverLetter string
	Title       string
	Company     string
	EmailAlias  string
	Prefix      string
	Recipient   string
	Date        time.Time
}

const defaultCoverLetterTypstTemplate = `#set text(
  font: (
    "IBM Plex Sans",
    "Inter",
    "Liberation Sans",
    "DejaVu Sans",
  ),
  ligatures: false,
  lang: "en",
)
#set page(margin: 2cm)

#show link: underline
#show link: set text(fill: rgb("#1d4ed8"))

#let full-name = sys.inputs.at("full_name", default: "").trim()
#let address = sys.inputs.at("address", default: "").replace("\r\n", "\n").replace("\r", "\n").trim()
#let phone = sys.inputs.at("phone", default: "").trim()
#let email = sys.inputs.at("email", default: "").trim()
#let date-str = sys.inputs.at("date", default: "").trim()
#let recipient = sys.inputs.at("recipient", default: "").replace("\r\n", "\n").replace("\r", "\n").trim()
#let body-raw = sys.inputs.at("body", default: "").replace("\r\n", "\n").replace("\r", "\n").trim()

#let sender-lines = ()
#if address != "" {
  for line in address.split("\n") {
    let t = line.trim()
    if t != "" {
      sender-lines.push([#t])
    }
  }
}
#if phone != "" {
  sender-lines.push([#phone])
}
#if email != "" {
  sender-lines.push(link("mailto:" + email)[#email])
}
#if sender-lines.len() == 0 and full-name != "" {
  sender-lines.push([#full-name])
}

#if sender-lines.len() > 0 {
  align(right)[
    #sender-lines.join(linebreak())
  ]
  v(1em)
}

#if date-str != "" {
  align(right)[#date-str]
  v(2em)
}

#if recipient != "" {
  let rec-lines = recipient.split("\n").map(l => l.trim()).filter(l => l != "").map(l => [#l])
  if rec-lines.len() > 0 {
    rec-lines.join(linebreak())
    v(1em)
  }
}

#let paragraphs = body-raw.split("\n\n").map(p => p.trim()).filter(p => p != "")
#let has-closing = false
#if paragraphs.len() > 0 {
  let tail-start = calc.max(0, paragraphs.len() - 2)
  for p in paragraphs.slice(tail-start) {
    for l in p.split("\n") {
      let low = lower(l.trim())
      for marker in ("best", "regards", "sincerely", "kind regards", "warm regards", "yours") {
        if low.starts-with(marker) {
          has-closing = true
        }
      }
    }
  }
}

#for para in paragraphs {
  if para.starts-with("== ") {
    heading(level: 2)[#para.slice(3).trim()]
  } else {
    let lines = para.split("\n").map(l => l.trim()).filter(l => l != "").map(l => [#l])
    if lines.len() > 0 {
      par(lines.join(linebreak()))
    }
  }
}

#if not has-closing and full-name != "" {
  v(0.5em)
  par[Best regards,#linebreak()#full-name]
}
`

// CoverLetterFilename mirrors CVFilename, returning a clean ASCII PDF filename such as
// Cover_Letter_Jane_Doe_Senior_Go_Engineer_Acme.pdf.
func CoverLetterFilename(title, company, prefix string) string {
	if strings.TrimSpace(prefix) == "" {
		prefix = "Cover_Letter"
	}
	clean := func(s string) string {
		s = nonFileSafeRE.ReplaceAllString(strings.TrimSpace(s), "_")
		return strings.Trim(s, "_")
	}
	p := clean(prefix)
	if p == "" {
		p = "Cover_Letter"
	}
	t := clean(title)
	if t == "" {
		t = "Role"
	}
	c := clean(company)
	if c == "" {
		c = "Company"
	}
	return fmt.Sprintf("%s_%s_%s.pdf", p, t, c)
}

// FormatOrdinalDate formats a date in ordinal English form, e.g. "December 13th, 2026".
func FormatOrdinalDate(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	day := t.Day()
	suffix := "th"
	if day%100 < 11 || day%100 > 13 {
		switch day % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%s %d%s, %d", t.Month().String(), day, suffix, t.Year())
}

func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func compareVersionStringsDesc(a, b string) bool {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		na, errA := strconv.Atoi(sa)
		nb, errB := strconv.Atoi(sb)
		if errA == nil && errB == nil {
			if na != nb {
				return na > nb
			}
			continue
		}
		if sa != sb {
			return sa > sb
		}
	}
	return a > b
}

// FindTypst locates the typst binary via PATH, mise shims, mise installs, or `mise which typst`.
func FindTypst(paths config.Paths) (string, error) {
	// 1. Direct PATH lookup.
	if p, err := exec.LookPath("typst"); err == nil && isExecutableFile(p) {
		return p, nil
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		// 2. mise shim.
		shim := filepath.Join(home, ".local", "share", "mise", "shims", "typst")
		if isExecutableFile(shim) {
			return shim, nil
		}

		// 3. Newest executable under ~/.local/share/mise/installs/typst/*/typst*/typst
		//    or ~/.local/share/mise/installs/typst/*/typst.
		installBase := filepath.Join(home, ".local", "share", "mise", "installs", "typst")
		var candidates []string
		for _, pattern := range []string{
			filepath.Join(installBase, "*", "typst*", "typst"),
			filepath.Join(installBase, "*", "typst"),
		} {
			if matches, err := filepath.Glob(pattern); err == nil {
				for _, m := range matches {
					if isExecutableFile(m) {
						candidates = append(candidates, m)
					}
				}
			}
		}
		if len(candidates) > 0 {
			sort.Slice(candidates, func(i, j int) bool {
				relI, _ := filepath.Rel(installBase, candidates[i])
				relJ, _ := filepath.Rel(installBase, candidates[j])
				verI := strings.Split(filepath.ToSlash(relI), "/")[0]
				verJ := strings.Split(filepath.ToSlash(relJ), "/")[0]
				if verI != verJ {
					return compareVersionStringsDesc(verI, verJ)
				}
				return candidates[i] > candidates[j]
			})
			return candidates[0], nil
		}
	}

	// 4. `mise which typst` checking <paths.Home>/cv then <paths.Home>.
	miseBin, err := exec.LookPath("mise")
	if err != nil && home != "" {
		cand := filepath.Join(home, ".local", "bin", "mise")
		if isExecutableFile(cand) {
			miseBin = cand
		}
	}
	if miseBin != "" {
		dirs := []string{}
		if strings.TrimSpace(paths.Home) != "" {
			dirs = append(dirs, filepath.Join(paths.Home, "cv"), paths.Home)
		}
		for _, dir := range dirs {
			if info, sErr := os.Stat(dir); sErr != nil || !info.IsDir() {
				continue
			}
			cmd := exec.Command(miseBin, "which", "typst")
			cmd.Dir = dir
			if out, cErr := cmd.Output(); cErr == nil {
				p := strings.TrimSpace(string(out))
				if p != "" && isExecutableFile(p) {
					return p, nil
				}
			}
		}
	}

	return "", errors.New("typst not found in PATH or mise — install it with `mise use typst@latest` (or see https://github.com/typst/typst)")
}

func companyCoverSlugs(company string) []string {
	low := strings.ToLower(strings.TrimSpace(company))
	if low == "" {
		return nil
	}
	collapsed := nonAlnumRE.ReplaceAllString(low, "")
	hyphenated := strings.Trim(nonAlnumRE.ReplaceAllString(low, "-"), "-")
	var slugs []string
	if collapsed != "" {
		slugs = append(slugs, collapsed)
	}
	if hyphenated != "" && hyphenated != collapsed {
		slugs = append(slugs, hyphenated)
	}
	return slugs
}

func findCompanyCoverFile(paths config.Paths, company, ext string) string {
	if strings.TrimSpace(paths.Home) == "" {
		return ""
	}
	cvDir := filepath.Join(paths.Home, "cv")
	for _, slug := range companyCoverSlugs(company) {
		cand := filepath.Join(cvDir, "cover-"+slug+ext)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

// HasCoverLetterSource reports whether cover letter text is present OR a per-company
// cv/cover-<slug>.pdf or cv/cover-<slug>.typ file exists in <paths.Home>/cv.
func HasCoverLetterSource(paths config.Paths, company, coverLetterText string) bool {
	if strings.TrimSpace(coverLetterText) != "" {
		return true
	}
	if findCompanyCoverFile(paths, company, ".pdf") != "" {
		return true
	}
	if findCompanyCoverFile(paths, company, ".typ") != "" {
		return true
	}
	return false
}

func isRawTypstDocument(s string) bool {
	trimmed := strings.TrimSpace(s)
	for _, prefix := range []string{"#set ", "#show ", "#import ", "#let "} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func runTypstCompile(typstBin, rootDir, srcPath, dstPath string, inputs map[string]string) error {
	args := []string{"compile"}
	if strings.TrimSpace(rootDir) != "" {
		args = append(args, "--root", rootDir)
	}
	if len(inputs) > 0 {
		keys := make([]string, 0, len(inputs))
		for k := range inputs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			args = append(args, "--input", k+"="+inputs[k])
		}
	}
	args = append(args, srcPath, dstPath)

	cmd := exec.Command(typstBin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("typst compile failed: %s", msg)
		}
		return fmt.Errorf("typst compile failed: %w", err)
	}
	return nil
}

// MaterializeCoverLetterPDF resolves, compiles (via Typst when needed), and writes the
// per-company cover letter PDF to <dataDir>/cover-letters/<filename>.
func MaterializeCoverLetterPDF(paths config.Paths, prof config.ApplicantProfile, req CoverLetterPDFRequest) (absPath, filename, source string, err error) {
	prefix := strings.TrimSpace(req.Prefix)
	if prefix == "" || prefix == "Cover_Letter" {
		if name := strings.TrimSpace(prof.FullName); name != "" {
			prefix = "Cover_Letter_" + name
		}
	}
	filename = CoverLetterFilename(req.Title, req.Company, prefix)

	dataDir := strings.TrimSpace(paths.DataDir)
	if dataDir == "" {
		dataDir = filepath.Join(paths.Home, "data")
	}
	outDir := filepath.Join(dataDir, "cover-letters")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", filename, "", fmt.Errorf("create cover-letters dir: %w", err)
	}
	dst := filepath.Join(outDir, filename)

	// Priority 1: DB cover letter text.
	if trimmed := strings.TrimSpace(req.CoverLetter); trimmed != "" {
		typstBin, err := FindTypst(paths)
		if err != nil {
			return "", filename, "", err
		}
		normalized := strings.ReplaceAll(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\r", "\n")

		if isRawTypstDocument(normalized) {
			tmpDir, err := os.MkdirTemp("", "jobhunt-cover-*")
			if err != nil {
				return "", filename, "", fmt.Errorf("create temp cover dir: %w", err)
			}
			defer os.RemoveAll(tmpDir)

			tmpSrc := filepath.Join(tmpDir, "cover.typ")
			if err := os.WriteFile(tmpSrc, []byte(normalized), 0o600); err != nil {
				return "", filename, "", fmt.Errorf("write temp typst source: %w", err)
			}
			if err := runTypstCompile(typstBin, tmpDir, tmpSrc, dst, nil); err != nil {
				return "", filename, "", err
			}
			source = "db-typst"
		} else {
			dt := req.Date
			if dt.IsZero() {
				dt = time.Now()
			}
			inputs := map[string]string{
				"full_name": strings.TrimSpace(prof.FullName),
				"address":   firstNonEmpty(prof.MailingAddress, prof.LocationDisplay, prof.City),
				"phone":     strings.TrimSpace(prof.Phone),
				"email":     firstNonEmpty(req.EmailAlias, prof.Email, CompanyEmail(req.Company, prof)),
				"date":      FormatOrdinalDate(dt),
				"company":   strings.TrimSpace(req.Company),
				"title":     strings.TrimSpace(req.Title),
				"recipient": strings.TrimSpace(req.Recipient),
				"body":      normalized,
			}

			wsTemplate := ""
			if strings.TrimSpace(paths.Home) != "" {
				cand := filepath.Join(paths.Home, "cv", "cover-template.typ")
				if info, sErr := os.Stat(cand); sErr == nil && !info.IsDir() {
					wsTemplate = cand
				}
			}

			if wsTemplate != "" {
				if err := runTypstCompile(typstBin, paths.Home, wsTemplate, dst, inputs); err != nil {
					return "", filename, "", err
				}
				source = "db+workspace-template"
			} else {
				tmpDir, err := os.MkdirTemp("", "jobhunt-cover-*")
				if err != nil {
					return "", filename, "", fmt.Errorf("create temp cover dir: %w", err)
				}
				defer os.RemoveAll(tmpDir)

				tmpTpl := filepath.Join(tmpDir, "cover-template.typ")
				if err := os.WriteFile(tmpTpl, []byte(defaultCoverLetterTypstTemplate), 0o600); err != nil {
					return "", filename, "", fmt.Errorf("write default cover template: %w", err)
				}
				if err := runTypstCompile(typstBin, tmpDir, tmpTpl, dst, inputs); err != nil {
					return "", filename, "", err
				}
				source = "db+default-template"
			}
		}

		abs, err := filepath.Abs(dst)
		if err != nil {
			return dst, filename, source, nil
		}
		return abs, filename, source, nil
	}

	// Priority 2: per-company PDF in cv/cover-<slug>.pdf.
	if pdfPath := findCompanyCoverFile(paths, req.Company, ".pdf"); pdfPath != "" {
		if err := copyFile(pdfPath, dst); err != nil {
			return "", filename, "", fmt.Errorf("copy company cover letter PDF: %w", err)
		}
		abs, err := filepath.Abs(dst)
		if err != nil {
			return dst, filename, "cv-pdf", nil
		}
		return abs, filename, "cv-pdf", nil
	}

	// Priority 3: per-company Typst file in cv/cover-<slug>.typ.
	if typPath := findCompanyCoverFile(paths, req.Company, ".typ"); typPath != "" {
		typstBin, err := FindTypst(paths)
		if err != nil {
			return "", filename, "", err
		}
		if err := runTypstCompile(typstBin, paths.Home, typPath, dst, nil); err != nil {
			return "", filename, "", err
		}
		abs, err := filepath.Abs(dst)
		if err != nil {
			return dst, filename, "cv-typ", nil
		}
		return abs, filename, "cv-typ", nil
	}

	slug := "<slug>"
	if slugs := companyCoverSlugs(req.Company); len(slugs) > 0 {
		slug = slugs[0]
	}
	return "", filename, "", fmt.Errorf("%w: no cover letter text saved for this job and no cv/cover-%s.{typ,pdf} found", ErrNoCoverLetterSource, slug)
}
