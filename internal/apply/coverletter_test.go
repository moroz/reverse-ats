package apply

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
)

func TestFormatOrdinalDate(t *testing.T) {
	cases := []struct {
		day  int
		want string
	}{
		{1, "December 1st, 2026"},
		{2, "December 2nd, 2026"},
		{3, "December 3rd, 2026"},
		{4, "December 4th, 2026"},
		{11, "December 11th, 2026"},
		{12, "December 12th, 2026"},
		{13, "December 13th, 2026"},
		{21, "December 21st, 2026"},
		{22, "December 22nd, 2026"},
		{23, "December 23rd, 2026"},
		{31, "December 31st, 2026"},
	}
	for _, tc := range cases {
		got := FormatOrdinalDate(time.Date(2026, time.December, tc.day, 12, 0, 0, 0, time.UTC))
		if got != tc.want {
			t.Errorf("FormatOrdinalDate(day=%d) = %q, want %q", tc.day, got, tc.want)
		}
	}
}

func TestCoverLetterFilename(t *testing.T) {
	if got := CoverLetterFilename("Senior / Staff Go Engineer", "Acme Corp.", "Cover_Letter_Jane_Doe"); got != "Cover_Letter_Jane_Doe_Senior_Staff_Go_Engineer_Acme_Corp.pdf" {
		t.Fatalf("unexpected filename: %q", got)
	}
	if got := CoverLetterFilename("Backend Engineer", "Lehman Brothers", ""); got != "Cover_Letter_Backend_Engineer_Lehman_Brothers.pdf" {
		t.Fatalf("unexpected default prefix filename: %q", got)
	}
}

func TestHasCoverLetterSource(t *testing.T) {
	home := t.TempDir()
	cvDir := filepath.Join(home, "cv")
	if err := os.MkdirAll(cvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, DataDir: filepath.Join(home, "data")}

	if HasCoverLetterSource(paths, "Lehman Brothers", "") {
		t.Fatalf("expected false when no DB text and no cv/cover-* file")
	}
	if !HasCoverLetterSource(paths, "Lehman Brothers", "Dear Hiring Team,") {
		t.Fatalf("expected true when DB cover letter text is present")
	}

	// Collapsed slug .pdf
	if err := os.WriteFile(filepath.Join(cvDir, "cover-lehmanbrothers.pdf"), []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !HasCoverLetterSource(paths, "Lehman Brothers", "") {
		t.Fatalf("expected true for collapsed slug cv/cover-lehmanbrothers.pdf")
	}

	// Hyphenated slug .typ
	if err := os.WriteFile(filepath.Join(cvDir, "cover-acme-labs.typ"), []byte("#set page(margin: 2cm)\nHello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !HasCoverLetterSource(paths, "Acme Labs", "") {
		t.Fatalf("expected true for hyphenated slug cv/cover-acme-labs.typ")
	}
}

func writeFakeExecutable(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFindTypstFallbacksAndMissingError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stubs require POSIX")
	}

	home := t.TempDir()
	emptyBin := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyBin)

	paths := config.Paths{Home: t.TempDir()}

	// 1. Missing everywhere -> clear install error.
	if _, err := FindTypst(paths); err == nil || !strings.Contains(err.Error(), "mise use typst@latest") {
		t.Fatalf("expected actionable missing typst error, got %v", err)
	}

	// 2. mise installs picks newest version.
	oldBin := filepath.Join(home, ".local", "share", "mise", "installs", "typst", "0.12.0", "typst-x86_64", "typst")
	newBin := filepath.Join(home, ".local", "share", "mise", "installs", "typst", "0.13.1", "typst-x86_64", "typst")
	writeFakeExecutable(t, oldBin, "#!/bin/sh\nexit 0\n")
	writeFakeExecutable(t, newBin, "#!/bin/sh\nexit 0\n")
	got, err := FindTypst(paths)
	if err != nil {
		t.Fatalf("FindTypst from mise installs: %v", err)
	}
	if got != newBin {
		t.Fatalf("expected newest typst %q, got %q", newBin, got)
	}

	// 3. mise shim takes precedence over raw installs.
	shimBin := filepath.Join(home, ".local", "share", "mise", "shims", "typst")
	writeFakeExecutable(t, shimBin, "#!/bin/sh\nexit 0\n")
	got, err = FindTypst(paths)
	if err != nil || got != shimBin {
		t.Fatalf("expected mise shim %q, got %q (err=%v)", shimBin, got, err)
	}

	// 4. PATH lookup takes highest precedence.
	pathBin := filepath.Join(emptyBin, "typst")
	writeFakeExecutable(t, pathBin, "#!/bin/sh\nexit 0\n")
	got, err = FindTypst(paths)
	if err != nil || got != pathBin {
		t.Fatalf("expected PATH typst %q, got %q (err=%v)", pathBin, got, err)
	}
}

func TestMaterializeCoverLetterPDFStubPrioritiesAndSpecialChars(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stubs require POSIX")
	}

	tmpHome := t.TempDir()
	binDir := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "typst-args.txt")

	// Fake typst that logs all argv lines and writes a valid minimal PDF header to the final argument.
	fakeTypst := `#!/bin/sh
: > "` + argsLog + `"
last=""
for arg in "$@"; do
  printf '%s\n' "$arg" >> "` + argsLog + `"
  last="$arg"
done
printf '%%PDF-1.4\n%%fake-typst\n' > "$last"
`
	writeFakeExecutable(t, filepath.Join(binDir, "typst"), fakeTypst)
	t.Setenv("HOME", tmpHome)
	t.Setenv("PATH", binDir)

	wsHome := t.TempDir()
	paths := config.Paths{Home: wsHome, DataDir: filepath.Join(wsHome, "data")}
	if err := os.MkdirAll(filepath.Join(wsHome, "cv"), 0o755); err != nil {
		t.Fatal(err)
	}

	prof := config.ApplicantProfile{
		FullName:       "Jane Doe",
		MailingAddress: "123 Example Street\n1000 AA Amsterdam",
		Phone:          "+31 6 0000 0000",
		Email:          "jane@example.dev",
		EmailDomain:    "example.dev",
	}

	specialBody := "Dear Hiring Team,\n\nI write C#, Go, and $100k+ / €110,000 distributed systems with @mentions, _underscores_, *stars*, and <angle> brackets.\n\n== Key Projects\n\nShipped #1 reliability improvements."

	// 1a. DB plain text + default template.
	absPath, filename, source, err := MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		CoverLetter: specialBody,
		Title:       "Senior Go Engineer",
		Company:     "Acme Corp",
		EmailAlias:  "acmecorp@example.dev",
		Date:        time.Date(2026, time.December, 13, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("MaterializeCoverLetterPDF default template: %v", err)
	}
	if source != "db+default-template" {
		t.Fatalf("expected source db+default-template, got %q", source)
	}
	if filename != "Cover_Letter_Jane_Doe_Senior_Go_Engineer_Acme_Corp.pdf" {
		t.Fatalf("unexpected filename %q", filename)
	}
	if !filepath.IsAbs(absPath) {
		t.Fatalf("expected abs path, got %q", absPath)
	}
	pdfBytes, err := os.ReadFile(absPath)
	if err != nil || !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("expected PDF output at %q, err=%v", absPath, err)
	}
	loggedBytes, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	logged := string(loggedBytes)
	for _, want := range []string{
		"full_name=Jane Doe",
		"email=acmecorp@example.dev",
		"date=December 13th, 2026",
		"company=Acme Corp",
		"title=Senior Go Engineer",
		"C#, Go, and $100k+ / €110,000",
		"== Key Projects",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("expected typst --input args to contain %q, got:\n%s", want, logged)
		}
	}

	// 1b. Workspace cv/cover-template.typ takes precedence over default template.
	wsTpl := filepath.Join(wsHome, "cv", "cover-template.typ")
	if err := os.WriteFile(wsTpl, []byte("#set page(margin: 2cm)\n#sys.inputs.at(\"body\")"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, source, err = MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		CoverLetter: "Hello workspace template",
		Title:       "Go Engineer",
		Company:     "Acme",
	})
	if err != nil || source != "db+workspace-template" {
		t.Fatalf("expected db+workspace-template, got source=%q err=%v", source, err)
	}

	// 1c. Raw Typst document in DB compiles directly.
	_, _, source, err = MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		CoverLetter: "#set page(margin: 2cm)\nCustom typst letter",
		Title:       "Go Engineer",
		Company:     "Acme",
	})
	if err != nil || source != "db-typst" {
		t.Fatalf("expected db-typst, got source=%q err=%v", source, err)
	}

	// 2. Per-company PDF copy (works even if typst is unavailable).
	if err := os.WriteFile(filepath.Join(wsHome, "cv", "cover-beta-inc.pdf"), []byte("%PDF-1.4\nprebuilt"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // remove fake typst
	absPath, _, source, err = MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		Title:   "Staff Engineer",
		Company: "Beta Inc",
	})
	if err != nil || source != "cv-pdf" {
		t.Fatalf("expected cv-pdf without typst, got source=%q err=%v", source, err)
	}
	b, _ := os.ReadFile(absPath)
	if !strings.Contains(string(b), "prebuilt") {
		t.Fatalf("expected copied prebuilt PDF bytes, got %q", string(b))
	}

	// 3. Per-company .typ compiles with typst.
	t.Setenv("PATH", binDir)
	if err := os.WriteFile(filepath.Join(wsHome, "cv", "cover-gamma.typ"), []byte("#set page(margin: 2cm)\nGamma"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, source, err = MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		Title:   "Platform Engineer",
		Company: "Gamma",
	})
	if err != nil || source != "cv-typ" {
		t.Fatalf("expected cv-typ, got source=%q err=%v", source, err)
	}

	// 4. Missing source returns ErrNoCoverLetterSource.
	_, _, _, err = MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		Title:   "Engineer",
		Company: "UnknownCo",
	})
	if !errors.Is(err, ErrNoCoverLetterSource) {
		t.Fatalf("expected ErrNoCoverLetterSource, got %v", err)
	}

	// 5. Missing typst when DB text exists returns actionable error.
	t.Setenv("PATH", t.TempDir())
	_, _, _, err = MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		CoverLetter: "Dear team, hello.",
		Title:       "Engineer",
		Company:     "UnknownCo",
	})
	if err == nil || !strings.Contains(err.Error(), "mise use typst@latest") {
		t.Fatalf("expected missing typst error, got %v", err)
	}
}

func TestMaterializeCoverLetterPDFRealTypst(t *testing.T) {
	paths := config.Paths{Home: t.TempDir(), DataDir: filepath.Join(t.TempDir(), "data")}
	if _, err := FindTypst(paths); err != nil {
		t.Skipf("real typst binary not available in test environment: %v", err)
	}

	prof := config.ApplicantProfile{
		FullName:       "Jane Doe",
		MailingAddress: "42 Harbor Way\n1000 AA Amsterdam",
		Phone:          "+31 6 0000 0000",
		Email:          "jane@example.dev",
		EmailDomain:    "example.dev",
	}
	trickyBody := `Dear Hiring Team,

I am applying for the Senior Backend Engineer role at Acme Corp. Over the last 9 years I have built Go, C#, and TypeScript services handling €110,000+ / $120,000+ daily volume, including @internal/auth_v2 and *wildcard* routing rules with <strict> validation.

== Relevant Systems

Built an ingestion pipeline processing #1000+ items/sec with 99.95% uptime.
Line two of the same paragraph stays together.`

	absPath, filename, source, err := MaterializeCoverLetterPDF(paths, prof, CoverLetterPDFRequest{
		CoverLetter: trickyBody,
		Title:       "Senior Backend Engineer",
		Company:     "Acme Corp",
		EmailAlias:  "acmecorp@example.dev",
		Recipient:   "Acme Corp\nHiring Team\nAmsterdam",
		Date:        time.Date(2026, time.December, 13, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("real typst compile failed: %v", err)
	}
	if source != "db+default-template" {
		t.Fatalf("unexpected source: %q", source)
	}
	if filename != "Cover_Letter_Jane_Doe_Senior_Backend_Engineer_Acme_Corp.pdf" {
		t.Fatalf("unexpected filename: %q", filename)
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		t.Fatalf("read generated PDF: %v", err)
	}
	if len(data) < 500 || !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("expected non-empty PDF, got %d bytes (prefix=%q)", len(data), string(data[:min(16, len(data))]))
	}
}
