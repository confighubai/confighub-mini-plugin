// Package reviewpage is the page cub mini promote ui serves, to review an update
// and roll it out. It is its own package so that only the confighub mini
// package's program carries HTML templates; the plugin's program leaves it out.
package reviewpage

import (
	"encoding/json"
	"html/template"
	"io"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// Render writes the page for the state the review page's server gathered.
func Render(w io.Writer, state map[string]any) error { return view.Execute(w, state) }

var view = template.Must(template.New("update").Funcs(template.FuncMap{
	"json":     func(v any) string { b, _ := json.MarshalIndent(v, "", "  "); return string(b) },
	"readable": promote.Readable,
	"short": func(s string) string {
		if i := strings.Index(s, "@sha256:"); i >= 0 && len(s) > i+20 {
			return s[:i+20] + "…"
		}
		return s
	},
}).Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Take this update</title>
<style>body{background:#f3f5ef;color:#183b35;font:17px/1.5 system-ui;margin:0}main{max-width:900px;margin:24px auto;padding:20px}h1{font-size:36px;line-height:1.15}section{background:#fff;border:1px solid #d1ddce;padding:14px 22px;border-radius:14px;margin:16px 0}button{background:#245e49;color:#fff;padding:14px 26px;border:0;border-radius:8px;font:inherit;cursor:pointer}input[type=text]{font:inherit;padding:10px;width:100%;box-sizing:border-box;margin:8px 0 14px}small{color:#587267}pre{white-space:pre-wrap;overflow-wrap:anywhere;font:13px/1.5 monospace}.issue{background:#fff4d6;padding:16px;border-radius:8px}table{width:100%;border-collapse:collapse}td,th{text-align:left;padding:6px 8px;border-bottom:1px solid #e2e8de;overflow-wrap:anywhere;vertical-align:top}th{font-weight:600}</style>
<main><h1>{{if .busy}}Rolling out…{{else if .failure}}The rollout stopped{{else if .unavailable}}The review is unavailable{{else if .pending}}Take this update; keep your choices{{else}}Every environment is up to date{{end}}</h1>
{{if .busy}}<p>{{.phase}}. Each environment is checked before the next starts.</p>{{end}}
{{if .failure}}<p class="issue">{{.failure}}</p><p>Nothing after that point was changed. The review below is current: roll out again to continue.</p>{{end}}
{{if .unavailable}}<p class="issue">{{.unavailable}}</p>{{end}}
{{with .review}}<p>{{if .Description}}{{.Description}}{{else}}Everything the provider has published.{{end}}</p>
<p><small>App {{.App}} on {{.Hub}}{{if .ChangeOrder}} · change {{.ChangeOrder}} ({{.State}}){{end}}</small></p>
{{range .Stages}}<section><h2>{{.Space}}</h2>{{if eq .Action "Unchanged"}}<p>Already has this update.</p>{{else}}{{range .Units}}
<table><thead><tr><th>This will change</th><th>Now</th><th>After</th></tr></thead><tbody>{{range .Changes}}<tr><td>{{readable .Path}}<br><small>{{.Resource}} · {{.Path}}</small></td><td>{{short .From}}</td><td>{{short .To}}</td></tr>{{else}}<tr><td colspan="3">Nothing.</td></tr>{{end}}</tbody></table>
<table><thead><tr><th>You keep</th><th>Your value</th><th>Provider offered</th></tr></thead><tbody>{{range .Kept}}<tr><td>{{readable .Path}}<br><small>{{.Resource}} · {{.Path}}</small></td><td>{{.Yours}}</td><td>{{.Offered}}</td></tr>{{else}}<tr><td colspan="3">No choices of yours are affected.</td></tr>{{end}}</tbody></table>{{end}}{{end}}</section>{{end}}{{end}}
{{if and .pending (not .busy)}}<form method="post" action="/rollout"><input type="hidden" name="token" value="{{.token}}"><input type="hidden" name="approved" value="{{.hash}}"><label>Reason recorded with the change<input type="text" name="reason" maxlength="500" value="{{with .review}}{{if .Description}}{{.Description}}{{else}}Take the provider update; keep each environment's choices{{end}}{{end}}"></label><button>Roll out</button></form><p><small>Rolls out exactly this review, one environment at a time. The hub refuses if anything shown here has changed.</small></p>{{end}}
{{if .results}}<details><summary>What was delivered and observed</summary><pre>{{json .results}}</pre></details>{{end}}
</main></html>`))
