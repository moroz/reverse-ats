package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/moroz/reverse-ats/internal/config"
)

func TestApplyFullWorkspaceAndStrictTOML(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-job-search")
	secrets := filepath.Join(t.TempDir(), "secrets.env")
	t.Setenv("JOBHUNT_SECRETS", secrets)
	t.Setenv("JOBHUNT_TURSO_CONFIG", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")
	t.Setenv("JOBHUNT_DB", "")

	opts := Options{
		Dir:                    dir,
		CandidateName:          "Ada Lovelace",
		RoleSummary:            "Staff Go & Distributed Systems Engineer",
		Cities:                 []string{"Amsterdam", "London"},
		AcceptRemote:           true,
		MinSalary:              110000,
		Currency:               "EUR",
		EmailAliasDomain:       "lovelace.dev",
		LLMProvider:            "agent",
		StorageMode:            "sqlite",
		Harnesses:              []Harness{HarnessAgy, HarnessClaude, HarnessCodex},
		InitGit:                true,
		CreateMiseTOML:         true,
		CreateApplicantProfile: true,
	}

	res, err := Apply(opts)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if !res.GitInitialized {
		t.Fatalf("expected GitInitialized=true, warnings=%v", res.Warnings)
	}
	if !IsWorkspaceInitialized(dir) {
		t.Fatalf("expected IsWorkspaceInitialized=true")
	}

	// Verify strict TOML decoding on all generated config files.
	paths := config.Paths{
		Home:      dir,
		ConfigDir: filepath.Join(dir, "config"),
		DataDir:   filepath.Join(dir, "data"),
		RawDir:    filepath.Join(dir, "data", "raw"),
		PromptDir: filepath.Join(dir, "prompts"),
		DBPath:    filepath.Join(dir, "data", "jobhunt.db"),
	}
	prof, err := config.LoadProfile(paths)
	if err != nil {
		t.Fatalf("LoadProfile failed: %v", err)
	}
	if prof.CVNamePrefix != "CV_Ada_Lovelace" || prof.Salary == nil || prof.Salary.MinYearly != 110000 {
		t.Fatalf("unexpected profile: %+v", prof)
	}
	llmCfg, err := config.LoadLLM(paths)
	if err != nil || llmCfg.Provider != "agent" {
		t.Fatalf("LoadLLM: cfg=%+v err=%v", llmCfg, err)
	}
	inboxCfg, err := config.LoadInbox(paths)
	if err != nil || inboxCfg.AliasDomain != "lovelace.dev" {
		t.Fatalf("LoadInbox: cfg=%+v err=%v", inboxCfg, err)
	}
	apCfg, err := config.LoadApplicantProfile(paths)
	if err != nil || apCfg.FullName != "Ada Lovelace" || apCfg.EmailDomain != "lovelace.dev" || apCfg.EmailMode != "per-company" {
		t.Fatalf("LoadApplicantProfile: cfg=%+v err=%v", apCfg, err)
	}

	// Verify harness & repo files exist.
	for _, rel := range []string{
		".gitignore",
		"README.md",
		"AGENTS.md",
		"CLAUDE.md",
		filepath.Join(".claude", "settings.json"),
		filepath.Join(".agents", "rules", "jobhunt.md"),
		"mise.toml",
		filepath.Join("cv", "README.md"),
		filepath.Join("prompts", "triage.md"),
		filepath.Join("schemas", "job.schema.json"),
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
	}

	// Verify .claude/settings.json is valid JSON with secret deny rules.
	rawSettings, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawSettings, &parsed); err != nil {
		t.Fatalf("invalid .claude/settings.json: %v", err)
	}
	if !strings.Contains(string(rawSettings), "secrets.env") {
		t.Fatalf("expected secrets.env deny rule in .claude/settings.json")
	}

	// Verify secrets file has 0600 permissions.
	sInfo, err := os.Stat(secrets)
	if err != nil {
		t.Fatal(err)
	}
	if perm := sInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 secrets permissions, got %o", perm)
	}

	// Idempotency: custom edit to AGENTS.md is never overwritten.
	customAgents := "# Custom agent notes\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(customAgents), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := Apply(opts)
	if err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	if len(res2.Created) != 0 {
		t.Fatalf("expected 0 newly created files on re-run, got %v", res2.Created)
	}
	gotAgents, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if string(gotAgents) != customAgents {
		t.Fatalf("Apply overwrote existing AGENTS.md")
	}

	// Doctor checks validate configs and git repo cleanly.
	rep := RunDoctor(paths, opts.Harnesses)
	for _, c := range rep.Checks {
		if c.Category == "config" && c.Status != StatusOK {
			t.Fatalf("expected config check %s OK, got %s (%s)", c.Name, c.Status, c.Detail)
		}
		if c.Name == "Secrets file" && c.Status != StatusOK {
			t.Fatalf("expected Secrets file OK, got %s (%s)", c.Status, c.Detail)
		}
	}
	rendered := RenderSetupSummary(res, opts, rep)
	if !strings.Contains(rendered, "Workspace ready") || !strings.Contains(rendered, "jobhunt doctor") {
		t.Fatalf("unexpected rendered summary:\n%s", rendered)
	}
}

func TestWizardModelFullFlow(t *testing.T) {
	m := NewWizardModel("./demo-search")
	// Verify personal profile fields start blank rather than pre-filled.
	for _, f := range m.profileFields {
		if f.kind == fieldText && f.value != "" {
			t.Fatalf("expected blank initial value for profile field %q, got %q", f.label, f.value)
		}
	}
	// Force deterministic initial harness state regardless of host PATH.
	m.harnessSelected = map[Harness]bool{HarnessAgy: true, HarnessClaude: false, HarnessCodex: false}

	send := func(msg tea.KeyMsg) {
		next, _ := m.Update(msg)
		m = next.(WizardModel)
	}
	key := func(kt tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: kt} }
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

	// Step 0: Workspace (enter advances focus from dir -> git toggle, enter again -> step 1).
	if !strings.Contains(m.View(), "1. Workspace") {
		t.Fatalf("expected step 0 view")
	}
	send(key(tea.KeyEnter))
	send(key(tea.KeyEnter))
	if m.step != stepHarness {
		t.Fatalf("expected stepHarness, got %v", m.step)
	}

	// Step 1: Harness (move down twice to codex, Space to enable codex, Enter to advance).
	if !strings.Contains(m.View(), "2. Choose Your Coding Agent Harness") {
		t.Fatalf("expected step 1 view")
	}
	send(key(tea.KeyDown))
	send(key(tea.KeyDown))
	send(key(tea.KeySpace))
	send(key(tea.KeyEnter))
	if m.step != stepProfile {
		t.Fatalf("expected stepProfile, got %v", m.step)
	}

	// Step 2: Profile (type name, skip through remaining fields to step 3).
	if !strings.Contains(m.View(), "3. Candidate Profile") {
		t.Fatalf("expected step 2 view")
	}
	send(runes("Grace Hopper"))
	for i := 0; i < len(m.profileFields); i++ {
		send(key(tea.KeyEnter))
	}
	if m.step != stepStack {
		t.Fatalf("expected stepStack, got %v", m.step)
	}

	// Step 3: Stack (move down to Storage, press Right to pick turso, press Enter to step 4).
	if !strings.Contains(m.View(), "4. Triage, Storage & Toolchain") {
		t.Fatalf("expected step 3 view")
	}
	send(key(tea.KeyDown))
	send(key(tea.KeyRight))
	send(key(tea.KeyEnter))
	if m.step != stepReview {
		t.Fatalf("expected stepReview, got %v", m.step)
	}

	// Test Esc goes back cleanly, then return to Review and confirm.
	send(key(tea.KeyEsc))
	if m.step != stepStack {
		t.Fatalf("expected Esc to go back to stepStack, got %v", m.step)
	}
	send(key(tea.KeyEnter))
	if !strings.Contains(m.View(), "5. Review & Create Workspace") {
		t.Fatalf("expected step 4 review view")
	}
	send(key(tea.KeyEnter))
	if !m.confirmed || m.canceled {
		t.Fatalf("expected confirmed=true canceled=false, got confirmed=%t canceled=%t", m.confirmed, m.canceled)
	}

	opts := m.BuildOptions()
	if opts.Dir != "./demo-search" || opts.CandidateName != "Grace Hopper" || opts.StorageMode != "turso" {
		t.Fatalf("unexpected BuildOptions: %+v", opts)
	}
	if len(opts.Harnesses) != 2 || opts.Harnesses[0] != HarnessAgy || opts.Harnesses[1] != HarnessCodex {
		t.Fatalf("unexpected harnesses: %+v", opts.Harnesses)
	}
}
