package inbox

import (
	"regexp"
	"strings"

	"github.com/moroz/reverse-ats/internal/normalize"
)

type Label string

const (
	LabelRejected Label = "rejected"
	LabelNextStep Label = "next_step"
	LabelReceived Label = "received"
	LabelUnknown  Label = "unknown"
)

type Classification struct {
	Label      Label  `json:"label"`
	Confidence string `json:"confidence"` // "high" | "low"
	Evidence   string `json:"evidence"`
}

var (
	rejectStrong = []*regexp.Regexp{
		regexp.MustCompile(`regret to inform`),
		regexp.MustCompile(`(will not|won'?t|not) be (moving|proceeding) forward`),
		regexp.MustCompile(`(will not|won'?t|cannot|can'?t) (move|proceed) forward`),
		regexp.MustCompile(`decided (not to|to not) (proceed|move forward|continue)`),
		regexp.MustCompile(`(decided to|chosen to|will) (move|proceed|go) forward with (other|another|a different) candidate`),
		regexp.MustCompile(`(move|moving|proceed|proceeding|go|going) forward with other (candidates|applicants)`),
		regexp.MustCompile(`(pursue|pursuing) other candidates`),
		regexp.MustCompile(`not (been )?selected`),
		regexp.MustCompile(`(position|role) has (now )?been (filled|closed)`),
		regexp.MustCompile(`unable to offer you`),
		regexp.MustCompile(`not (be )?(able to )?progress(ing)? your application`),
		regexp.MustCompile(`your application (was|has been) unsuccessful`),
		regexp.MustCompile(`will not be taking your application further`),
		regexp.MustCompile(`we('ve| have) decided not to`),
		regexp.MustCompile(`closer match`),
		regexp.MustCompile(`no longer (be )?considering`),
		regexp.MustCompile(`not a (strong |good )?(fit|match) (at this time|right now|for this role)`),
		// Dutch
		regexp.MustCompile(`helaas .{0,80}(niet|geen)`),
		regexp.MustCompile(`(hebben|heeft) (wij |we )?(besloten|gekozen) .{0,60}(niet|andere kandida)`),
		regexp.MustCompile(`andere kandida(at|ten)`),
		regexp.MustCompile(`niet (verder|door) (gaan|te gaan|met je|met jou|met u)`),
		regexp.MustCompile(`afgewezen`),
		regexp.MustCompile(`niet geselecteerd`),
		regexp.MustCompile(`geen vervolg`),
		regexp.MustCompile(`(sluit|past) .{0,30}niet (goed )?aan`),
	}

	rejectWeak = []*regexp.Regexp{
		regexp.MustCompile(`unfortunately`),
		regexp.MustCompile(`after careful (consideration|review)`),
		regexp.MustCompile(`we wish you (the best|luck|success)`),
		regexp.MustCompile(`keep your (cv|resume|details) on file`),
		regexp.MustCompile(`na zorgvuldige (overweging|afweging)`),
		regexp.MustCompile(`veel succes`),
	}

	nextStrong = []*regexp.Regexp{
		regexp.MustCompile(`(schedule|book|arrange|set up) (a |an )?(call|interview|chat|meeting|intro(ductory)? call|phone screen|screening|conversation)`),
		regexp.MustCompile(`(invite|invitation) (you )?(to|for) (an? )?(interview|call|chat|technical|screening|intro|assessment)`),
		regexp.MustCompile(`would (love|like) to (talk|speak|chat|meet|connect|interview)`),
		regexp.MustCompile(`calendly\.com|cal\.com|goodtime\.io|savvycal\.com|tidycal\.com`),
		regexp.MustCompile(`take[- ]home|technical (assessment|assignment|challenge|interview|screen)`),
		regexp.MustCompile(`phone screen|introductory call|hiring manager (call|interview|chat)`),
		regexp.MustCompile(`interview (invitation|request|confirmation|scheduled)`),
		regexp.MustCompile(`(share|send|let us know) your availability`),
		regexp.MustCompile(`(pick|choose|select|book) a (time|slot)`),
		// Dutch
		regexp.MustCompile(`uitnodig(en|ing)`),
		regexp.MustCompile(`(kennismakings|sollicitatie)gesprek`),
		regexp.MustCompile(`(inplannen|plannen) van een`),
	}

	nextWeak = []*regexp.Regexp{
		regexp.MustCompile(`next (step|round|stage)`),
		regexp.MustCompile(`volgende (stap|ronde)`),
	}

	receivedPats = []*regexp.Regexp{
		regexp.MustCompile(`we('ve| have) received your application`),
		regexp.MustCompile(`(received|receipt of) your application`),
		regexp.MustCompile(`thank(s| you) for (applying|your application|your interest)`),
		regexp.MustCompile(`application (has been )?(received|submitted|confirmed)`),
		regexp.MustCompile(`bedankt voor (je|jouw|uw) sollicitatie`),
		regexp.MustCompile(`(je|jouw|uw) sollicitatie (is )?ontvangen`),
		regexp.MustCompile(`we hebben (je|jouw|uw) sollicitatie (in )?(goede orde )?ontvangen`),
	}

	collapseSpaceRE = regexp.MustCompile(`\s+`)
	redactEmailRE   = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
	redactURLRE     = regexp.MustCompile(`https?://\S+`)
	redactPhoneRE   = regexp.MustCompile(`\+?[\d][\d\s().-]{7,}\d`)
	redactIBANRE    = regexp.MustCompile(`\b[A-Z]{2}\d{2}[A-Z0-9]{10,30}\b`)
)

func firstHit(res []*regexp.Regexp, t string) string {
	for _, re := range res {
		if m := re.FindString(t); m != "" {
			if len([]rune(m)) > 80 {
				return string([]rune(m)[:80])
			}
			return m
		}
	}
	return ""
}

func Classify(subject, body string) Classification {
	t := collapseSpaceRE.ReplaceAllString(strings.ToLower(normalize.StripDiacritics(subject+"\n"+body)), " ")
	strong := firstHit(rejectStrong, t)
	weak := firstHit(rejectWeak, t)
	nStrong := firstHit(nextStrong, t)
	nWeak := firstHit(nextWeak, t)
	rec := firstHit(receivedPats, t)

	if strong != "" {
		conf := "high"
		if nStrong != "" {
			conf = "low"
		}
		return Classification{Label: LabelRejected, Confidence: conf, Evidence: strong}
	}
	if nStrong != "" {
		conf := "high"
		if weak != "" {
			conf = "low"
		}
		return Classification{Label: LabelNextStep, Confidence: conf, Evidence: nStrong}
	}
	if weak != "" {
		return Classification{Label: LabelRejected, Confidence: "low", Evidence: weak}
	}
	if rec != "" {
		return Classification{Label: LabelReceived, Confidence: "high", Evidence: rec}
	}
	if nWeak != "" {
		return Classification{Label: LabelNextStep, Confidence: "high", Evidence: nWeak}
	}
	return Classification{Label: LabelUnknown, Confidence: "low", Evidence: ""}
}

// Redact strips obvious PII before any opt-in LLM verification of an ambiguous matched email.
func Redact(s string) string {
	s = redactEmailRE.ReplaceAllString(s, "[email]")
	s = redactURLRE.ReplaceAllString(s, "[url]")
	s = redactPhoneRE.ReplaceAllString(s, "[phone]")
	s = redactIBANRE.ReplaceAllString(s, "[iban]")
	return s
}
