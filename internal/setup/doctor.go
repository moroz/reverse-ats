package setup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/moroz/reverse-ats/internal/apply"
	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/secrets"
)

// CheckStatus represents the state of a single doctor check.
type CheckStatus string

const (
	StatusOK   CheckStatus = "ok"
	StatusWarn CheckStatus = "warn"
	StatusMiss CheckStatus = "missing"
)

// CheckResult is one line in the toolchain & workspace preflight report.
type CheckResult struct {
	Category string      `json:"category"`
	Name     string      `json:"name"`
	Status   CheckStatus `json:"status"`
	Detail   string      `json:"detail"`
	Hint     string      `json:"hint,omitempty"`
}

// DoctorReport aggregates all preflight checks for a workspace.
type DoctorReport struct {
	Workspace string        `json:"workspace"`
	Checks    []CheckResult `json:"checks"`
}

// RunDoctor inspects the workspace configs, git repository, mise, Playwright/Chromium,
// installed AI harnesses, OS keyring availability, and secret sources (without ever printing secret values).
func RunDoctor(paths config.Paths, expectedHarnesses []Harness) DoctorReport {
	rep := DoctorReport{Workspace: paths.Home}

	// 1. Git binary & repo check.
	if gitBin, err := exec.LookPath("git"); err == nil {
		if _, err := os.Stat(filepath.Join(paths.Home, ".git")); err == nil {
			detail := fmt.Sprintf("repo initialized (%s)", gitBin)
			remoteOut, rErr := exec.Command("git", "-C", paths.Home, "remote").Output()
			if rErr == nil && strings.TrimSpace(string(remoteOut)) == "" {
				rep.Checks = append(rep.Checks, CheckResult{
					Category: "vcs",
					Name:     "Git repository",
					Status:   StatusOK,
					Detail:   detail + ", no remote yet",
					Hint:     "gh repo create my-job-search --private --source=. --push",
				})
			} else {
				rep.Checks = append(rep.Checks, CheckResult{
					Category: "vcs",
					Name:     "Git repository",
					Status:   StatusOK,
					Detail:   detail,
				})
			}
		} else {
			rep.Checks = append(rep.Checks, CheckResult{
				Category: "vcs",
				Name:     "Git repository",
				Status:   StatusWarn,
				Detail:   "git installed, but workspace is not a git repo",
				Hint:     "git init -b main && git add . && git commit -m \"Initialize jobhunt workspace\"",
			})
		}
	} else {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "vcs",
			Name:     "Git",
			Status:   StatusMiss,
			Detail:   "git not found on PATH",
			Hint:     "Install Git: https://git-scm.com/downloads",
		})
	}

	// 2. mise task runner check.
	if miseBin, err := exec.LookPath("mise"); err == nil {
		detail := miseBin
		if _, err := os.Stat(filepath.Join(paths.Home, "mise.toml")); err == nil {
			detail += " (mise.toml present)"
		}
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "toolchain",
			Name:     "mise",
			Status:   StatusOK,
			Detail:   detail,
		})
	} else {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "toolchain",
			Name:     "mise",
			Status:   StatusWarn,
			Detail:   "not found on PATH (optional task runner)",
			Hint:     "curl https://mise.run | sh && mise trust",
		})
	}

	// 2b. typst compiler check (optional — used for cover letter PDF generation).
	if typstBin, err := apply.FindTypst(paths); err == nil {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "toolchain",
			Name:     "typst",
			Status:   StatusOK,
			Detail:   typstBin,
		})
	} else {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "toolchain",
			Name:     "typst",
			Status:   StatusWarn,
			Detail:   "not found (optional — compiles cover letters to PDF)",
			Hint:     "mise use typst@latest",
		})
	}

	// 3. Playwright & Chromium check.
	chromiumPath := findChromium()
	pwCache := findPlaywrightDriver()
	switch {
	case pwCache != "" && chromiumPath != "":
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "apply",
			Name:     "Playwright + Chromium",
			Status:   StatusOK,
			Detail:   fmt.Sprintf("driver cached, browser: %s", chromiumPath),
		})
	case chromiumPath != "":
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "apply",
			Name:     "Playwright + Chromium",
			Status:   StatusWarn,
			Detail:   fmt.Sprintf("browser found (%s), Playwright Go driver not yet installed", chromiumPath),
			Hint:     "jobhunt apply --install",
		})
	default:
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "apply",
			Name:     "Playwright + Chromium",
			Status:   StatusWarn,
			Detail:   "Playwright driver / Chromium not detected (needed for `jobhunt apply`)",
			Hint:     "jobhunt apply --install",
		})
	}

	// 4. AI coding harnesses.
	harnesses := expectedHarnesses
	if len(harnesses) == 0 {
		harnesses = detectConfiguredHarnesses(paths.Home)
	}
	if len(harnesses) == 0 {
		harnesses = AllHarnesses
	}
	foundAnyHarness := false
	for _, h := range harnesses {
		info := InfoForHarness(h)
		if p, err := exec.LookPath(info.Binary); err == nil {
			foundAnyHarness = true
			rep.Checks = append(rep.Checks, CheckResult{
				Category: "harness",
				Name:     info.Name,
				Status:   StatusOK,
				Detail:   p,
			})
		} else {
			status := StatusWarn
			if len(expectedHarnesses) > 0 {
				status = StatusMiss
			}
			rep.Checks = append(rep.Checks, CheckResult{
				Category: "harness",
				Name:     info.Name,
				Status:   status,
				Detail:   fmt.Sprintf("`%s` not found on PATH", info.Binary),
				Hint:     info.InstallHint,
			})
		}
	}
	if !foundAnyHarness && len(expectedHarnesses) == 0 {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "harness",
			Name:     "Agent instructions",
			Status:   StatusWarn,
			Detail:   "no harness CLI detected on PATH (agy / claude / codex)",
			Hint:     "Install one of agy, claude, or codex — or configure an API provider in config/llm.toml",
		})
	}

	// 5. Workspace TOML configs validation.
	checkConfig := func(name string, required bool, fn func() error) {
		p := filepath.Join(paths.ConfigDir, name+".toml")
		if config.NeedsConversion(paths, name) {
			rep.Checks = append(rep.Checks, CheckResult{
				Category: "config",
				Name:     "config/" + name + ".toml",
				Status:   StatusMiss,
				Detail:   fmt.Sprintf("legacy config/%s.jsonc found; needs TOML conversion", name),
				Hint:     "See \"Upgrading from JSONC\" in README.md",
			})
			return
		}
		if _, err := os.Stat(p); err != nil {
			st := StatusWarn
			if required {
				st = StatusMiss
			}
			rep.Checks = append(rep.Checks, CheckResult{
				Category: "config",
				Name:     "config/" + name + ".toml",
				Status:   st,
				Detail:   "not created yet",
				Hint:     "Run `jobhunt init` to scaffold default configs",
			})
			return
		}
		if err := fn(); err != nil {
			rep.Checks = append(rep.Checks, CheckResult{
				Category: "config",
				Name:     "config/" + name + ".toml",
				Status:   StatusMiss,
				Detail:   err.Error(),
			})
			return
		}
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "config",
			Name:     "config/" + name + ".toml",
			Status:   StatusOK,
			Detail:   "valid TOML",
		})
	}

	checkConfig("profile", true, func() error { _, err := config.LoadProfile(paths); return err })
	checkConfig("llm", true, func() error { _, err := config.LoadLLM(paths); return err })
	checkConfig("inbox", false, func() error { _, err := config.LoadInbox(paths); return err })
	checkConfig("applicant-profile", false, func() error { _, err := config.LoadApplicantProfile(paths); return err })

	// 6. OS keyring availability & configured secret sources (NEVER prints values).
	if ok, probeErr := secrets.ProbeKeyring(); ok {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "security",
			Name:     "OS keyring",
			Status:   StatusOK,
			Detail:   fmt.Sprintf("OK (OS keyring, service: %s)", secrets.ServiceName),
		})
	} else {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "security",
			Name:     "OS keyring",
			Status:   StatusWarn,
			Detail:   fmt.Sprintf("unavailable (%v); falling back to env vars (e.g. mise)", probeErr),
			Hint:     "Unlock/start your OS keyring service or inject secrets via mise age-encrypted env vars",
		})
	}

	statuses := secrets.ListStatus(config.ConfiguredSecretKeys(paths))
	var configured []string
	for _, st := range statuses {
		if st.Set {
			configured = append(configured, fmt.Sprintf("%s (%s)", st.Key, st.Source))
		}
	}
	if len(configured) > 0 {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "security",
			Name:     "Secrets",
			Status:   StatusOK,
			Detail:   fmt.Sprintf("%d configured: %s", len(configured), strings.Join(configured, ", ")),
		})
	} else {
		rep.Checks = append(rep.Checks, CheckResult{
			Category: "security",
			Name:     "Secrets",
			Status:   StatusOK,
			Detail:   "none configured yet (local SQLite + harness/agent triage need no secrets)",
			Hint:     "Use `jobhunt secrets set <KEY>` or `jobhunt secrets generate-key` when needed",
		})
	}

	if _, err := os.Stat(filepath.Join(paths.ConfigDir, "inbox.toml")); err == nil {
		if inboxCfg, err := config.LoadInbox(paths); err == nil && (inboxCfg.StoreEmails == nil || *inboxCfg.StoreEmails) {
			keyVal, keySrc := secrets.Lookup("JOBHUNT_SECRET_KEY_BASE")
			if keyVal == "" {
				keyVal, keySrc = secrets.Lookup("SECRET_KEY_BASE")
			}
			if strings.TrimSpace(keyVal) != "" {
				rep.Checks = append(rep.Checks, CheckResult{
					Category: "security",
					Name:     "Mail encryption key",
					Status:   StatusOK,
					Detail:   fmt.Sprintf("JOBHUNT_SECRET_KEY_BASE configured (%s)", keySrc),
				})
			} else {
				rep.Checks = append(rep.Checks, CheckResult{
					Category: "security",
					Name:     "Mail encryption key",
					Status:   StatusMiss,
					Detail:   "JOBHUNT_SECRET_KEY_BASE is not set (required by `jobhunt inbox` and `jobhunt crm`)",
					Hint:     "Set JOBHUNT_SECRET_KEY_BASE as an age-encrypted env var in mise.toml (or run `jobhunt secrets generate-key`, or set `storeEmails = false` in config/inbox.toml)",
				})
			}
		}
	}

	return rep
}

func detectConfiguredHarnesses(home string) []Harness {
	var out []Harness
	if _, err := os.Stat(filepath.Join(home, ".agents", "rules", "jobhunt.md")); err == nil {
		out = append(out, HarnessAgy)
	}
	if _, err := os.Stat(filepath.Join(home, "CLAUDE.md")); err == nil {
		out = append(out, HarnessClaude)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		out = append(out, HarnessCodex)
	}
	return out
}

func findChromium() string {
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, base := range []string{
			filepath.Join(home, ".cache", "ms-playwright"),
			filepath.Join(home, "Library", "Caches", "ms-playwright"),
		} {
			matches, _ := filepath.Glob(filepath.Join(base, "chromium-*"))
			if len(matches) > 0 {
				return matches[0]
			}
		}
	}
	return ""
}

func findPlaywrightDriver() string {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(cacheDir, "ms-playwright-go")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	return dir
}
