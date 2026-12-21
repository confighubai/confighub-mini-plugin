package journal

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// WaitUpdate is the hub's answer for an exact change order.
type WaitUpdate struct {
	ID, Line string
	Terminal bool
}

// ReadProposalWait is provided by the mini hook. The journal by itself stays
// usable without a hub.
var ReadProposalWait func(order, expectedID string) (WaitUpdate, error)

// NoteWait binds a wait to the order's hub ID, so a reused slug or another
// hub with the same app cannot accidentally resolve it.
func NoteWait(project, sessionID, order string, now time.Time) error {
	if ReadProposalWait == nil || project == "" || sessionID == "" || filepath.Base(sessionID) != sessionID {
		return nil
	}
	update, err := ReadProposalWait(order, "")
	if err != nil || update.ID == "" || update.Terminal {
		return nil
	}
	s := session{project: project, dir: filepath.Join(Dir(), key(project), sessionID)}
	return s.add(Entry{At: now, What: "wait-order", Text: order, Kind: update.ID})
}

// A shell command may explicitly use a different hub. Only bind proposals
// from the prepared session's context; file-sync binds its outcomes directly.
func (s session) noteCommandWait(c Command, p *Proposal, now time.Time) error {
	if target := agentOf(c.Target); target != "" && target != os.Getenv("CUB_CONTEXT") {
		return nil
	}
	for _, override := range []string{"CUB_CONFIG", "CUB_CONTEXT", "CUB_SERVER", "CUB_TOKEN", "--context", "--config", "--server"} {
		if strings.Contains(c.Command, override) {
			return nil
		}
	}
	return NoteWait(s.project, filepath.Base(s.dir), p.Base+"/"+p.Name, now)
}

func (s session) resumeWaits(now time.Time, out *bytes.Buffer) error {
	if ReadProposalWait == nil {
		return nil
	}
	resolved := map[string]bool{}
	waits := map[string]Entry{}
	for _, r := range records(s.project, false) {
		for _, e := range r.entries {
			switch e.What {
			case "wait-order":
				if old := waits[e.Kind]; old.At.Before(e.At) {
					waits[e.Kind] = e
				}
			case "wait-resolved":
				resolved[e.Kind] = true
			}
		}
	}
	var open []Entry
	for id, e := range waits {
		if !resolved[id] {
			open = append(open, e)
		}
	}
	slices.SortFunc(open, func(a, b Entry) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.Text, b.Text)) })
	if len(open) > 3 {
		open = open[:3]
	}
	for _, wait := range open {
		update, err := ReadProposalWait(wait.Text, wait.Kind)
		if err != nil || update.ID != wait.Kind || update.Line == "" {
			continue
		}
		line := "ConfigHub: " + strings.TrimSpace(s.clean(update.Line)) + "."
		if update.Terminal {
			if err := s.add(Entry{At: now, What: "wait-resolved", Text: wait.Text, Kind: wait.Kind}); err != nil {
				return err
			}
		} else {
			line += " Keep this order as the pending step. Ask again only if the person requests it."
		}
		addWorkflowContext(out, "SessionStart", line)
	}
	return nil
}
