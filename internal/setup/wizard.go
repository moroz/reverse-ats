package setup

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	styleBrand = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#5B21B6", Dark: "#C4B5FD"})
	styleStepActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#1E1B4B"}).
			Background(lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#A78BFA"}).
			Padding(0, 1)
	styleStepDone = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"})
	styleStepPending = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#6B7280"})
	styleCard = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.AdaptiveColor{Light: "#D1D5DB", Dark: "#4B5563"}).
			Padding(1, 2).
			Width(76)
	styleHeading = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#111827", Dark: "#F9FAFB"})
	styleLabel = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#374151", Dark: "#D1D5DB"})
	styleMuted = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#9CA3AF"})
	styleAccent = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#A78BFA"})
	styleOK = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"})
	styleWarn = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FBBF24"})
	styleMiss = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"})
	styleInputActive = lipgloss.NewStyle().
				Border(lipgloss.NormalBorder(), false, false, false, true).
				BorderForeground(lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#A78BFA"}).
				PaddingLeft(1)
	styleInputInactive = lipgloss.NewStyle().
				Border(lipgloss.NormalBorder(), false, false, false, true).
				BorderForeground(lipgloss.AdaptiveColor{Light: "#E5E7EB", Dark: "#374151"}).
				PaddingLeft(1)
	styleCode = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#93C5FD"})
)

type wizardStep int

const (
	stepWorkspace wizardStep = iota
	stepHarness
	stepProfile
	stepStack
	stepReview
)

var stepNames = []string{"Workspace", "Harness", "Profile", "Toolchain", "Review"}

type wizardFieldKind int

const (
	fieldText wizardFieldKind = iota
	fieldToggle
	fieldSelect
)

type wizardField struct {
	label       string
	hint        string
	kind        wizardFieldKind
	value       string
	placeholder string
	checked     bool
	options     []string
	optionIndex int
}

// WizardModel is a Bubble Tea model for the interactive repository setup wizard.
type WizardModel struct {
	step      wizardStep
	focus     int
	canceled  bool
	confirmed bool
	errMsg    string

	// Step 0: Workspace & Git
	wsFields []wizardField

	// Step 1: Harness multi-select
	harnessSelected map[Harness]bool
	harnessInstalled map[Harness]bool

	// Step 2: Profile basics
	profileFields []wizardField

	// Step 3: Triage, Storage & Toolchain
	stackFields []wizardField
}

// NewWizardModel initializes a Bubble Tea wizard pre-populated with sensible defaults.
func NewWizardModel(defaultDir string) WizardModel {
	if strings.TrimSpace(defaultDir) == "" {
		defaultDir = "."
	}
	installed := make(map[Harness]bool, len(AllHarnesses))
	selected := make(map[Harness]bool, len(AllHarnesses))
	anyInstalled := false
	for _, h := range AllHarnesses {
		if _, err := exec.LookPath(InfoForHarness(h).Binary); err == nil {
			installed[h] = true
			selected[h] = true
			anyInstalled = true
		}
	}
	if !anyInstalled {
		selected[HarnessAgy] = true
		selected[HarnessClaude] = true
	}

	return WizardModel{
		step: stepWorkspace,
		wsFields: []wizardField{
			{
				label:       "Workspace directory",
				hint:        "Keep your private job-search repo separate from the jobhunt binary.",
				kind:        fieldText,
				value:       defaultDir,
				placeholder: "./my-job-search",
			},
			{
				label:   "Initialize Git repository",
				hint:    "Runs `git init -b main`, creates a privacy-safe .gitignore, and stages initial files.",
				kind:    fieldToggle,
				checked: true,
			},
		},
		harnessSelected:  selected,
		harnessInstalled: installed,
		profileFields: []wizardField{
			{
				label:       "Your name (optional)",
				hint:        "Used for CV filename prefix and gitignored config/applicant-profile.toml.",
				kind:        fieldText,
				placeholder: "Your Name",
			},
			{
				label:       "Target role summary",
				hint:        "Used by prefiltering and LLM triage scoring (edit config/profile.toml anytime).",
				kind:        fieldText,
				placeholder: "e.g. Senior Backend Engineer — Python, Go, Postgres",
			},
			{
				label:       "Preferred cities (comma-separated, optional)",
				hint:        "Leave blank for remote-only.",
				kind:        fieldText,
				placeholder: "e.g. Berlin, London",
			},
			{
				label:       "Minimum yearly salary & currency (optional)",
				hint:        "Format: `<amount> <CURRENCY>`, e.g. `100000 USD` or `80000 EUR`. Leave blank to skip.",
				kind:        fieldText,
				placeholder: "e.g. 90000 USD",
			},
			{
				label:       "Per-company email alias domain (optional)",
				hint:        "Enables company@yourdomain.tld matching in `jobhunt inbox` and `jobhunt apply`.",
				kind:        fieldText,
				placeholder: "e.g. example.dev (leave blank to skip)",
			},
			{
				label:   "Accept remote roles",
				hint:    "Include remote postings in prefilter rules.",
				kind:    fieldToggle,
				checked: true,
			},
		},
		stackFields: []wizardField{
			{
				label:       "Triage LLM mode",
				hint:        "`harness` forks straight to claude/agy/codex (no API key). Left/Right or Space to cycle.",
				kind:        fieldSelect,
				options:     []string{"harness", "agent", "anthropic", "openai", "command"},
				optionIndex: 0,
			},
			{
				label:       "Database backend",
				hint:        "`sqlite` works zero-config; `turso` adds local tursogo replica + background cloud sync.",
				kind:        fieldSelect,
				options:     []string{"sqlite", "turso"},
				optionIndex: 0,
			},
			{
				label:   "Create mise.toml task runner",
				hint:    "Adds `mise run crm|next|scrape|run|inbox|doctor|playwright-install` tasks.",
				kind:    fieldToggle,
				checked: true,
			},
			{
				label:   "Scaffold config/applicant-profile.toml (gitignored)",
				hint:    "Enables `jobhunt apply` Playwright form prefilling (never auto-submits).",
				kind:    fieldToggle,
				checked: true,
			},
		},
	}
}

// RunWizard launches the Bubble Tea interactive setup wizard on the active terminal
// and returns the chosen Options (or canceled=true if the user aborted).
func RunWizard(defaultDir string) (Options, bool, error) {
	m := NewWizardModel(defaultDir)
	prog := tea.NewProgram(m)
	finalModel, err := prog.Run()
	if err != nil {
		return Options{}, false, err
	}
	wm, ok := finalModel.(WizardModel)
	if !ok {
		return Options{}, true, nil
	}
	if wm.canceled || !wm.confirmed {
		return Options{}, true, nil
	}
	return wm.BuildOptions(), false, nil
}

func (m WizardModel) Init() tea.Cmd {
	return nil
}

func (m *WizardModel) activeFields() []wizardField {
	switch m.step {
	case stepWorkspace:
		return m.wsFields
	case stepProfile:
		return m.profileFields
	case stepStack:
		return m.stackFields
	default:
		return nil
	}
}

func (m *WizardModel) fieldCount() int {
	switch m.step {
	case stepHarness:
		return len(AllHarnesses)
	case stepReview:
		return 0
	default:
		return len(m.activeFields())
	}
}

func (m WizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	m.errMsg = ""
	k := keyMsg.String()

	switch k {
	case "ctrl+c":
		m.canceled = true
		return m, tea.Quit
	case "esc":
		if m.step > stepWorkspace {
			m.step--
			m.focus = 0
		} else {
			m.canceled = true
			return m, tea.Quit
		}
		return m, nil
	}

	// Step-specific handling.
	switch m.step {
	case stepReview:
		switch k {
		case "enter", "y", "Y":
			m.confirmed = true
			return m, tea.Quit
		case "q", "n", "N":
			m.canceled = true
			return m, tea.Quit
		case "backspace", "left":
			m.step--
			m.focus = 0
		}
		return m, nil

	case stepHarness:
		switch k {
		case "up", "k", "shift+tab":
			if m.focus > 0 {
				m.focus--
			}
		case "down", "j", "tab":
			if m.focus < len(AllHarnesses)-1 {
				m.focus++
			}
		case " ":
			h := AllHarnesses[m.focus]
			m.harnessSelected[h] = !m.harnessSelected[h]
		case "enter":
			if len(m.selectedHarnesses()) == 0 {
				m.errMsg = "Select at least one harness with Space (you can use all three)."
				return m, nil
			}
			m.step++
			m.focus = 0
		case "q":
			m.canceled = true
			return m, tea.Quit
		}
		return m, nil

	default:
		fields := m.activeFields()
		if len(fields) == 0 {
			return m, nil
		}
		if m.focus >= len(fields) {
			m.focus = len(fields) - 1
		}
		cur := &fields[m.focus]

		switch k {
		case "tab", "down":
			if m.focus < len(fields)-1 {
				m.focus++
			} else if k == "tab" {
				m.advanceStep()
			}
			return m, nil
		case "shift+tab", "up":
			if m.focus > 0 {
				m.focus--
			}
			return m, nil
		case "enter":
			if m.focus < len(fields)-1 && cur.kind == fieldText {
				m.focus++
				return m, nil
			}
			m.advanceStep()
			return m, nil
		}

		switch cur.kind {
		case fieldToggle:
			if k == " " || k == "left" || k == "right" {
				cur.checked = !cur.checked
			}
		case fieldSelect:
			switch k {
			case " ", "right", "l":
				cur.optionIndex = (cur.optionIndex + 1) % len(cur.options)
			case "left", "h":
				cur.optionIndex = (cur.optionIndex - 1 + len(cur.options)) % len(cur.options)
			}
		case fieldText:
			switch keyMsg.Type {
			case tea.KeyBackspace:
				runes := []rune(cur.value)
				if len(runes) > 0 {
					cur.value = string(runes[:len(runes)-1])
				}
			case tea.KeyCtrlU:
				cur.value = ""
			case tea.KeySpace:
				cur.value += " "
			case tea.KeyRunes:
				cur.value += string(keyMsg.Runes)
			}
		}
	}

	return m, nil
}

func (m *WizardModel) advanceStep() {
	if m.step == stepWorkspace {
		dir := strings.TrimSpace(m.wsFields[0].value)
		if dir == "" {
			m.errMsg = "Workspace directory cannot be empty (use `.` for current directory)."
			return
		}
	}
	if m.step < stepReview {
		m.step++
		m.focus = 0
	}
}

func (m WizardModel) selectedHarnesses() []Harness {
	var out []Harness
	for _, h := range AllHarnesses {
		if m.harnessSelected[h] {
			out = append(out, h)
		}
	}
	return out
}

// BuildOptions translates the wizard's current form state into setup.Options.
func (m WizardModel) BuildOptions() Options {
	dir := strings.TrimSpace(m.wsFields[0].value)
	if dir == "" {
		dir = "."
	}
	cities := splitCSV(m.profileFields[2].value)
	minSal, currency := parseSalaryCurrency(m.profileFields[3].value)

	return Options{
		Dir:                    dir,
		InitGit:                m.wsFields[1].checked,
		Harnesses:              m.selectedHarnesses(),
		CandidateName:          strings.TrimSpace(m.profileFields[0].value),
		RoleSummary:            strings.TrimSpace(m.profileFields[1].value),
		Cities:                 cities,
		MinSalary:              minSal,
		Currency:               currency,
		EmailAliasDomain:       strings.TrimSpace(m.profileFields[4].value),
		AcceptRemote:           m.profileFields[5].checked,
		LLMProvider:            m.stackFields[0].options[m.stackFields[0].optionIndex],
		StorageMode:            m.stackFields[1].options[m.stackFields[1].optionIndex],
		CreateMiseTOML:         m.stackFields[2].checked,
		CreateApplicantProfile: m.stackFields[3].checked,
	}
}

func (m WizardModel) View() string {
	var b strings.Builder

	// Header + Stepper.
	b.WriteString(styleBrand.Render("jobhunt") + styleMuted.Render(" — agentic job-search workspace setup") + "\n")
	var steps []string
	for i, name := range stepNames {
		label := fmt.Sprintf("%d.%s", i+1, name)
		switch {
		case wizardStep(i) == m.step:
			steps = append(steps, styleStepActive.Render(label))
		case wizardStep(i) < m.step:
			steps = append(steps, styleStepDone.Render("✓ "+name))
		default:
			steps = append(steps, styleStepPending.Render(label))
		}
	}
	b.WriteString(strings.Join(steps, styleMuted.Render("  ›  ")) + "\n\n")

	var body strings.Builder
	switch m.step {
	case stepWorkspace:
		body.WriteString(styleHeading.Render("1. Workspace & Git Repository") + "\n")
		body.WriteString(styleMuted.Render("The `jobhunt` binary is the engine; this directory becomes your private\nagentic job-search repository (configs, prompts, CV sources, agent rules).") + "\n\n")
		body.WriteString(renderFields(m.wsFields, m.focus))

	case stepHarness:
		body.WriteString(styleHeading.Render("2. Choose Your Coding Agent Harness") + "\n")
		body.WriteString(styleMuted.Render("Select one or more harnesses (Space to toggle). We'll scaffold matching\ninstructions and secret-guard rules for each.") + "\n\n")
		for i, h := range AllHarnesses {
			info := InfoForHarness(h)
			cursor := "  "
			if i == m.focus {
				cursor = styleAccent.Render("▸ ")
			}
			box := "[ ]"
			if m.harnessSelected[h] {
				box = styleOK.Render("[✓]")
			}
			badge := styleMuted.Render("(not on PATH)")
			if m.harnessInstalled[h] {
				badge = styleOK.Render("(installed)")
			}
			title := info.Name
			if i == m.focus {
				title = styleAccent.Render(title)
			}
			body.WriteString(fmt.Sprintf("%s%s %s %s\n", cursor, box, title, badge))
			body.WriteString("      " + styleMuted.Render(info.Description) + "\n\n")
		}

	case stepProfile:
		body.WriteString(styleHeading.Render("3. Candidate Profile Basics") + "\n")
		body.WriteString(styleMuted.Render("Seeds config/profile.toml and gitignored config/applicant-profile.toml.\nYou can edit any field later.") + "\n\n")
		body.WriteString(renderFields(m.profileFields, m.focus))

	case stepStack:
		body.WriteString(styleHeading.Render("4. Triage, Storage & Toolchain") + "\n")
		body.WriteString(styleMuted.Render("Choose how postings are scored, where the DB lives, and helper scaffolding.") + "\n\n")
		body.WriteString(renderFields(m.stackFields, m.focus))

	case stepReview:
		opts := m.BuildOptions()
		absDir, _ := filepath.Abs(opts.Dir)
		var hNames []string
		for _, h := range opts.Harnesses {
			hNames = append(hNames, string(h))
		}
		body.WriteString(styleHeading.Render("5. Review & Create Workspace") + "\n")
		body.WriteString(styleMuted.Render("Existing files are never overwritten. Press Enter to create.") + "\n\n")
		body.WriteString(fmt.Sprintf("%s  %s\n", styleLabel.Render("Directory:  "), absDir))
		body.WriteString(fmt.Sprintf("%s  %s\n", styleLabel.Render("Git repo:   "), yesNo(opts.InitGit)))
		body.WriteString(fmt.Sprintf("%s  %s\n", styleLabel.Render("Harnesses:  "), strings.Join(hNames, ", ")))
		summaryDisplay := opts.RoleSummary
		if summaryDisplay == "" {
			summaryDisplay = "(edit config/profile.toml)"
		}
		citiesDisplay := strings.Join(opts.Cities, ", ")
		if citiesDisplay == "" {
			citiesDisplay = "remote only"
		}
		salaryDisplay := "not set"
		if opts.MinSalary > 0 {
			salaryDisplay = fmt.Sprintf("%d %s", opts.MinSalary, opts.Currency)
		}
		body.WriteString(fmt.Sprintf("%s  %s\n", styleLabel.Render("Summary:    "), summaryDisplay))
		body.WriteString(fmt.Sprintf("%s  %s (remote=%t)\n", styleLabel.Render("Location:   "), citiesDisplay, opts.AcceptRemote))
		body.WriteString(fmt.Sprintf("%s  %s\n", styleLabel.Render("Salary min: "), salaryDisplay))
		if opts.EmailAliasDomain != "" {
			body.WriteString(fmt.Sprintf("%s  * @%s\n", styleLabel.Render("Email alias:"), opts.EmailAliasDomain))
		}
		body.WriteString(fmt.Sprintf("%s  %s  •  %s %s\n", styleLabel.Render("Triage/DB:  "), opts.LLMProvider, styleLabel.Render("Storage:"), opts.StorageMode))
		body.WriteString(fmt.Sprintf("%s  mise.toml=%s  •  applicant-profile.toml=%s\n", styleLabel.Render("Extras:     "), yesNo(opts.CreateMiseTOML), yesNo(opts.CreateApplicantProfile)))
		body.WriteString(fmt.Sprintf("%s  OS keyring (`jobhunt secrets set ...` / `generate-key`) or mise/env vars\n", styleLabel.Render("Secrets:    ")))
	}

	if m.errMsg != "" {
		body.WriteString("\n" + styleMiss.Render("! "+m.errMsg))
	}

	b.WriteString(styleCard.Render(strings.TrimRight(body.String(), "\n")) + "\n")

	// Footer keybinds.
	switch m.step {
	case stepHarness:
		b.WriteString(styleMuted.Render("↑/↓ move  •  space toggle  •  enter continue  •  esc back  •  ctrl+c quit") + "\n")
	case stepReview:
		b.WriteString(styleMuted.Render("enter create workspace  •  esc back  •  q / ctrl+c cancel") + "\n")
	default:
		b.WriteString(styleMuted.Render("↑/↓/tab move  •  space toggle/cycle  •  enter next  •  esc back  •  ctrl+c quit") + "\n")
	}

	return b.String()
}

func renderFields(fields []wizardField, focus int) string {
	var b strings.Builder
	for i, f := range fields {
		active := i == focus
		boxStyle := styleInputInactive
		label := styleLabel.Render(f.label)
		if active {
			boxStyle = styleInputActive
			label = styleAccent.Render(f.label)
		}

		var content strings.Builder
		content.WriteString(label + "\n")
		switch f.kind {
		case fieldText:
			val := f.value
			if val == "" && !active {
				val = styleMuted.Render(f.placeholder)
			} else if active {
				val = val + styleAccent.Render("▌")
			}
			content.WriteString(val + "\n")
		case fieldToggle:
			box := "[ ]"
			state := "No"
			if f.checked {
				box = styleOK.Render("[✓]")
				state = "Yes"
			}
			content.WriteString(fmt.Sprintf("%s %s\n", box, state))
		case fieldSelect:
			var pills []string
			for j, opt := range f.options {
				if j == f.optionIndex {
					pills = append(pills, styleStepActive.Render(opt))
				} else {
					pills = append(pills, styleMuted.Render(opt))
				}
			}
			content.WriteString(strings.Join(pills, "  ") + "\n")
		}
		if active && f.hint != "" {
			content.WriteString(styleMuted.Render(f.hint))
		}
		b.WriteString(boxStyle.Render(strings.TrimRight(content.String(), "\n")) + "\n\n")
	}
	return b.String()
}

// RenderDoctor formats a DoctorReport with Lip Gloss styling for terminal display.
func RenderDoctor(rep DoctorReport) string {
	var b strings.Builder
	b.WriteString(styleBrand.Render("jobhunt doctor") + styleMuted.Render(" — "+rep.Workspace) + "\n\n")
	for _, c := range rep.Checks {
		var icon string
		switch c.Status {
		case StatusOK:
			icon = styleOK.Render("✓")
		case StatusWarn:
			icon = styleWarn.Render("!")
		default:
			icon = styleMiss.Render("✗")
		}
		b.WriteString(fmt.Sprintf("  %s %s %s\n", icon, styleLabel.Render(fmt.Sprintf("%-24s", c.Name)), c.Detail))
		if c.Hint != "" {
			b.WriteString("      " + styleMuted.Render("→ ") + styleCode.Render(c.Hint) + "\n")
		}
	}
	return b.String()
}

// RenderSetupSummary prints the post-wizard summary, doctor checklist, and tailored next steps.
func RenderSetupSummary(res Result, opts Options, rep DoctorReport) string {
	var b strings.Builder
	b.WriteString("\n" + styleOK.Render("✓ Workspace ready:") + " " + res.Dir + "\n")
	if len(res.Created) > 0 {
		b.WriteString(styleMuted.Render(fmt.Sprintf("  Created %d file(s): %s", len(res.Created), strings.Join(res.Created, ", "))) + "\n")
	}
	if len(res.Skipped) > 0 {
		b.WriteString(styleMuted.Render(fmt.Sprintf("  Kept %d existing file(s)", len(res.Skipped))) + "\n")
	}
	if res.GitInitialized {
		if res.GitCommitted {
			b.WriteString(styleOK.Render("  ✓ Git repository initialized with initial commit") + "\n")
		} else {
			b.WriteString(styleWarn.Render("  ! Git repository initialized (files staged)") + "\n")
		}
	}
	for _, w := range res.Warnings {
		b.WriteString(styleWarn.Render("  ! "+w) + "\n")
	}

	b.WriteString("\n" + RenderDoctor(rep) + "\n")

	var next strings.Builder
	next.WriteString(styleHeading.Render("Next steps") + "\n")
	stepNum := 1
	addStep := func(title, cmd string) {
		next.WriteString(fmt.Sprintf("  %d. %s\n     %s\n", stepNum, title, styleCode.Render(cmd)))
		stepNum++
	}
	if opts.Dir != "." && opts.Dir != "" {
		addStep("Enter your workspace repository", "cd "+opts.Dir)
	}
	if opts.CreateMiseTOML {
		addStep("Trust mise.toml (if using mise)", "mise trust")
	}
	if opts.CreateApplicantProfile {
		addStep("Install Playwright + Chromium for form prefill", "jobhunt apply --install")
	}
	if opts.StorageMode == "turso" {
		addStep("Store Turso credentials in your OS keyring", "jobhunt secrets set TURSO_DATABASE_URL\n     jobhunt secrets set TURSO_AUTH_TOKEN")
	}
	if opts.EmailAliasDomain != "" {
		addStep("Store inbox credentials & encryption key in your OS keyring", "jobhunt secrets set FASTMAIL_API_TOKEN\n     jobhunt secrets generate-key")
	}
	addStep("Add a company job board & scrape postings", "jobhunt detect-ats https://example.com/careers --add\n     jobhunt scrape")
	addStep("Open the local CRM or check your next queued application", "jobhunt crm   # or: jobhunt next")

	b.WriteString(styleCard.Render(strings.TrimRight(next.String(), "\n")) + "\n")
	return b.String()
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseSalaryCurrency(s string) (int, string) {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) == 0 {
		return 0, ""
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, fields[0])
	amount, err := strconv.Atoi(digits)
	if err != nil || amount <= 0 {
		return 0, ""
	}
	currency := "USD"
	if len(fields) >= 2 && len(fields[1]) == 3 {
		currency = strings.ToUpper(fields[1])
	}
	return amount, currency
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
