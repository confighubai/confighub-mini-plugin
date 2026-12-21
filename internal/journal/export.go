package journal

import (
	"context"
	"fmt"
	"html"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/agentauth"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ExportChange is one secret-redacted configuration change rendered in a
// shareable Markdown or single-file HTML diff card.
type ExportChange struct {
	File      string
	Kind      string
	Setting   string
	Old       string
	New       string
	Redacted  bool
	Whole     bool
	Why       string
	Asked     string
	Outside   string
	SessionID string
	Timestamp string
}

// ExportFileGroup groups exported diff cards by configuration file or command target.
type ExportFileGroup struct {
	File    string
	Kind    string
	Changes []ExportChange
}

// ExportSummary holds the redacted diff cards and metadata for `--export-md`
// and `--export-html`.
type ExportSummary struct {
	Project       string
	ProjectName   string
	Query         string
	GeneratedAt   string
	TotalChanges  int
	RedactedCount int
	NoFooter      bool
	Sessions      []string
	Files         []ExportFileGroup
}

const exportRedactedMarker = "[REDACTED]"

func writeDiffExports(w io.Writer, project, query string, list []sessionRecord, mdPath, htmlPath, uploadURL string, ttlSeconds int, noFooter bool) error {
	summary := buildExportSummary(project, query, list, time.Now())
	summary.NoFooter = noFooter
	var md, htmlDoc string
	var err error
	if mdPath != "" || (uploadURL != "" && htmlPath == "") {
		md, err = renderExportMarkdown(summary)
		if err != nil {
			return err
		}
	}
	if htmlPath != "" || uploadURL != "" {
		htmlDoc, err = renderExportHTML(summary)
		if err != nil {
			return err
		}
	}
	if mdPath != "" {
		if err := writeExportOutput(w, mdPath, []byte(md), "Markdown", summary); err != nil {
			return err
		}
	}
	if htmlPath != "" {
		if err := writeExportOutput(w, htmlPath, []byte(htmlDoc), "HTML", summary); err != nil {
			return err
		}
	}
	if uploadURL != "" {
		format := "html"
		content := htmlDoc
		if mdPath != "" && htmlPath == "" {
			format = "markdown"
			content = md
		}
		title := summary.ProjectName + " · ConfigHub diff"
		if query != "" {
			title = summary.ProjectName + " · " + query
		}
		client := agentauth.NewClient(uploadURL)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		up, err := client.UploadDiff(ctx, "", "", nil, agentauth.UploadDiffRequest{
			Title:         title,
			Format:        format,
			Content:       content,
			RedactedCount: summary.RedactedCount,
			TTLSeconds:    ttlSeconds,
			Visibility:    "unlisted_link",
		})
		if err != nil {
			return fmt.Errorf("upload redacted diff to %s: %w", uploadURL, err)
		}
		color := card.UseColor(w)
		card.Render(w, "ConfigHub · Shared Diff Link · "+summary.ProjectName, []string{
			card.Branch(false) + fmt.Sprintf("url       %s", card.Bold(up.ShortURL, color)),
			card.Branch(false) + fmt.Sprintf("format    %s · %d change(s) · %d secret(s) redacted", format, summary.TotalChanges, summary.RedactedCount),
			card.Branch(true) + card.Dim("expires   "+up.ExpiresAt, color),
		}, "secrets redacted client-side before upload", color)
	}
	return nil
}

func writeExportOutput(w io.Writer, path string, data []byte, format string, summary ExportSummary) error {
	if path == "-" {
		_, err := w.Write(data)
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create export directory %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s export %s: %w", format, path, err)
	}
	_, err := fmt.Fprintf(w, "Exported %s diff to %s (%d changes, %d redacted)\n", format, path, summary.TotalChanges, summary.RedactedCount)
	return err
}

func buildExportSummary(project, query string, list []sessionRecord, now time.Time) ExportSummary {
	projectName := filepath.Base(project)
	if projectName == "" || projectName == "." || projectName == string(filepath.Separator) {
		projectName = project
	}
	summary := ExportSummary{
		Project:     project,
		ProjectName: projectName,
		Query:       query,
		GeneratedAt: now.UTC().Format("2006-01-02 15:04 UTC"),
	}

	var fileOrder []string
	byFile := map[string]*ExportFileGroup{}
	seenSessions := map[string]bool{}

	addChange := func(file, kind string, ch ExportChange) {
		if !seenSessions[ch.SessionID] && ch.SessionID != "" {
			seenSessions[ch.SessionID] = true
			summary.Sessions = append(summary.Sessions, ch.SessionID)
		}
		grp, ok := byFile[file]
		if !ok {
			grp = &ExportFileGroup{File: file, Kind: kind}
			byFile[file] = grp
			fileOrder = append(fileOrder, file)
		} else if grp.Kind == "" && kind != "" {
			grp.Kind = kind
		}
		grp.Changes = append(grp.Changes, ch)
		summary.TotalChanges++
		if ch.Redacted {
			summary.RedactedCount++
		}
	}

	for _, s := range list {
		ts := turns(s.entries)
		for _, t := range ts {
			secrets := collectTurnSecrets(t)
			asked := redactExportText(t.asked, secrets)
			outside := redactExportText(t.outside, secrets)
			stamp := formatExportTimestamp(t.at)

			for _, f := range t.files {
				fc := t.byFile[f]
				if fc == nil {
					continue
				}
				if fc.whole && len(fc.values) == 0 {
					if query != "" {
						continue
					}
					addChange(f, fc.kind, ExportChange{
						File:      f,
						Kind:      fc.kind,
						Setting:   "(whole file)",
						Old:       "(previous)",
						New:       "(updated)",
						Whole:     true,
						Why:       redactExportText(fc.reason, secrets),
						Asked:     asked,
						Outside:   outside,
						SessionID: s.id,
						Timestamp: stamp,
					})
					continue
				}
				for _, v := range fc.values {
					if query != "" && v.Path != query && !fitsPath(query, v.Path) {
						continue
					}
					oldVal, newVal, redacted := redactExportValue(v, secrets)
					why := v.Reason
					if why == "" {
						why = fc.reason
					}
					addChange(f, fc.kind, ExportChange{
						File:      f,
						Kind:      fc.kind,
						Setting:   v.Path,
						Old:       oldVal,
						New:       newVal,
						Redacted:  redacted,
						Why:       redactExportText(why, secrets),
						Asked:     asked,
						Outside:   outside,
						SessionID: s.id,
						Timestamp: stamp,
					})
				}
			}

			for _, c := range t.changed {
				if c.Failed {
					continue
				}
				target := c.Target
				if target == "" {
					target = "(command)"
				}
				for _, v := range c.Values {
					if query != "" && v.Path != query && !fitsPath(query, v.Path) {
						continue
					}
					redacted := isSecretValue(v)
					oldVal := "(not recorded)"
					newVal := ""
					switch {
					case redacted:
						oldVal = exportRedactedMarker
						newVal = exportRedactedMarker
					case v.Unknown:
						newVal = "(set from input)"
					case v.New == "":
						newVal = "(removed)"
					default:
						newVal = redactExportValueString(v.New, secrets)
					}
					addChange(target, "Command", ExportChange{
						File:      target,
						Kind:      "Command",
						Setting:   v.Path,
						Old:       oldVal,
						New:       newVal,
						Redacted:  redacted,
						Why:       redactExportText(v.Reason, secrets),
						Asked:     asked,
						Outside:   outside,
						SessionID: s.id,
						Timestamp: stamp,
					})
				}
			}
		}
	}

	for _, f := range fileOrder {
		summary.Files = append(summary.Files, *byFile[f])
	}
	return summary
}

func formatExportTimestamp(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format("2006-01-02 15:04 UTC")
}

func isSecretValue(v Value) bool {
	return v.Hidden ||
		Secret(v.Path) ||
		Credential(v.Path, v.Old, v.New) ||
		strings.HasPrefix(v.Old, credential) ||
		strings.HasPrefix(v.New, credential)
}

func collectTurnSecrets(t *turn) []string {
	seen := map[string]bool{}
	add := func(s string) {
		if len(s) < 4 || strings.HasPrefix(s, credential) || s == notCopied || s == exportRedactedMarker {
			return
		}
		seen[s] = true
	}
	extractEmbedded := func(val string) {
		for _, m := range inURL.FindAllStringSubmatch(val, -1) {
			add(m[2])
		}
		for _, m := range inValue.FindAllStringSubmatch(val, -1) {
			add(m[1])
		}
		for _, tok := range knownToken.FindAllString(val, -1) {
			add(tok)
		}
	}
	collectVal := func(v Value) {
		if isSecretValue(v) {
			add(v.Old)
			add(v.New)
		}
		extractEmbedded(v.Old)
		extractEmbedded(v.New)
	}
	for _, f := range t.files {
		fc := t.byFile[f]
		if fc == nil {
			continue
		}
		for _, v := range fc.values {
			collectVal(v)
		}
	}
	for _, c := range t.changed {
		for _, v := range c.Values {
			collectVal(v)
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	// Replace longer secrets first so partial substrings cannot shadow full values.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func redactExportValue(v Value, secrets []string) (string, string, bool) {
	if isSecretValue(v) {
		return exportRedactedMarker, exportRedactedMarker, true
	}
	oldVal := "(none)"
	if v.Old != "" {
		oldVal = redactExportValueString(v.Old, secrets)
	}
	newVal := "(none)"
	if v.New != "" {
		newVal = redactExportValueString(v.New, secrets)
	}
	return oldVal, newVal, false
}

func redactExportValueString(val string, secrets []string) string {
	out := val
	for _, s := range secrets {
		if strings.Contains(out, s) {
			out = strings.ReplaceAll(out, s, exportRedactedMarker)
		}
	}
	if scrubbed := Scrub(out); scrubbed != out {
		out = strings.ReplaceAll(scrubbed, credential, exportRedactedMarker)
	}
	return out
}

func redactExportText(text string, secrets []string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	for _, s := range secrets {
		if strings.Contains(text, s) {
			text = strings.ReplaceAll(text, s, exportRedactedMarker)
		}
	}
	text = Scrub(text)
	text = strings.ReplaceAll(text, credential, exportRedactedMarker)
	return text
}

func mdInlineCode(s string) string {
	if !strings.Contains(s, "`") {
		return "`" + s + "`"
	}
	// Use a fence longer than any run of backticks inside s.
	maxRun := 0
	run := 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

func renderExportMarkdown(s ExportSummary) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "# ConfigHub Diff Export: %s\n\n", s.ProjectName)
	fmt.Fprintf(&b, "- **Project:** %s\n", mdInlineCode(s.Project))
	if s.Query != "" {
		fmt.Fprintf(&b, "- **Filter:** %s\n", mdInlineCode(s.Query))
	}
	changeNote := fmt.Sprintf("%d", s.TotalChanges)
	if s.RedactedCount > 0 {
		changeNote = fmt.Sprintf("%d (%d secret redacted)", s.TotalChanges, s.RedactedCount)
	}
	fmt.Fprintf(&b, "- **Changes:** %s\n", changeNote)
	if len(s.Sessions) > 0 {
		quoted := make([]string, len(s.Sessions))
		for i, id := range s.Sessions {
			quoted[i] = mdInlineCode(id)
		}
		fmt.Fprintf(&b, "- **Sessions:** %s\n", strings.Join(quoted, ", "))
	}
	fmt.Fprintf(&b, "- **Generated:** %s\n", s.GeneratedAt)
	fmt.Fprintln(&b, "- **Privacy:** Secrets and credentials are redacted client-side before export.")

	if s.TotalChanges == 0 {
		fmt.Fprintln(&b, "\nNo recorded configuration changes match this export.")
		return b.String(), nil
	}

	for _, grp := range s.Files {
		if grp.Kind != "" {
			fmt.Fprintf(&b, "\n## %s (%s)\n", mdInlineCode(grp.File), grp.Kind)
		} else {
			fmt.Fprintf(&b, "\n## %s\n", mdInlineCode(grp.File))
		}
		for _, ch := range grp.Changes {
			fmt.Fprintf(&b, "\n### %s\n\n", mdInlineCode(ch.Setting))
			switch {
			case ch.Redacted:
				fmt.Fprintf(&b, "- **Diff:** %s (credential hidden)\n", mdInlineCode(exportRedactedMarker))
			case ch.Whole:
				fmt.Fprintln(&b, "- **Diff:** Whole file changed (not read as key/value settings)")
			default:
				fmt.Fprintf(&b, "- **Diff:** %s → %s\n", mdInlineCode(ch.Old), mdInlineCode(ch.New))
			}
			reason := ch.Why
			if reason == "" {
				reason = ch.Asked
			}
			if reason != "" {
				fmt.Fprintf(&b, "- **Why this changed:** %s\n", reason)
			}
			if ch.Why != "" && ch.Asked != "" && ch.Asked != ch.Why {
				fmt.Fprintf(&b, "- **Prompt:** %s\n", ch.Asked)
			}
			if ch.Outside != "" {
				fmt.Fprintf(&b, "- **Source:** Changed outside an agent session (%s)\n", ch.Outside)
			}
			if ch.SessionID != "" {
				if ch.Timestamp != "" {
					fmt.Fprintf(&b, "- **Session:** %s · %s\n", mdInlineCode(ch.SessionID), ch.Timestamp)
				} else {
					fmt.Fprintf(&b, "- **Session:** %s\n", mdInlineCode(ch.SessionID))
				}
			}
		}
	}
	if !s.NoFooter {
		b.WriteString("\n---\n\n<sub>[See the decision format](https://confighub.github.io/helm-expt/ai-agents/docs/intent-record-spec.html) · [Try ConfigHub on your app](https://confighub.github.io/helm-expt/ai-agents/#try-on-my-app)</sub>\n")
	}
	return b.String(), nil
}

func renderExportHTML(s ExportSummary) (string, error) {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ConfigHub Diff Export · `)
	b.WriteString(esc(s.ProjectName))
	b.WriteString(`</title>
<style>
  :root{--bg:#f4f6f2;--card:#ffffff;--ink:#163029;--muted:#526b62;--border:#d4ded6;--accent:#245e49;--old-bg:#fbeaea;--old-ink:#8a1f1f;--new-bg:#e8f4ee;--new-ink:#165b3d;--secret-bg:#fff3d6;--secret-ink:#7c4a03}
  *{box-sizing:border-box}
  body{margin:0;background:var(--bg);color:var(--ink);font:15px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
  main{max-width:920px;margin:28px auto;padding:0 20px 40px}
  .header-card,.file-card,.empty-card{background:var(--card);border:1px solid var(--border);border-radius:14px;padding:20px 24px;margin-bottom:18px;box-shadow:0 1px 2px rgba(22,48,41,.04)}
  h1{margin:0 0 8px;font-size:24px;line-height:1.2}
  h2{margin:0 0 14px;font-size:17px;display:flex;align-items:center;gap:8px;flex-wrap:wrap}
  .meta{display:flex;flex-wrap:wrap;gap:10px 18px;color:var(--muted);font-size:13px;margin-top:8px}
  .meta code{background:#eef2ed;padding:2px 6px;border-radius:5px;color:var(--ink)}
  .privacy-note{margin:12px 0 0;padding:8px 12px;border-radius:8px;background:#eef5f0;color:var(--accent);font-size:13px;font-weight:500}
  .badge{display:inline-block;padding:2px 8px;border-radius:999px;font-size:12px;font-weight:600;background:#eef2ed;color:var(--muted)}
  .badge-secret{background:var(--secret-bg);color:var(--secret-ink);padding:3px 9px;border-radius:6px;font-size:13px;font-weight:600;display:inline-block}
  .diff-card{border:1px solid var(--border);border-radius:10px;padding:14px 16px;margin-top:12px;background:#fcfdfb}
  .diff-top{display:flex;justify-content:space-between;align-items:baseline;gap:12px;flex-wrap:wrap;margin-bottom:10px}
  .setting{font:600 14px/1.4 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--ink)}
  .session-meta{font-size:12px;color:var(--muted)}
  .session-meta code{background:#eef2ed;padding:1px 6px;border-radius:4px;color:var(--ink)}
  .diff-values{display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin-bottom:10px;font:13px/1.4 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
  .val-old{background:var(--old-bg);color:var(--old-ink);padding:3px 8px;border-radius:6px;overflow-wrap:anywhere}
  .val-new{background:var(--new-bg);color:var(--new-ink);padding:3px 8px;border-radius:6px;overflow-wrap:anywhere}
  .arrow{color:var(--muted);font-weight:700}
  .context{font-size:13.5px;color:var(--ink);margin-top:6px}
  .context-label{font-weight:600;color:var(--muted);margin-right:4px}
  footer{text-align:center;color:var(--muted);font-size:12px;margin-top:24px}
</style>
</head>
<body>
<main>
  <section class="header-card">
    <h1>ConfigHub Diff Export · `)
	b.WriteString(esc(s.ProjectName))
	b.WriteString(`</h1>
    <div class="meta">
      <span>Project: <code>`)
	b.WriteString(esc(s.Project))
	b.WriteString(`</code></span>`)
	if s.Query != "" {
		fmt.Fprintf(&b, `
      <span>Filter: <code>%s</code></span>`, esc(s.Query))
	}
	fmt.Fprintf(&b, `
      <span>Changes: <strong>%d</strong></span>`, s.TotalChanges)
	if s.RedactedCount > 0 {
		fmt.Fprintf(&b, `
      <span class="badge-secret">%d secret redacted</span>`, s.RedactedCount)
	}
	fmt.Fprintf(&b, `
      <span>Generated: %s</span>
    </div>`, esc(s.GeneratedAt))
	if len(s.Sessions) > 0 {
		b.WriteString(`
    <div class="meta"><span>Sessions: `)
		for i, id := range s.Sessions {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, `<code>%s</code>`, esc(id))
		}
		b.WriteString(`</span></div>`)
	}
	b.WriteString(`
    <p class="privacy-note">Client-side export: secrets and credentials are redacted and never included in this file.</p>
  </section>`)
	if s.TotalChanges == 0 {
		b.WriteString(`
  <section class="empty-card">
    <p>No recorded configuration changes match this export.</p>
  </section>`)
	} else {
		for _, grp := range s.Files {
			fmt.Fprintf(&b, `
  <section class="file-card">
    <h2><code>%s</code>`, esc(grp.File))
			if grp.Kind != "" {
				fmt.Fprintf(&b, `<span class="badge">%s</span>`, esc(grp.Kind))
			}
			b.WriteString(`</h2>`)
			for _, ch := range grp.Changes {
				fmt.Fprintf(&b, `
    <article class="diff-card">
      <div class="diff-top">
        <code class="setting">%s</code>`, esc(ch.Setting))
				if ch.SessionID != "" {
					fmt.Fprintf(&b, `<span class="session-meta">Session <code>%s</code>`, esc(ch.SessionID))
					if ch.Timestamp != "" {
						fmt.Fprintf(&b, ` · %s`, esc(ch.Timestamp))
					}
					b.WriteString(`</span>`)
				}
				b.WriteString(`
      </div>
      <div class="diff-values">`)
				switch {
				case ch.Redacted:
					b.WriteString(`
        <span class="badge-secret">[REDACTED] · credential hidden</span>`)
				case ch.Whole:
					b.WriteString(`
        <span class="val-new">Whole file changed (not read as key/value settings)</span>`)
				default:
					fmt.Fprintf(&b, `
        <code class="val-old">%s</code>
        <span class="arrow">→</span>
        <code class="val-new">%s</code>`, esc(ch.Old), esc(ch.New))
				}
				b.WriteString(`
      </div>`)
				if ch.Why != "" {
					fmt.Fprintf(&b, `
      <div class="context"><span class="context-label">Why:</span>%s</div>`, esc(ch.Why))
				}
				if ch.Asked != "" && ch.Asked != ch.Why {
					fmt.Fprintf(&b, `
      <div class="context"><span class="context-label">Prompt:</span>%s</div>`, esc(ch.Asked))
				}
				if ch.Outside != "" {
					fmt.Fprintf(&b, `
      <div class="context"><span class="context-label">Source:</span>Changed outside an agent session (%s)</div>`, esc(ch.Outside))
				}
				b.WriteString(`
    </article>`)
			}
			b.WriteString(`
  </section>`)
		}
	}
	if !s.NoFooter {
		b.WriteString(`
  <footer><a href="https://confighub.github.io/helm-expt/ai-agents/docs/intent-record-spec.html" style="color:var(--accent);text-decoration:none">See the decision format</a> · <a href="https://confighub.github.io/helm-expt/ai-agents/#try-on-my-app" style="color:var(--accent);text-decoration:none;font-weight:600">Try ConfigHub on your app</a></footer>`)
	}
	b.WriteString(`
</main>
</body>
</html>
`)
	return b.String(), nil
}
