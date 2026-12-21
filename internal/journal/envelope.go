package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// defaultAgentLimit caps structured change results when an agent harness is
// detected and the caller did not specify --limit, preventing context blowup.
const defaultAgentLimit = 50

// AgentHarnessDetected reports whether the process appears to be running under
// an AI coding agent harness (Claude Code, Codex CLI, or explicit opt-in).
func AgentHarnessDetected() bool {
	for _, key := range []string{
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CODEX_CI",
		"CODEX_SANDBOX",
		"CONFIGHUB_AGENT_MODE",
	} {
		v := strings.TrimSpace(os.Getenv(key))
		if v != "" && v != "0" && !strings.EqualFold(v, "false") {
			return true
		}
	}
	return false
}

// ChangeRecord is one recorded configuration change in the JSON envelope.
type ChangeRecord struct {
	File    string    `json:"file"`
	Key     string    `json:"key"`
	From    string    `json:"from,omitempty"`
	To      string    `json:"to,omitempty"`
	Hidden  bool      `json:"hidden,omitempty"`
	Asked   string    `json:"asked,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Session string    `json:"session,omitempty"`
	Outside string    `json:"outside,omitempty"`
	At      time.Time `json:"at"`
}

// ChangesEnvelope is the bounded, deterministic JSON payload returned by
// `changes --json` (and `changes --why KEY --json`).
type ChangesEnvelope struct {
	Project   string         `json:"project"`
	Query     string         `json:"query,omitempty"`
	AgentMode bool           `json:"agentMode"`
	Limit     int            `json:"limit,omitempty"`
	Total     int            `json:"total"`
	Truncated bool           `json:"truncated"`
	Changes   []ChangeRecord `json:"changes"`
}

// writeChangesEnvelope writes recorded changes as a single JSON envelope object.
// When limit <= 0 and agentMode is true, defaultAgentLimit is applied.
// If rows are truncated, a short warning is written to stderr when non-nil.
func writeChangesEnvelope(w io.Writer, stderr io.Writer, project, query string, ids []string, sets [][]Entry, limit int, agentMode bool) error {
	var order []string
	var byValue map[string][]hit
	if query != "" {
		order, byValue = valueHistory(ids, sets, func(_, p string) bool { return p == query || fitsPath(query, p) })
	} else {
		order, byValue = latestFirst(ids, sets)
	}

	all := make([]ChangeRecord, 0)
	for _, k := range order {
		file, keyPath, _ := strings.Cut(k, "\x00")
		hs := byValue[k]
		// Emit latest first within each key to match human summary ordering.
		for i := len(hs) - 1; i >= 0; i-- {
			h := hs[i]
			fromVal, toVal := h.old, h.new
			if h.hidden {
				fromVal, toVal = "", ""
			}
			all = append(all, ChangeRecord{
				File:    file,
				Key:     keyPath,
				From:    fromVal,
				To:      toVal,
				Hidden:  h.hidden,
				Asked:   h.asked,
				Reason:  h.why,
				Session: h.session,
				Outside: h.outside,
				At:      h.at.UTC(),
			})
		}
	}

	effectiveLimit := limit
	if effectiveLimit <= 0 && agentMode {
		effectiveLimit = defaultAgentLimit
	}
	total := len(all)
	truncated := false
	shown := all
	if effectiveLimit > 0 && len(all) > effectiveLimit {
		shown = all[:effectiveLimit]
		truncated = true
		if stderr != nil {
			fmt.Fprintf(stderr, "confighub: truncated to %d of %d changes (pass --limit %d to see all)\n", effectiveLimit, total, total)
		}
	}

	env := ChangesEnvelope{
		Project:   project,
		Query:     query,
		AgentMode: agentMode,
		Limit:     effectiveLimit,
		Total:     total,
		Truncated: truncated,
		Changes:   shown,
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(env)
}
