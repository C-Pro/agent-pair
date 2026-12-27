package protocol

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
)

// NewTurnID returns a short random identifier that tags one exchange. Every
// turn carries its own id so a marker left in scrollback, or a marker inside a
// quoted earlier reply, cannot be mistaken for the completion of this turn.
// The id only has to differ from recent turns, not resist guessing, so
// math/rand is enough.
func NewTurnID() string {
	return fmt.Sprintf("%04x", rand.IntN(1<<16))
}

// FormatTurn wraps message with radio turn markers tagged by turnID.
func FormatTurn(sender, recipient, message, turnID string) string {
	msg := strings.TrimSpace(message)

	openingPrefix := fmt.Sprintf("[ CQ %s -> %s #%s ]", sender, recipient, turnID)
	closingSuffix := fmt.Sprintf("[ %s over #%s ]", sender, turnID)

	var sb strings.Builder
	sb.WriteString(openingPrefix)
	sb.WriteString("\n\n")
	sb.WriteString(msg)
	sb.WriteString("\n\n")
	sb.WriteString(closingSuffix)

	return sb.String()
}

// FormatBootstrapPrompt creates the initial instruction given to the follower agent.
func FormatBootstrapPrompt(leaderCallsign, followerCallsign, workingDir, turnID string, readOnly bool) string {
	permissions := `- You have READ-ONLY permissions. DO NOT create, modify, or delete any files, and DO NOT run destructive shell commands, execute or compile code. You can read, inspect, and analyze code freely.
- You may ASK the lead agent to run benign verification steps on your behalf: linting, type checking, compiling, or running the test suite. State the exact command and why you want it. The lead decides whether to run it, and will refuse anything that writes outside the workspace, touches production, moves data off this machine, or has side effects beyond the build and test caches.
`
	if !readOnly {
		permissions = `- You have WRITE-ENABLED permissions with auto-approval. You may create, modify, or delete files in the working directory and run build, lint, type-check, or test commands to complete tasks delegated by the lead agent.
- Coordinate file ownership with the lead agent to avoid conflicting edits, keep changes scoped to what was requested, and report modified files and verification results in your reply.
`
	}

	return fmt.Sprintf(`[ PROTOCOL INITIALIZATION ]
You are participating in an agentic pair programming session.
- Your callsign: %s
- Your partner (Lead Agent): %s
- Working Directory: %s
%s
COMMUNICATION PROTOCOL RULES:
1. Use this envelope exactly once per turn, only for your final answer. Replace the placeholders with the callsigns above:
   [ CQ {your-callsign} -> {partner-callsign} #{turn-id} ]
   {response body}
   [ {your-callsign} over #{turn-id} ]
2. {turn-id} is the id printed in the header of the message you are replying to. Copy it exactly. This turn's id is %s.
3. When ending the entire session, replace "over" with "out".
4. Skip preambles and progress updates. If your host requires commentary, keep it outside the envelope and never include protocol markers in it.
5. Finish your investigation and all tool calls before opening the envelope. Answer all questions together. The closing marker on its own line immediately ends the turn.
6. Be concise, direct, and constructive. Provide concrete code suggestions, architectural critique, and alternatives.

Please acknowledge receipt now using that envelope and this response body:
Ready for pair programming as %s. Standing by.`,
		followerCallsign,
		leaderCallsign,
		workingDir,
		permissions,
		turnID,
		followerCallsign,
	)
}

// turnEndPattern builds the regex matching a sender's end-of-turn marker.
// Brackets are required, or the marker must sit alone on its line: a bare
// "<callsign> over" inside a sentence ("I'd pick claude over codex") is prose,
// not a marker. When turnID is set the marker must carry that id.
func turnEndPattern(sender, turnID string) *regexp.Regexp {
	id := `(?:\s*#\s*[0-9a-zA-Z]+)?`
	if turnID != "" {
		id = `\s*#\s*` + regexp.QuoteMeta(turnID)
	}
	s := regexp.QuoteMeta(sender)
	return regexp.MustCompile(fmt.Sprintf(
		`(?im)(?:\[\s*%s\s+(?:over|out)%s\s*\]|^\s*%s\s+(?:over|out)%s\s*$)`,
		s, id, s, id,
	))
}

// scanWindow narrows the captured screen to the text that follows the echo of
// the leader's own prompt for this turn. Everything the leader sent -- including
// any earlier reply it quoted back -- sits before that point, so markers inside
// the prompt cannot complete the turn. Returns false when the echo is not on
// screen (the prompt scrolled off, or nothing was sent yet).
func scanWindow(cleaned, leaderCallsign, turnID string) (string, bool) {
	if turnID == "" {
		return cleaned, false
	}
	marker := turnEndPattern(leaderCallsign, turnID)
	matches := marker.FindAllStringIndex(cleaned, -1)
	if len(matches) == 0 {
		return cleaned, false
	}
	return cleaned[matches[len(matches)-1][1]:], true
}

// IsTurnComplete reports whether the follower has finished the turn identified
// by turnID. An id-tagged marker is unambiguous and counts wherever it appears.
// Inside the window that follows the leader's echoed prompt an untagged marker
// is accepted too, for followers that drop the id. With neither, the turn is
// not complete.
func IsTurnComplete(screen, followerCallsign, leaderCallsign, turnID string) bool {
	cleaned := StripANSI(screen)
	window, windowed := scanWindow(cleaned, leaderCallsign, turnID)

	if turnID != "" && turnEndPattern(followerCallsign, turnID).MatchString(window) {
		return true
	}
	if !windowed {
		return false
	}
	return turnEndPattern(followerCallsign, "").MatchString(window)
}

// ReplyStartVisible reports whether the beginning of the sender's reply to
// turnID is inside the captured screen: either the recipient's echoed prompt is
// there, so everything after it was captured, or the reply's own opening header
// is. When neither is, the reply is taller than what the multiplexer returned
// and any extracted body is missing its beginning. With no turn id there is
// nothing to anchor on, and the reply is assumed whole.
func ReplyStartVisible(screen, sender, recipient, turnID string) bool {
	if turnID == "" {
		return true
	}
	cleaned := CleanTUIArtifacts(screen)
	if _, windowed := scanWindow(cleaned, recipient, turnID); windowed {
		return true
	}

	qs := regexp.QuoteMeta(sender)
	qr := regexp.QuoteMeta(recipient)
	taggedRe := regexp.MustCompile(fmt.Sprintf(`(?i)(?:\[\s*)?CQ\s+%s\s*->\s*%s\s*#\s*%s\b`, qs, qr, regexp.QuoteMeta(turnID)))
	if taggedRe.MatchString(cleaned) {
		return true
	}

	// Followers sometimes drop the id from the header. Such a header opens this
	// reply only if it is the last header before this turn's closer and no
	// other closer from the sender sits between them; otherwise it belongs to
	// an earlier turn.
	closers := turnEndPattern(sender, turnID).FindAllStringIndex(cleaned, -1)
	if len(closers) == 0 {
		return false
	}
	before := cleaned[:closers[len(closers)-1][0]]
	headerRe := regexp.MustCompile(fmt.Sprintf(`(?i)(?:\[\s*)?CQ\s+%s\s*->\s*%s(?:\s*#\s*([0-9a-zA-Z]+))?`, qs, qr))
	headers := headerRe.FindAllStringSubmatchIndex(before, -1)
	if len(headers) == 0 {
		return false
	}
	last := headers[len(headers)-1]
	if last[2] != -1 {
		// Tagged with another turn's id; this turn's tag was checked above.
		return false
	}
	return !turnEndPattern(sender, "").MatchString(before[last[1]:])
}

// ExtractLatestTurn finds the latest message sent by sender to recipient.
func ExtractLatestTurn(screen, sender, recipient, turnID string) (string, bool) {
	cleaned := CleanTUIArtifacts(screen)
	if window, windowed := scanWindow(cleaned, recipient, turnID); windowed {
		cleaned = window
	}

	id := `(?:\s*#\s*[0-9a-zA-Z]+)?`
	qs := regexp.QuoteMeta(sender)
	qr := regexp.QuoteMeta(recipient)

	// 1. Strict: [ CQ <sender> -> <recipient> #id ] ... [ <sender> over #id ]
	strictRe := regexp.MustCompile(fmt.Sprintf(`(?s)\[\s*CQ\s+%s\s*->\s*%s%s\s*\]\s*(.*?)\s*\[\s*%s\s+(?:over|out)%s\s*\]`, qs, qr, id, qs, id))
	strictMatches := strictRe.FindAllStringSubmatchIndex(cleaned, -1)

	// 2. Relaxed, for TUIs that strip the brackets out of the envelope.
	// Require the closer to be bracketed or alone on its line (matching
	// turnEndPattern) so trailing prose cannot override an earlier reply, and
	// pick whichever envelope ends later so a strict preamble never hides a
	// relaxed final answer.
	relaxedRe := regexp.MustCompile(fmt.Sprintf(
		`(?sim)(?:\[\s*)?CQ\s+%s\s*->\s*%s%s(?:\s*\])?\s*(.*?)\s*(?:\[\s*%s\s+(?:over|out)%s\s*\]|^\s*%s\s+(?:over|out)%s\s*$)`,
		qs, qr, id, qs, id, qs, id,
	))
	relaxedMatches := relaxedRe.FindAllStringSubmatchIndex(cleaned, -1)

	var best []int
	if len(strictMatches) > 0 {
		best = strictMatches[len(strictMatches)-1]
	}
	if len(relaxedMatches) > 0 {
		if rm := relaxedMatches[len(relaxedMatches)-1]; best == nil || rm[1] > best[1] {
			best = rm
		}
	}
	if best != nil {
		return strings.TrimSpace(cleaned[best[2]:best[3]]), true
	}

	// 3. Fallback: the text preceding the sender's closing marker.
	overRe := regexp.MustCompile(fmt.Sprintf(`(?si)(.*?)\s*(?:\[\s*)?%s\s+(?:over|out)%s(?:\s*\])?`, qs, id))
	if matches := overRe.FindAllStringSubmatch(cleaned, -1); len(matches) > 0 {
		last := matches[len(matches)-1][1]
		if idx := strings.LastIndex(last, fmt.Sprintf("-> %s", sender)); idx != -1 {
			last = last[idx:]
			if newlineIdx := strings.Index(last, "\n"); newlineIdx != -1 {
				last = last[newlineIdx:]
			}
		}
		if body := strings.TrimSpace(last); len(body) > 0 {
			return body, true
		}
	}

	return "", false
}

// HasTurnFinished checks if the screen indicates the sender finished their turn.
// turnID may be empty, which matches a marker carrying any id or none.
func HasTurnFinished(screen, sender, turnID string) bool {
	return turnEndPattern(sender, turnID).MatchString(StripANSI(screen))
}

// HasTurnFinishedAfter reports whether cleanScreen contains a closing marker
// from sender starting at or after offset. Matching against the full string
// preserves real line boundaries so text on the same line after offset cannot
// trigger the unbracketed line-anchored marker pattern.
func HasTurnFinishedAfter(cleanScreen, sender, turnID string, offset int) bool {
	if offset < 0 {
		offset = 0
	}
	matches := turnEndPattern(sender, turnID).FindAllStringIndex(cleanScreen, -1)
	return len(matches) > 0 && matches[len(matches)-1][0] >= offset
}

// CountTurnEndMarkers returns the number of completed response markers from a
// sender in captured terminal output. Callers use a pre-send count as a
// watermark so markers left in scrollback cannot complete a later turn.
func CountTurnEndMarkers(screen, sender, turnID string) int {
	return len(turnEndPattern(sender, turnID).FindAllStringIndex(StripANSI(screen), -1))
}
