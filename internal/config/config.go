package config

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

type Paths struct {
	Home        string
	ConfigDir   string
	DataDir     string
	RawDir      string
	PromptDir   string
	DBPath      string
	RiverDBPath string
}

// ResolvePaths locates the jobhunt workspace directory (JOBHUNT_HOME or current working directory).
func ResolvePaths() Paths {
	home := os.Getenv("JOBHUNT_HOME")
	if home == "" {
		wd, err := os.Getwd()
		if err != nil {
			home = "."
		} else {
			home = wd
		}
	}
	absHome, err := filepath.Abs(home)
	if err == nil {
		home = absHome
	}
	dataDir := filepath.Join(home, "data")
	riverDBPath := strings.TrimSpace(os.Getenv("JOBHUNT_RIVER_DB"))
	if riverDBPath == "" {
		riverDBPath = filepath.Join(dataDir, "river.db")
	} else if !filepath.IsAbs(riverDBPath) {
		riverDBPath = filepath.Join(home, riverDBPath)
	}
	return Paths{
		Home:        home,
		ConfigDir:   filepath.Join(home, "config"),
		DataDir:     dataDir,
		RawDir:      filepath.Join(dataDir, "raw"),
		PromptDir:   filepath.Join(home, "prompts"),
		DBPath:      filepath.Join(dataDir, "jobhunt.db"),
		RiverDBPath: riverDBPath,
	}
}

type LocationConfig struct {
	Cities                  []string `toml:"cities"`
	OnsiteCities            []string `toml:"onsiteCities"`
	AcceptRemote            bool     `toml:"acceptRemote"`
	AcceptHybrid            bool     `toml:"acceptHybrid"`
	AcceptOnsite            bool     `toml:"acceptOnsite"`
	ExcludeLocationKeywords []string `toml:"excludeLocationKeywords"`
}

type SalaryConfig struct {
	MinYearly     float64 `toml:"minYearly"`
	Currency      string  `toml:"currency"`
	RejectIfBelow *bool   `toml:"rejectIfBelow"`
}

type LanguageConfig struct {
	RejectIfRequired []string `toml:"rejectIfRequired"`
}

type Profile struct {
	Summary              string          `toml:"summary"`
	CVPath               string          `toml:"cvPath"`
	CVNamePrefix         string          `toml:"cvNamePrefix"`
	TargetTitles         []string        `toml:"targetTitles"`
	RequireTitleKeywords []string        `toml:"requireTitleKeywords"`
	ExcludeTitleKeywords []string        `toml:"excludeTitleKeywords"`
	ExcludeCompanies     []string        `toml:"excludeCompanies"`
	MustHave             []string        `toml:"mustHave"`
	NiceToHave           []string        `toml:"niceToHave"`
	Dealbreakers         []string        `toml:"dealbreakers"`
	Location             LocationConfig  `toml:"location"`
	Salary               *SalaryConfig   `toml:"salary"`
	Languages            *LanguageConfig `toml:"languages"`
	MaxPostingAgeDays    int             `toml:"maxPostingAgeDays"`
	AutoSkipBelow        *int            `toml:"autoSkipBelow"`
	ShortlistSize        int             `toml:"shortlistSize"`
}

func (p Profile) EffectiveAutoSkipBelow() int {
	if p.AutoSkipBelow == nil {
		return 35
	}
	return *p.AutoSkipBelow
}

func (p Profile) EffectiveShortlistSize() int {
	if p.ShortlistSize <= 0 {
		return 20
	}
	return p.ShortlistSize
}

func (p Profile) EffectiveCVPrefix() string {
	if v := strings.TrimSpace(os.Getenv("JOBHUNT_CV_PREFIX")); v != "" {
		return v
	}
	if v := strings.TrimSpace(p.CVNamePrefix); v != "" {
		return v
	}
	return "CV"
}

// EssayConfig configures an optional stronger model and career dossiers used for
// on-demand open-ended essay drafting (`jobhunt app prepare --essays` / "Draft essays").
// Any omitted provider/model/endpoint field falls back to the top-level LLMConfig.
type EssayConfig struct {
	Provider     string   `toml:"provider"`
	Harness      string   `toml:"harness"`
	Model        string   `toml:"model"`
	BaseURL      string   `toml:"baseUrl"`
	APIKeyEnv    string   `toml:"apiKeyEnv"`
	Command      []string `toml:"command"`
	MaxTokens    int      `toml:"maxTokens"`
	TimeoutMs    int      `toml:"timeoutMs"`
	DossierPaths []string `toml:"dossierPaths"`
}

type LLMConfig struct {
	Provider            string       `toml:"provider"` // harness | claude | agy | codex | anthropic | openai | command | agent
	Harness             string       `toml:"harness"`  // auto | claude | agy | codex (used when provider = "harness")
	Model               string       `toml:"model"`
	BaseURL             string       `toml:"baseUrl"`
	APIKeyEnv           string       `toml:"apiKeyEnv"`
	Command             []string     `toml:"command"`
	Concurrency         int          `toml:"concurrency"`
	MaxDescriptionChars int          `toml:"maxDescriptionChars"`
	TimeoutMs           int          `toml:"timeoutMs"`
	Essay               *EssayConfig `toml:"essay"`
}

// EffectiveEssayLLM resolves the LLMConfig and optional maxTokens for essay drafting,
// falling back to the top-level LLMConfig whenever [essay] fields are omitted.
func (c LLMConfig) EffectiveEssayLLM() (LLMConfig, int) {
	out := c
	out.Essay = nil
	if c.Essay == nil {
		return out, 0
	}
	e := c.Essay
	essayProv := strings.TrimSpace(e.Provider)
	topProv := strings.TrimSpace(c.Provider)
	if essayProv != "" && !strings.EqualFold(essayProv, topProv) {
		// Switching providers: do not carry over provider-specific defaults from top-level config.
		out.Provider = essayProv
		out.Harness = ""
		out.Model = ""
		out.BaseURL = ""
		out.APIKeyEnv = ""
		out.Command = nil
	} else if essayProv != "" {
		out.Provider = essayProv
	}
	if v := strings.TrimSpace(e.Harness); v != "" {
		out.Harness = v
	}
	if v := strings.TrimSpace(e.Model); v != "" {
		out.Model = v
	}
	if v := strings.TrimSpace(e.BaseURL); v != "" {
		out.BaseURL = v
	}
	if v := strings.TrimSpace(e.APIKeyEnv); v != "" {
		out.APIKeyEnv = v
	}
	if len(e.Command) > 0 {
		out.Command = append([]string(nil), e.Command...)
	}
	if e.TimeoutMs > 0 {
		out.TimeoutMs = e.TimeoutMs
	}
	return out, e.MaxTokens
}

// EffectiveEssayModelLabel returns the configured [essay] model (or provider if only provider is set),
// or "" when no [essay] override is configured.
func (c LLMConfig) EffectiveEssayModelLabel() string {
	if c.Essay == nil {
		return ""
	}
	if m := strings.TrimSpace(c.Essay.Model); m != "" {
		return m
	}
	if p := strings.TrimSpace(c.Essay.Provider); p != "" {
		return p
	}
	return ""
}

type InboxConfig struct {
	Provider         string            `toml:"provider"` // auto | jmap | imap
	AliasDomain      string            `toml:"aliasDomain"`
	AliasDomains     []string          `toml:"aliasDomains"`
	PlusAddress      string            `toml:"plusAddress"`
	PlusAddresses    []string          `toml:"plusAddresses"`
	Aliases          map[string]string `toml:"aliases"`
	Mailboxes        []string          `toml:"mailboxes"`
	JMAPSessionURL   string            `toml:"jmapSessionUrl"`
	AutoInterviewing bool              `toml:"autoInterviewing"`
	ArchiveHandled   bool              `toml:"archiveHandled"`
	ArchiveMailbox   string            `toml:"archiveMailbox"`
	StoreEmails      *bool             `toml:"storeEmails"`
	TriageMode       string            `toml:"triageMode"` // regex (default) | llm | agent
}

type SalaryTiers struct {
	High int `toml:"high"`
	Mid  int `toml:"mid"`
	NL   int `toml:"nl"`
}

// ApplicantProfile holds verified personal facts used by `jobhunt apply` to prefill forms.
// Stored in gitignored config/applicant-profile.toml.
type ApplicantProfile struct {
	FirstName                      string      `toml:"firstName"`
	LastName                       string      `toml:"lastName"`
	FullName                       string      `toml:"fullName"`
	LegalFullName                  string      `toml:"legalFullName"`
	Email                          string      `toml:"email"`
	EmailDomain                    string      `toml:"emailDomain"`
	EmailMode                      string      `toml:"emailMode"` // per-company | static
	Phone                          string      `toml:"phone"`
	City                           string      `toml:"city"`
	Country                        string      `toml:"country"`
	LocationDisplay                string      `toml:"locationDisplay"`
	Timezone                       string      `toml:"timezone"`
	MailingAddress                 string      `toml:"mailingAddress"`
	PassportCountry                string      `toml:"passportCountry"`
	CurrentCompany                 string      `toml:"currentCompany"`
	CVPath                         string      `toml:"cvPath"`
	PreferredLocations             []string    `toml:"preferredLocations"`
	EUCitizen                      bool        `toml:"euCitizen"`
	AuthorizedInNL                 bool        `toml:"authorizedInNL"`
	AuthorizedInEU                 bool        `toml:"authorizedInEU"`
	RequiresVisaSponsorship        bool        `toml:"requiresVisaSponsorship"`
	Over18                         bool        `toml:"over18"`
	InFullTimeEducation            bool        `toml:"inFullTimeEducation"`
	GitHub                         string      `toml:"github"`
	LinkedIn                       string      `toml:"linkedin"`
	Website                        string      `toml:"website"`
	YouTube                        string      `toml:"youtube"`
	NoticePeriod                   string      `toml:"noticePeriod"`
	EarliestStartDate              string      `toml:"earliestStartDate"`
	AvailableImmediately           bool        `toml:"availableImmediately"`
	WillingToRelocateAbroad        bool        `toml:"willingToRelocateAbroad"`
	YearsExperienceTotal           int         `toml:"yearsExperienceTotal"`
	YearsReactTypeScript           int         `toml:"yearsReactTypeScript"`
	YearsRubyOnRails               int         `toml:"yearsRubyOnRails"`
	YearsGo                        int         `toml:"yearsGo"`
	Languages                      []string    `toml:"languages"`
	EnglishProficiency             string      `toml:"englishProficiency"`
	UsesAIDaily                    bool        `toml:"usesAiDaily"`
	ComfortableLiveCodingWithoutAI bool        `toml:"comfortableLiveCodingWithoutAi"`
	ConsentToAIEvaluation          bool        `toml:"consentToAiEvaluation"`
	FintechInsurtechExperience     bool        `toml:"fintechInsurtechExperience"`
	UsedElevenLabs                 bool        `toml:"usedElevenLabs"`
	UsedElevenLabsNote             string      `toml:"usedElevenLabsNote"`
	SalaryFloorEurYear             int         `toml:"salaryFloorEurYear"`
	SalaryTierAnnualEur            SalaryTiers `toml:"salaryTierAnnualEur"`
	SalaryMonthlyGrossNlEur        int         `toml:"salaryMonthlyGrossNlEur"`
}

// NeedsConversion reports whether config/<name>.jsonc, from before the move to TOML,
// exists without a config/<name>.toml to replace it.
func NeedsConversion(paths Paths, name string) bool {
	return !exists(paths, name+".toml") && exists(paths, name+".jsonc")
}

func exists(paths Paths, file string) bool {
	_, err := os.Stat(filepath.Join(paths.ConfigDir, file))
	return !errors.Is(err, fs.ErrNotExist)
}

func LoadConfigFile[T any](paths Paths, name string) (T, error) {
	var zero T
	p := filepath.Join(paths.ConfigDir, name+".toml")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if NeedsConversion(paths, name) {
				return zero, fmt.Errorf("config/%s.jsonc is no longer read — convert it to config/%s.toml (see \"Upgrading from JSONC\" in the README)", name, name)
			}
			return zero, fmt.Errorf("missing config/%s.toml — run \"jobhunt init\" and edit it", name)
		}
		return zero, fmt.Errorf("read %s: %w", p, err)
	}
	var out T
	md, err := toml.Decode(string(raw), &out)
	if err != nil {
		return zero, fmt.Errorf("parse %s: %w", p, err)
	}
	// A top-level key below a [section] belongs to that section, so ignoring
	// unknown keys would silently drop settings that are merely misplaced.
	if unknown := md.Undecoded(); len(unknown) > 0 {
		keys := make([]string, len(unknown))
		for i, k := range unknown {
			keys[i] = k.String()
		}
		return zero, fmt.Errorf("parse %s: unknown settings: %s (check the spelling, and keep top-level settings above the first [section])", p, strings.Join(keys, ", "))
	}
	return out, nil
}

func LoadProfile(paths Paths) (Profile, error) {
	return LoadConfigFile[Profile](paths, "profile")
}

// LoadProfileOptional returns defaults when there is no profile, but still fails on a broken or unconverted one.
func LoadProfileOptional(paths Paths) (Profile, error) {
	return loadOptional[Profile](paths, "profile")
}

func loadOptional[T any](paths Paths, name string) (T, error) {
	if !exists(paths, name+".toml") && !NeedsConversion(paths, name) {
		var zero T
		return zero, nil
	}
	return LoadConfigFile[T](paths, name)
}

func LoadLLM(paths Paths) (LLMConfig, error) {
	return LoadConfigFile[LLMConfig](paths, "llm")
}

// LoadLLMOptional returns an empty LLMConfig when config/llm.toml does not exist,
// while still failing on malformed or unconverted config files.
func LoadLLMOptional(paths Paths) (LLMConfig, error) {
	return loadOptional[LLMConfig](paths, "llm")
}

func LoadInbox(paths Paths) (InboxConfig, error) {
	cfg, err := loadOptional[InboxConfig](paths, "inbox")
	if err != nil {
		return InboxConfig{}, err
	}
	// [aliases] accepts any key, so a setting placed below it has to be caught by name.
	t := reflect.TypeFor[InboxConfig]()
	for alias := range cfg.Aliases {
		for i := range t.NumField() {
			if key := t.Field(i).Tag.Get("toml"); strings.EqualFold(alias, key) {
				return InboxConfig{}, fmt.Errorf("config/inbox.toml: %s is inside [aliases]; move it above the first [section]", key)
			}
		}
	}
	return cfg, nil
}

func LoadApplicantProfile(paths Paths) (ApplicantProfile, error) {
	return LoadConfigFile[ApplicantProfile](paths, "applicant-profile")
}

// LoadApplicantProfileOptional returns an empty profile when applicant-profile.toml does not exist,
// while still failing on malformed or unconverted config files.
func LoadApplicantProfileOptional(paths Paths) (ApplicantProfile, error) {
	return loadOptional[ApplicantProfile](paths, "applicant-profile")
}

func SecretsPath() string {
	if p := os.Getenv("JOBHUNT_SECRETS"); p != "" {
		return p
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "jobhunt", "secrets.env")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "jobhunt", "secrets.env")
	}
	return filepath.Join(home, ".config", "jobhunt", "secrets.env")
}

var secretLineRE = regexp.MustCompile(`^\s*([A-Z0-9_]+)\s*=\s*(.*?)\s*$`)

// LoadSecrets reads KEY=VALUE pairs from ~/.config/jobhunt/secrets.env (or JOBHUNT_SECRETS).
func LoadSecrets() map[string]string {
	out := make(map[string]string)
	p := SecretsPath()
	info, err := os.Stat(p)
	if err != nil {
		return out
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		slog.Warn("secrets file is readable by other users", "path", p, "hint", fmt.Sprintf("chmod 600 %q", p))
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		m := secretLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		val := m[2]
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		out[m[1]] = val
	}
	return out
}

// Secret looks up a secret first in process environment variables, then in secrets.env.
func Secret(name string, secrets map[string]string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	if secrets != nil {
		return secrets[name]
	}
	return ""
}
