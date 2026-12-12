package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

type Paths struct {
	Home      string
	ConfigDir string
	DataDir   string
	RawDir    string
	PromptDir string
	DBPath    string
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
	return Paths{
		Home:      home,
		ConfigDir: filepath.Join(home, "config"),
		DataDir:   dataDir,
		RawDir:    filepath.Join(dataDir, "raw"),
		PromptDir: filepath.Join(home, "prompts"),
		DBPath:    filepath.Join(dataDir, "jobhunt.db"),
	}
}

type LocationConfig struct {
	Cities                  []string `json:"cities"`
	OnsiteCities            []string `json:"onsiteCities,omitempty"`
	AcceptRemote            bool     `json:"acceptRemote"`
	AcceptHybrid            bool     `json:"acceptHybrid"`
	AcceptOnsite            bool     `json:"acceptOnsite"`
	ExcludeLocationKeywords []string `json:"excludeLocationKeywords,omitempty"`
}

type SalaryConfig struct {
	MinYearly     float64 `json:"minYearly,omitempty"`
	Currency      string  `json:"currency,omitempty"`
	RejectIfBelow *bool   `json:"rejectIfBelow,omitempty"`
}

type LanguageConfig struct {
	RejectIfRequired []string `json:"rejectIfRequired,omitempty"`
}

type Profile struct {
	Summary              string          `json:"summary"`
	CVPath               string          `json:"cvPath,omitempty"`
	CVNamePrefix         string          `json:"cvNamePrefix,omitempty"`
	TargetTitles         []string        `json:"targetTitles"`
	RequireTitleKeywords []string        `json:"requireTitleKeywords,omitempty"`
	ExcludeTitleKeywords []string        `json:"excludeTitleKeywords,omitempty"`
	ExcludeCompanies     []string        `json:"excludeCompanies,omitempty"`
	MustHave             []string        `json:"mustHave,omitempty"`
	NiceToHave           []string        `json:"niceToHave,omitempty"`
	Dealbreakers         []string        `json:"dealbreakers,omitempty"`
	Location             LocationConfig  `json:"location"`
	Salary               *SalaryConfig   `json:"salary,omitempty"`
	Languages            *LanguageConfig `json:"languages,omitempty"`
	MaxPostingAgeDays    int             `json:"maxPostingAgeDays,omitempty"`
	AutoSkipBelow        *int            `json:"autoSkipBelow,omitempty"`
	ShortlistSize        int             `json:"shortlistSize,omitempty"`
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

type LLMConfig struct {
	Provider            string   `json:"provider"` // anthropic | openai | command | agent
	Model               string   `json:"model,omitempty"`
	BaseURL             string   `json:"baseUrl,omitempty"`
	APIKeyEnv           string   `json:"apiKeyEnv,omitempty"`
	Command             []string `json:"command,omitempty"`
	Concurrency         int      `json:"concurrency,omitempty"`
	MaxDescriptionChars int      `json:"maxDescriptionChars,omitempty"`
	TimeoutMs           int      `json:"timeoutMs,omitempty"`
}

type InboxConfig struct {
	Provider         string            `json:"provider,omitempty"` // auto | jmap | imap
	AliasDomain      string            `json:"aliasDomain,omitempty"`
	AliasDomains     []string          `json:"aliasDomains,omitempty"`
	PlusAddress      string            `json:"plusAddress,omitempty"`
	PlusAddresses    []string          `json:"plusAddresses,omitempty"`
	Aliases          map[string]string `json:"aliases,omitempty"`
	Mailboxes        []string          `json:"mailboxes,omitempty"`
	JMAPSessionURL   string            `json:"jmapSessionUrl,omitempty"`
	AutoInterviewing bool              `json:"autoInterviewing,omitempty"`
	ArchiveHandled   bool              `json:"archiveHandled,omitempty"`
	ArchiveMailbox   string            `json:"archiveMailbox,omitempty"`
	StoreEmails      *bool             `json:"storeEmails,omitempty"`
}

type SalaryTiers struct {
	High int `json:"high,omitempty"`
	Mid  int `json:"mid,omitempty"`
	NL   int `json:"nl,omitempty"`
}

// ApplicantProfile holds verified personal facts used by `jobhunt apply` to prefill forms.
// Stored in gitignored config/applicant-profile.jsonc.
type ApplicantProfile struct {
	FirstName                      string      `json:"firstName"`
	LastName                       string      `json:"lastName"`
	FullName                       string      `json:"fullName"`
	LegalFullName                  string      `json:"legalFullName,omitempty"`
	Email                          string      `json:"email,omitempty"`
	EmailDomain                    string      `json:"emailDomain,omitempty"`
	EmailMode                      string      `json:"emailMode,omitempty"` // per-company | static
	Phone                          string      `json:"phone,omitempty"`
	City                           string      `json:"city,omitempty"`
	Country                        string      `json:"country,omitempty"`
	LocationDisplay                string      `json:"locationDisplay,omitempty"`
	Timezone                       string      `json:"timezone,omitempty"`
	MailingAddress                 string      `json:"mailingAddress,omitempty"`
	PassportCountry                string      `json:"passportCountry,omitempty"`
	CurrentCompany                 string      `json:"currentCompany,omitempty"`
	CVPath                         string      `json:"cvPath,omitempty"`
	PreferredLocations             []string    `json:"preferredLocations,omitempty"`
	EUCitizen                      bool        `json:"euCitizen,omitempty"`
	AuthorizedInNL                 bool        `json:"authorizedInNL,omitempty"`
	AuthorizedInEU                 bool        `json:"authorizedInEU,omitempty"`
	RequiresVisaSponsorship        bool        `json:"requiresVisaSponsorship,omitempty"`
	Over18                         bool        `json:"over18,omitempty"`
	InFullTimeEducation            bool        `json:"inFullTimeEducation,omitempty"`
	GitHub                         string      `json:"github,omitempty"`
	LinkedIn                       string      `json:"linkedin,omitempty"`
	Website                        string      `json:"website,omitempty"`
	YouTube                        string      `json:"youtube,omitempty"`
	NoticePeriod                   string      `json:"noticePeriod,omitempty"`
	EarliestStartDate              string      `json:"earliestStartDate,omitempty"`
	AvailableImmediately           bool        `json:"availableImmediately,omitempty"`
	WillingToRelocateAbroad        bool        `json:"willingToRelocateAbroad,omitempty"`
	YearsExperienceTotal           int         `json:"yearsExperienceTotal,omitempty"`
	YearsReactTypeScript           int         `json:"yearsReactTypeScript,omitempty"`
	YearsRubyOnRails               int         `json:"yearsRubyOnRails,omitempty"`
	YearsGo                        int         `json:"yearsGo,omitempty"`
	Languages                      []string    `json:"languages,omitempty"`
	EnglishProficiency             string      `json:"englishProficiency,omitempty"`
	UsesAIDaily                    bool        `json:"usesAiDaily,omitempty"`
	ComfortableLiveCodingWithoutAI bool        `json:"comfortableLiveCodingWithoutAi,omitempty"`
	ConsentToAIEvaluation          bool        `json:"consentToAiEvaluation,omitempty"`
	FintechInsurtechExperience     bool        `json:"fintechInsurtechExperience,omitempty"`
	UsedElevenLabs                 bool        `json:"usedElevenLabs,omitempty"`
	SalaryFloorEurYear             int         `json:"salaryFloorEurYear,omitempty"`
	SalaryTierAnnualEur            SalaryTiers `json:"salaryTierAnnualEur,omitempty"`
	SalaryMonthlyGrossNlEur        int         `json:"salaryMonthlyGrossNlEur,omitempty"`
}

var trailingCommaRE = regexp.MustCompile(`,(\s*[}\]])`)

// StripJSONC strips // line comments, /* block comments */, and trailing commas while preserving strings.
func StripJSONC(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	inStr := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		var next byte
		if i+1 < len(input) {
			next = input[i+1]
		}
		if inStr {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(input) {
				b.WriteByte(next)
				i++
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			b.WriteByte(c)
			continue
		}
		if c == '/' && next == '/' {
			for i < len(input) && input[i] != '\n' {
				i++
			}
			if i < len(input) && input[i] == '\n' {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && next == '*' {
			i += 2
			for i+1 < len(input) && !(input[i] == '*' && input[i+1] == '/') {
				i++
			}
			i++ // skip '/'
			continue
		}
		b.WriteByte(c)
	}
	// Strip trailing commas outside strings safely by rebuilding with awareness of string literals.
	return stripTrailingCommasOutsideStrings(b.String())
}

func stripTrailingCommasOutsideStrings(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			b.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		b.WriteByte(c)
	}
	_ = trailingCommaRE
	return b.String()
}

func ParseJSONC(data []byte, dst any) error {
	clean := StripJSONC(string(data))
	return json.Unmarshal([]byte(clean), dst)
}

func LoadConfigFile[T any](paths Paths, name string) (T, error) {
	var zero T
	p := filepath.Join(paths.ConfigDir, name+".jsonc")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return zero, fmt.Errorf("missing config/%s.jsonc — run \"jobhunt init\" and edit it", name)
		}
		return zero, fmt.Errorf("read %s: %w", p, err)
	}
	var out T
	if err := ParseJSONC(raw, &out); err != nil {
		return zero, fmt.Errorf("parse %s: %w", p, err)
	}
	return out, nil
}

func LoadProfile(paths Paths) (Profile, error) {
	return LoadConfigFile[Profile](paths, "profile")
}

func LoadProfileOptional(paths Paths) Profile {
	p, err := LoadProfile(paths)
	if err != nil {
		return Profile{}
	}
	return p
}

func LoadLLM(paths Paths) (LLMConfig, error) {
	return LoadConfigFile[LLMConfig](paths, "llm")
}

func LoadInbox(paths Paths) (InboxConfig, error) {
	p := filepath.Join(paths.ConfigDir, "inbox.jsonc")
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return InboxConfig{}, nil
	}
	return LoadConfigFile[InboxConfig](paths, "inbox")
}

func LoadApplicantProfile(paths Paths) (ApplicantProfile, error) {
	return LoadConfigFile[ApplicantProfile](paths, "applicant-profile")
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
