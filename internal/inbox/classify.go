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

	// nextDirect matches unambiguous, personal interview / scheduling outreach that
	// does not appear in generic automated application confirmations.
	nextDirect = []*regexp.Regexp{
		regexp.MustCompile(`https?://([a-z0-9-]+\.)?(calendly\.com|cal\.com|goodtime\.io|savvycal\.com|tidycal\.com)/[a-z0-9_.-]+`),
		regexp.MustCompile(`https?://([a-z0-9-]+\.)?ashbyhq\.com/scheduling/`),
		regexp.MustCompile(`(share|send|let us know|give us) (some |a few )?(times|your availability)`),
		regexp.MustCompile(`(pick|choose|select|book) a (time|slot|date)`),
		regexp.MustCompile(`interview (invitation|request|confirmation|scheduled)`),
		regexp.MustCompile(`(moving|move|advance|advancing|progress|progressing) (you|your application) (forward )?to (the )?(next|interview|screening|technical)`),
		// Dutch
		regexp.MustCompile(`uitnodig(en|ing) voor een (gesprek|interview|kennismaking)`),
		regexp.MustCompile(`graag een (kennismakings|sollicitatie)gesprek (inplannen|plannen)`),
	}

	// nextModerate matches interview phrasing that can also appear inside automated
	// confirmation templates describing the hiring pipeline ("if there's a fit, we'll invite you to interview / schedule a phone screen...").
	nextModerate = []*regexp.Regexp{
		regexp.MustCompile(`(invite|invitation) (you )?(to|for) (an? )?(interview|call|chat|technical|screening|intro|assessment)`),
		regexp.MustCompile(`(schedule|book|arrange|set up) (a |an )?(call|interview|chat|meeting|intro(ductory)? call|phone screen|screening|conversation)`),
		regexp.MustCompile(`would (love|like) to (talk|speak|chat|meet|connect|interview)`),
		regexp.MustCompile(`take[- ]home|technical (assessment|assignment|challenge|interview|screen)`),
		regexp.MustCompile(`phone screen|introductory call|hiring manager (call|interview|chat)`),
		// Dutch
		regexp.MustCompile(`uitnodig(en|ing)`),
		regexp.MustCompile(`(kennismakings|sollicitatie)gesprek`),
		regexp.MustCompile(`(inplannen|plannen) van een`),
	}

	nextWeak = []*regexp.Regexp{
		regexp.MustCompile(`next (step|round|stage)`),
		regexp.MustCompile(`volgende (stap|ronde)`),
	}

	// receivedAck matches explicit application receipt confirmations, ATS verification
	// codes, and automated post-application boilerplate.
	receivedAck = []*regexp.Regexp{
		regexp.MustCompile(`we('ve| have)? received your application`),
		regexp.MustCompile(`(received|receipt of) your application`),
		regexp.MustCompile(`your application .{0,100}(has been |was )?(received|submitted|confirmed)`),
		regexp.MustCompile(`your application (just |has )?landed`),
		regexp.MustCompile(`application (has been |was )?(received|submitted|confirmed)`),
		regexp.MustCompile(`application confirmation`),
		regexp.MustCompile(`successfully submitted your application`),
		regexp.MustCompile(`thank(s| you) for submitting (your )?application`),
		regexp.MustCompile(`confirm(ing)? (that )?we('ve| have)? received`),
		regexp.MustCompile(`security code .{0,80}(application|verify|paste|enter|field)`),
		regexp.MustCompile(`verification code .{0,80}(application|verify|paste|enter|email)`),
		regexp.MustCompile(`paste this code into the security code`),
		regexp.MustCompile(`(confirm|verify) your email( address)?`),
		regexp.MustCompile(`(candidate|application) experience survey`),
		regexp.MustCompile(`bedankt voor (je|jouw|uw) sollicitatie`),
		regexp.MustCompile(`(je|jouw|uw) sollicitatie (is )?(in goede orde )?ontvangen`),
		regexp.MustCompile(`we hebben (je|jouw|uw) sollicitatie (in )?(goede orde )?ontvangen`),
	}

	receivedThanks = []*regexp.Regexp{
		regexp.MustCompile(`thank(s| you)( so much| again| very much)? for (applying|your application|your interest|taking the time to apply)`),
		regexp.MustCompile(`we appreciate your interest`),
		regexp.MustCompile(`we are reviewing your application`),
		regexp.MustCompile(`our team (will|is) review(ing)? your (application|profile|resume|cv)`),
	}

	// conditionalNextRE catches boilerplate disclaimers in confirmation emails such as
	// "if your profile matches, we will schedule a call" or "our hiring process includes a phone screen".
	conditionalNextRE = regexp.MustCompile(`(if (your|there|we|our|it'?s)|should (your|there|we)|our (hiring|interview|recruitment|selection) process|what to expect|typically includes|high volume of applications|cannot respond to (every|all)|next step in our)`)

	// conditionalRejectPrefixRE catches conditional clauses immediately preceding a rejection phrase
	// inside confirmation emails (e.g. "if you are not selected, we'll keep your resume on file").
	conditionalRejectPrefixRE = regexp.MustCompile(`\b(even if|if|in case|should|whether|in the event( that)?|als|indien|mocht(en)?|wanneer)\b[^.!?;:,\n]{0,40}$`)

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

func firstNonConditionalHit(res []*regexp.Regexp, t string) string {
	for _, re := range res {
		for _, loc := range re.FindAllStringIndex(t, -1) {
			start, end := loc[0], loc[1]
			lookbackStart := max(0, start-55)
			if conditionalRejectPrefixRE.MatchString(t[lookbackStart:start]) {
				continue
			}
			m := t[start:end]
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
	strong := firstNonConditionalHit(rejectStrong, t)
	weak := firstHit(rejectWeak, t)
	nDirect := firstHit(nextDirect, t)
	nMod := firstHit(nextModerate, t)
	nWeak := firstHit(nextWeak, t)
	recAck := firstHit(receivedAck, t)
	recThanks := firstHit(receivedThanks, t)

	if strong != "" {
		conf := "high"
		if nDirect != "" {
			conf = "low"
		}
		return Classification{Label: LabelRejected, Confidence: conf, Evidence: strong}
	}
	if nDirect != "" {
		conf := "high"
		if weak != "" {
			conf = "low"
		}
		return Classification{Label: LabelNextStep, Confidence: conf, Evidence: nDirect}
	}
	// Explicit application confirmation / verification code beats boilerplate
	// mentions of hiring-process stages or "unfortunately high volume" disclaimers.
	if recAck != "" {
		return Classification{Label: LabelReceived, Confidence: "high", Evidence: recAck}
	}
	if nMod != "" {
		if recThanks != "" && conditionalNextRE.MatchString(t) {
			return Classification{Label: LabelReceived, Confidence: "high", Evidence: recThanks}
		}
		conf := "high"
		if weak != "" {
			conf = "low"
		}
		return Classification{Label: LabelNextStep, Confidence: conf, Evidence: nMod}
	}
	if weak != "" {
		if recThanks != "" && conditionalNextRE.MatchString(t) {
			return Classification{Label: LabelReceived, Confidence: "high", Evidence: recThanks}
		}
		return Classification{Label: LabelRejected, Confidence: "low", Evidence: weak}
	}
	if recThanks != "" {
		return Classification{Label: LabelReceived, Confidence: "high", Evidence: recThanks}
	}
	if nWeak != "" {
		return Classification{Label: LabelNextStep, Confidence: "low", Evidence: nWeak}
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
