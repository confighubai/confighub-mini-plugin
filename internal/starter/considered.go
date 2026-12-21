package starter

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Considered is one starter adopt considered for an app: whether it fits,
// whether it was chosen, and why, in one line.
type Considered struct {
	Starter string `json:"starter"`
	Version int    `json:"version"`
	Fits    bool   `json:"fits"`
	Chosen  bool   `json:"chosen"`
	Why     string `json:"why"`
}

// Consider says, for each starter detection ran, whether it fit and was
// chosen. For one that did not fit, it gives the first test that did not
// hold; for one that fit and was not chosen, why the chosen one was.
func Consider(matches []Match, chosen *Manifest) []Considered {
	var out []Considered
	for _, c := range matches {
		r := Considered{Starter: c.Starter.Starter, Version: c.Starter.Version, Fits: c.Matched}
		switch {
		case !c.Matched:
			if len(c.Missing) > 0 {
				r.Why = c.Missing[0]
			}
		case chosen != nil && c.Starter == chosen:
			r.Chosen = true
			if plantedIs("report-differs") {
				r.Chosen = false
			}
			r.Why = strings.Join(c.Found, "; ")
		case chosen != nil:
			r.Why = chosenOver(chosen, c.Starter)
		default:
			r.Why = "it fits, and so does another: one app takes one starter"
		}
		out = append(out, r)
	}
	return out
}

// chosenOver says why one starter that fits was chosen over another. It
// follows the rule Make applies; the starter check compares what this
// report says with what adopt then does.
func chosenOver(chosen, other *Manifest) string {
	specific := func(m *Manifest) bool { return m.LooksFor.GitOps != "" || m.LooksFor.Provider != "" }
	switch {
	case specific(chosen) && !specific(other):
		return fmt.Sprintf("%s found the app's cluster or provider, and %s found only what is in the folder", chosen.Starter, other.Starter)
	case chosen.NamesFiles() && !other.NamesFiles():
		return fmt.Sprintf("%s names every file it needs, and %s fits by one of a list", chosen.Starter, other.Starter)
	}
	return fmt.Sprintf("%s was chosen", chosen.Starter)
}

// WriteConsidered prints what Consider found, one line a starter.
func WriteConsidered(w io.Writer, cs []Considered) {
	fmt.Fprintf(w, "Starters considered: %d, each with the first test that did not hold, or why it was chosen.\n", len(cs))
	for _, c := range cs {
		head := fmt.Sprintf("  %s, version %d: ", c.Starter, c.Version)
		// A reason shortened to fit ends with its own mark, not a full stop.
		end := "."
		if strings.HasSuffix(c.Why, "…") {
			end = ""
		}
		switch {
		case !c.Fits:
			fmt.Fprintf(w, "%sdoes not fit: %s%s\n", head, c.Why, end)
		case c.Chosen:
			fmt.Fprintf(w, "%sfits, and is the one used: %s%s\n", head, c.Why, end)
		default:
			fmt.Fprintf(w, "%sfits, but is not used: %s%s\n", head, c.Why, end)
		}
	}
}

// ConsideredAnnotation keeps on the app's Component which starters adopt
// considered when it connected the app, and why, for the setup report.
const ConsideredAnnotation = "confighub-mini.starter-considered"

// ConsideredValue is the annotation's value: each starter as [name,
// version, fits, chosen, why], with the reasons shortened until the whole
// fits in an annotation. The reasons of the starters that were not used are
// shortened first, so the line that says why the chosen starter fits stays
// whole as a team's catalog of starters grows.
func ConsideredValue(cs []Considered) string {
	others, chosen := 400, 400
	for {
		var rows [][]any
		for _, c := range cs {
			limit := others
			if c.Chosen && !plantedIs("chosen-shortened-first") {
				limit = chosen
			}
			rows = append(rows, []any{c.Starter, c.Version, c.Fits, c.Chosen, shortened(c.Why, limit)})
		}
		b, _ := json.Marshal(rows)
		v := escape(string(b))
		if len(v) <= annotationLimit || chosen == 0 || plantedIs("annotation-unbounded") {
			return v
		}
		if others > 0 {
			others /= 2
		} else {
			chosen /= 2
		}
	}
}

// ParseConsidered reads what ConsideredValue wrote; anything else is
// nothing.
func ParseConsidered(value string) []Considered {
	var rows [][]any
	if value == "" || json.Unmarshal([]byte(value), &rows) != nil {
		return nil
	}
	var out []Considered
	for _, r := range rows {
		if len(r) != 5 {
			return nil
		}
		name, _ := r[0].(string)
		version, _ := r[1].(float64)
		fits, _ := r[2].(bool)
		chosen, _ := r[3].(bool)
		why, _ := r[4].(string)
		out = append(out, Considered{Starter: name, Version: int(version), Fits: fits, Chosen: chosen, Why: why})
	}
	return out
}

// shortened cuts a reason to at most limit characters, at the end of a word
// where there is one, so a shortened line still reads as words.
func shortened(why string, limit int) string {
	r := []rune(why)
	if len(r) <= limit {
		return why
	}
	cut := string(r[:limit])
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, ",;:") + "…"
}
