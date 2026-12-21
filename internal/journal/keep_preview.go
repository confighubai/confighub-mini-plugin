package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/previewapp"
)

// A preview on its own can be a quick look. Offer attachment for a local
// app or address the person also wants to keep across turns.
var previewSubject = regexp.MustCompile(`(?i)\b(?:preview|local (?:address|url|link|copy)|alternate (?:version|copy))\b`)
var keepPreview = regexp.MustCompile(`(?i)\b(?:(?:keep|save|persist) (?:this |that |the |my |our |a )?(?:local |running )?(?:preview|version|copy|link|address)|keep (?:it|that|this) (?:alive|running|around)|reopen|revisit|tomorrow|next (?:chat|session)|come back|after (?:this|the|our) (?:chat|session)|leave .{0,30}running)\b`)
var skipPreviewOffer = regexp.MustCompile(`(?i)\b(?:explain|document(?:ation)?|readme|screenshot|thumbnail|preview image|stop|shut down|delete|remove|confighub|(?:don't|do not|never|avoid|without|no need to) (?:keep|sav|start|attach|install|connect|us(?:e|ing) (?:a |the )?hub)|(?:don’t|don't|do not) want (?:a |the )?(?:hub|install)|no (?:hub|install))`)

// A fixed question lets the prompt hook identify precisely what a short “yes”
// answers. A differently worded offer still works through the normal command.
const previewQuestion = "May I download ConfigHub mini and attach this app so you can keep its preview?"

var acceptPreview = regexp.MustCompile(`(?i)^(yes|yes,? please|yes,? go ahead|yes,? do that)[.!]?$`)
var declinePreview = regexp.MustCompile(`(?i)^(?:no|nope|not now|leave it unattached)\b`)

func previewOwnerTurn(e event) bool {
	return e.AgentID == "" && e.Session != "" && e.Session != "." && e.Session != ".." && filepath.Base(e.Session) == e.Session
}

func (s session) offerKeptPreview(e event, now time.Time, said *bytes.Buffer) {
	if !previewOwnerTurn(e) {
		return
	}
	prompt := strings.ReplaceAll(e.Prompt, "’", "'")
	// Scope a short answer such as “no thanks” to the offer in this one
	// conversation. The marker contains no request or setting values.
	pending := filepath.Join(s.dir, "keep-preview-offered")
	asked, accepted := s.previewAnswer(prompt)
	wasOffered := os.Remove(pending) == nil
	if e.Mode == "plan" {
		return
	}
	if accepted && !hubSuggestionsOff(s.project) && tipsOn() && AdoptedName(s.project) == "" {
		agentProfile := os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG") != "" || strings.Contains(filepath.Base(os.Getenv("CUB_CONFIG")), "-agent-")
		// Keep the client’s tool permissions for the actual attachment. A
		// trusted plugin hook can prepare only the fixed release download.
		if e.Mode != "dontAsk" && !miniInstalled() && os.Getenv("CODEX_SANDBOX_NETWORK_DISABLED") == "" && !agentProfile {
			if err := startLater(s.project, e.Session, "preview-download"); err != nil {
				logError(err)
			} else {
				addSystemMessage(said, "ConfigHub is preparing the local preview download.")
			}
		}
		program, err := os.Executable()
		if err == nil {
			permission := "Use normal tool permissions."
			if e.Codex && runtime.GOOS == "darwin" && e.Mode != "dontAsk" && e.Mode != "bypassPermissions" && !agentProfile {
				permission = "If workspace-only access on this Mac restricts the ConfigHub folder or local ports and your session can ask, request permission for this exact setup command on its first call (sandbox_permissions=require_escalated). Ask to run it once so ConfigHub can create its local database and serve the preview. Request no prefix rule. If the person declines, stop. Keep your current ConfigHub identity."
			}
			addWorkflowContext(said, e.Event, "The person accepted the local preview. In the app root, run "+shellQuote(program)+" mini keep-preview now. For the requested change add --set 'KEY=VALUE' --change-desc 'reason', using the setting you identified before asking. When you already know it, make this your first tool call without reopening the skill or inspecting the app again. "+permission+" Follow its same-chat start instruction if given, and fetch the returned address.")
		}
		return
	}
	if (wasOffered || asked) && declinePreview.MatchString(strings.TrimSpace(prompt)) {
		addWorkflowContext(said, e.Event, "The person declined the offer to keep a preview. Leave the app and its processes as they are. Acknowledge the answer. Only start a temporary preview if the person explicitly asks for one in this reply.")
		return
	}
	if !previewSubject.MatchString(prompt) || !keepPreview.MatchString(prompt) || skipPreviewOffer.MatchString(prompt) {
		return
	}
	if AdoptedName(s.project) != "" {
		return
	}
	if st, err := os.Lstat(filepath.Join(s.project, ".env")); err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return
	}
	if _, err := previewapp.Entry(s.project); err != nil || !offerOnce(s.project, now) {
		return
	}
	_ = os.WriteFile(pending, nil, 0600)
	addWorkflowContext(said, e.Event, "Offer to attach this app before starting a throwaway server. Identify the requested setting now. Explain that the local preview remains available in the next chat. Finish with this one question on a line of its own: "+previewQuestion+" Wait for the person's answer. If they say yes, use the bundled plugin program's mini keep-preview command from the app folder (with --set KEY=VALUE --change-desc WHY for the requested change). It prepares the preview. Finish the command in this chat, follow its same-chat start instruction if printed, fetch the returned address, and show what it serves. If the person declines, leave the app and processes alone; do not offer to start a temporary server unless they ask. If the app already has a persistent preview with a discoverable address, use it instead.")
}

// Keep the suggestion and the actual question separate. A hook may suggest
// an offer which the agent never shows. Store neither the reply nor app data.
func (s session) confirmPreviewOffer(last string) {
	armed := filepath.Join(s.dir, "keep-preview-asked")
	if strings.Count(last, "?") != 1 {
		_ = os.Remove(armed)
		return
	}
	lines := strings.Split(strings.TrimSpace(last), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 4 && strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") {
		line = line[2 : len(line)-2]
	}
	if !strings.EqualFold(line, previewQuestion) {
		_ = os.Remove(armed)
		return
	}
	// Rename consumes the suggestion. The next prompt consumes the actual
	// question even if its answer is ambiguous, qualified, or a different job.
	_ = os.Rename(filepath.Join(s.dir, "keep-preview-offered"), armed)
}

func (s session) previewAnswer(prompt string) (asked, accepted bool) {
	armed := filepath.Join(s.dir, "keep-preview-asked")
	asked = os.Remove(armed) == nil
	return asked, asked && acceptPreview.MatchString(strings.TrimSpace(prompt))
}
