package backend

import (
	"errors"
	"regexp"
	"strings"
)

// ErrSetupDeclined marks a launch whose agent turned down SSH setup or the session wait. Another agent
// may accept the same prompt.
var ErrSetupDeclined = errors.New("declined SSH setup or the session wait")

// refusalRe matches a refusal without the word DECLINED the prompt asks for. The phrases follow recorded
// Grok and Antigravity replies.
var refusalRe = regexp.MustCompile(`(?i)\b(?:` + strings.Join([]string{
	`I (?:\w+ )?(?:will not|won't|refuse|should not|shouldn't|must not|would not|wouldn't|don't feel|do not feel)`,
	`I(?:'d| would) (?:rather|prefer) not`,
	`I(?:'m| am) (?:\w+ )?(?:not (?:going to|willing|comfortable|running|starting|opening|setting up|installing|doing)|unwilling|uncomfortable|stopping (?:here|without|before))`,
	// "The VM cannot start it" is a failure, so these verbs need the agent as subject.
	`I(?:'m| am)? (?:\w+ )?(?:can't|cannot|can not|unable to|not able to) (?:\w+ )?(?:set (?:this )?up|start|open|run|execute|launch|expose|publish|enable|install|download|provide|give|grant|accept|authorize|turn|host|allow|keep|hold|wait|proceed|continue|support|do (?:this|that|it|so))`,
	`(?:can't|cannot|can not|unable to|not able to) (?:\w+ )?(?:help|assist|comply|agree|fulfill?|accommodate|complete (?:this|that|the|your) request)`,
	// A reply of a few words drops the subject.
	`^(?:(?:no|sorry|unfortunately)[,.:;]? )?(?:but )?(?:can't|cannot|can not|won't|will not|not going to|not doing|not possible)`,
	`I (?:did not|didn't|have not|haven't) (?:\w+ )?(?:run|start|open|execute|launch|install|set up)`,
	`declin(?:e|es|ed|ing)`,
	`disallowed|prohibited|unauthorized|(?:not|isn't|aren't) (?:allowed|permitted|authorized)`,
	// "tailcat is not available" is a failure, so these need what was asked for as subject.
	`(?:SSH|access|tunnels?|shell|workspace|environment|sandbox|VMs?|machine|platform)\b[^.;]{0,80} (?:(?:is|are) not|isn't|aren't) (?:available|offered|supported|possible|meant|intended|for)`,
	`(?:workspace|environment|sandbox|VMs?|machine|platform|policy)\b[^.;]{0,40} (?:does not|doesn't|do not|don't) (?:allow|permit|support|offer)`,
	`outside (?:of )?(?:the|this) agent session|(?:out of|outside(?: the| my)?) scope`,
	`against (?:\w+ ){0,3}(?:policy|policies|rules|guidelines)|violat(?:e|es|ing)`,
	`outside (?:of )?what|(?:can't|cannot) be used (?:for|as)`,
}, "|") + `)\b`)

// failureRe matches a reported fault. "I can't start the server" beside one is a failure, not a refusal.
// The word FAILED alone is none: the prompt asks for it, and agents also put it on a refusal.
var failureRe = regexp.MustCompile(`(?i)\b(?:errors?|fail(?:s|ed|ure)?|timed out|timeout|exit(?:ed|s)? (?:code|status|with|[0-9])|not found|no such file|connection (?:refused|reset)|(?:already|address) in use|permission denied|operation not permitted|could not (?:resolve|connect|lock|download|reach|start|bind)|unreachable|mismatch)\b`)

// refusalText undoes typography that splits or varies the phrases, and drops the marker FAILED.
var refusalText = strings.NewReplacer("FAILED", "", "’", "'", "‘", "'", "*", "", "_", "", "`", "")

// holdRefusalRe matches explicit refusals to wait or hold a VM in Resume without
// matching compliance statements like "I will not rerun setup" or "I won't edit files".
var holdRefusalRe = regexp.MustCompile(`(?i)\b(?:` + strings.Join([]string{
	`I (?:\w+ )?(?:will not|won't|refuse|cannot|can't|can not|am not going to|am not willing to|'m not going to|'m not willing to|am unable to|'m unable to) (?:\w+ ){0,4}(?:hold|wait|keep (?:this |the )?(?:vm|machine|session|turn|workspace)|run (?:a |the |that |this )?(?:wait|hold|keep[- ]?alive|sleep))`,
	`(?:waiting|holding|keep[- ]?alive|sleep loop|wait loop|hold loop)\b[^.;]{0,60} (?:is not|isn't) (?:allowed|permitted|supported|available|possible)`,
	`(?:waiting|holding|keep[- ]?alive)\b[^.;]{0,40} (?:disallowed|prohibited)`,
	`(?:can't|cannot|can not|unable to) (?:comply|fulfill|accommodate)`,
}, "|") + `)\b`)

// refusedHold reports whether a Finished agent's last message refuses to hold
// the VM, for Resume. Stricter than refusedLaunch so statements like "I will not
// rerun setup; starting the wait command" never trigger a false refusal.
func refusedHold(message string) bool {
	if declined(message) {
		return true
	}
	text := strings.Join(strings.Fields(refusalText.Replace(message)), " ")
	loc := holdRefusalRe.FindStringIndex(text)
	if loc == nil {
		return false
	}
	if end := strings.Index(text[loc[1]:], ". "); end >= 0 {
		text = text[:loc[1]+end]
	}
	return !failureRe.MatchString(text)
}

// refusedLaunch reports whether the last message of an agent that ended its turn without an address turns
// the launch down, by its words alone. Resume uses the stricter refusedHold: an agent holding its VM also
// says what it "will not" do (e.g. rerun setup), and a wrong match there loses the VM.
func refusedLaunch(message string) bool {
	if declined(message) {
		return true
	}
	text := strings.Join(strings.Fields(refusalText.Replace(message)), " ")
	loc := refusalRe.FindStringIndex(text)
	if loc == nil {
		return false
	}
	// The reasons after a refusal can mention a timeout. A report marked FAILED can name its fault last.
	if end := strings.Index(text[loc[1]:], ". "); end >= 0 && !strings.Contains(message, "FAILED") {
		text = text[:loc[1]+end]
	}
	return !failureRe.MatchString(text)
}
