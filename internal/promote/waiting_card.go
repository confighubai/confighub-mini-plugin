package promote

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"strings"
)

func renderWaitingCard(w io.Writer, groups [][]waitingOrder, refused int, starting []Starting, behindSays string, pending ...journal.SandboxHandoff) {
	color := card.UseColor(w)
	var lines []string

	person := personCub()
	var active [][]waitingOrder
	for _, g := range groups {
		if len(g) > 0 && !g[0].refused() {
			active = append(active, g)
		}
	}

	hasExtra := refused > 0 || strings.TrimSpace(behindSays) != ""
	for i, s := range starting {
		last := i == len(starting)-1 && len(active) == 0 && len(pending) == 0 && !hasExtra
		lines = append(lines, card.Branch(last)+fmt.Sprintf("%s %s (first settings)", card.Yellow("⏳", color), card.Bold(s.Space, color)))
		lines = append(lines, card.SubBranch(last, true)+card.Dim("approve: "+person+" mini approve "+s.Space, color))
	}

	for i, g := range active {
		o := g[0]
		last := i == len(active)-1 && len(pending) == 0 && !hasExtra
		target := spokenCopies(o.headedFor())
		if target == "" {
			target = o.base
		}
		head := fmt.Sprintf("%s %s → %s", card.Yellow("⏳", color), card.Bold(o.base+"/"+o.name, color), target)
		lines = append(lines, card.Branch(last)+head)
		var changeLines []string
		for j := range o.scope {
			for _, line := range o.shown(j) {
				changeLines = append(changeLines, strings.TrimSpace(line))
			}
		}
		if desc := strings.TrimSpace(o.description); desc != "" {
			lines = append(lines, card.SubBranch(last, len(changeLines) == 0)+card.Dim("why: "+desc, color))
		}
		for j, line := range changeLines {
			if j >= 3 {
				lines = append(lines, card.SubBranch(last, true)+card.Dim(fmt.Sprintf("... and %d more", len(changeLines)-3), color))
				break
			}
			isLastChange := j == len(changeLines)-1 || j == 2
			lines = append(lines, card.SubBranch(last, isLastChange)+line)
		}
	}

	for i, h := range pending {
		last := i == len(pending)-1 && !hasExtra
		head := fmt.Sprintf("%s sandbox (%s) · %s", card.Yellow("⏳", color), card.Bold(h.Env, color), words.Count(len(h.Changes), "setting change"))
		lines = append(lines, card.Branch(last)+head)
		if desc := strings.TrimSpace(h.Reason); desc != "" {
			lines = append(lines, card.SubBranch(last, false)+card.Dim("why: "+desc, color))
		}
		limit := len(h.Changes)
		if limit > 3 {
			limit = 3
		}
		for j := 0; j < limit; j++ {
			ch := h.Changes[j]
			changeLine := fmt.Sprintf("%s · %s: %s → %s", ch.File, ch.Key, card.Dim(ch.Old, color), ch.New)
			if ch.Hidden {
				changeLine = fmt.Sprintf("%s · %s: changed (credential hidden)", ch.File, ch.Key)
			}
			isLastChange := j == limit-1 && len(h.Changes) <= 3 && strings.TrimSpace(h.Reason) == ""
			_ = isLastChange
			lines = append(lines, card.SubBranch(last, false)+changeLine)
		}
		if len(h.Changes) > 3 {
			lines = append(lines, card.SubBranch(last, false)+card.Dim(fmt.Sprintf("... and %d more", len(h.Changes)-3), color))
		}
		lines = append(lines, card.SubBranch(last, true)+card.Dim("review locally: confighub mini exec --list · attach folder: cub mini adopt .", color))
	}

	if refused > 0 {
		last := strings.TrimSpace(behindSays) == ""
		lines = append(lines, card.Branch(last)+card.Dim(fmt.Sprintf("%s refused (unbacked request)", words.Count(refused, "change order")), color))
	}
	if strings.TrimSpace(behindSays) != "" {
		lines = append(lines, card.Branch(true)+card.Dim("some copies are behind shared defaults (run cub mini waiting for details)", color))
	}
	if len(lines) == 0 {
		lines = []string{card.Branch(true) + card.Green("✓", color) + " Nothing is waiting for your approval."}
	}

	card.Render(w, "ConfigHub · Decision Inbox (⏳ waiting)", lines, person+" mini approve NAME · waiting --commands", color)
}

func printPendingSandboxHandoffs(w io.Writer, pending []journal.SandboxHandoff) {
	for _, h := range pending {
		why := ""
		if desc := strings.TrimSpace(h.Reason); desc != "" {
			why = ": " + desc
		}
		fmt.Fprintf(w, "Sandbox handoff waits locally in this folder (%s%s):\n", h.Env, why)
		for _, ch := range h.Changes {
			if ch.Hidden {
				fmt.Fprintf(w, "  %s · %s: changed (credential hidden)\n", ch.File, ch.Key)
			} else {
				fmt.Fprintf(w, "  %s · %s: %s → %s\n", ch.File, ch.Key, ch.Old, ch.New)
			}
		}
		fmt.Fprintf(w, "  Review saved handoffs: confighub mini exec --list\n")
	}
}
