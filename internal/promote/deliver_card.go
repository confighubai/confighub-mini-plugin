package promote

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"strings"
)

func renderCompareCard(w io.Writer, app, target string, rev int, sel selection, drift *delivery.Drift) {
	color := card.UseColor(w)
	var lines []string

	if drift == nil {
		lines = append(lines, card.Branch(sel.secrets == 0 && len(sel.defaults) == 0)+
			fmt.Sprintf("%s 1:1 live match · %s (revision %d)", card.Green("✓", color), words.Count(len(sel.send), "setting"), rev))
	} else {
		driftDesc := "differs from approved revision"
		if len(drift.Keys) > 0 {
			driftDesc = strings.Join(drift.Keys, ", ")
		}
		lines = append(lines, card.Branch(sel.secrets == 0 && len(sel.defaults) == 0)+
			fmt.Sprintf("%s drifted · %s (approved rev %d)", card.Yellow("⚠", color), card.Bold(driftDesc, color), rev))
	}

	if sel.secrets > 0 {
		last := len(sel.defaults) == 0
		lines = append(lines, card.Branch(last)+
			fmt.Sprintf("%s secrets (%d) kept on host only (never stored in hub)", card.Green("✓", color), sel.secrets))
	}
	if len(sel.defaults) > 0 {
		lines = append(lines, card.Branch(true)+
			card.Dim(fmt.Sprintf("not sent (%d host defaults): %s", len(sel.defaults), strings.Join(sel.defaults, ", ")), color))
	}

	footer := "read-only 1:1 compare · nothing was written to " + target
	card.Render(w, fmt.Sprintf("ConfigHub · 1:1 live check · %s ↔ %s", app, target), lines, footer, color)
}
