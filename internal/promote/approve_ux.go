package promote

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// approveOrderView is the serializable representation of one waiting order
// used by the interactive TUI, --gui, and --web Vo approval inbox.
type approveOrderView struct {
	Ref         string   `json:"ref"`
	Base        string   `json:"base"`
	Name        string   `json:"name"`
	Targets     []string `json:"targets"`
	Description string   `json:"description"`
	Created     string   `json:"created,omitempty"`
	Diffs       []string `json:"diffs"`
	GUIURL      string   `json:"gui_url"`
	Status      string   `json:"status"`
}

type approveUXActions struct {
	list    func() ([]approveOrderView, error)
	approve func(ref, note string) error
	reject  func(ref, reason string) error
	openGUI func(targetURL string) error
}

var openBrowserURL = defaultOpenBrowserURL

func defaultOpenBrowserURL(targetURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", targetURL)
	case "linux":
		cmd = exec.Command("xdg-open", targetURL)
	default:
		return fmt.Errorf("cannot open browser automatically on %s; open %s manually", runtime.GOOS, targetURL)
	}
	return cmd.Start()
}

// resolveHubBaseURL reads the active cub context's serverURL, defaulting to
// https://hub.confighub.com when none is configured.
func resolveHubBaseURL(c cubclient.Client) string {
	out, err := c.Run("context", "get", "-o", "json")
	if err == nil {
		var ctx struct {
			Coordinate struct {
				ServerURL string `json:"serverURL"`
			} `json:"coordinate"`
			ServerURL string `json:"serverURL"`
		}
		if json.Unmarshal([]byte(out), &ctx) == nil {
			u := strings.TrimSpace(ctx.Coordinate.ServerURL)
			if u == "" {
				u = strings.TrimSpace(ctx.ServerURL)
			}
			if u != "" {
				return strings.TrimRight(u, "/")
			}
		}
	}
	return "https://hub.confighub.com"
}

// buildConfigHubGUIURL returns the direct ConfigHub Web GUI URL for a waiting
// change order (or the spaces overview when base/name are empty).
func buildConfigHubGUIURL(hubBaseURL, baseSpace, orderName string) string {
	root := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	if root == "" {
		root = "https://hub.confighub.com"
	}
	if strings.TrimSpace(baseSpace) == "" {
		return root + "/spaces"
	}
	u := root + "/spaces/" + url.PathEscape(baseSpace)
	if strings.TrimSpace(orderName) != "" {
		u += "?changeorder=" + url.QueryEscape(orderName)
	}
	return u
}

func waitingOrderToView(w waitingOrder, hubBaseURL string) approveOrderView {
	w.mask()
	var diffs []string
	for j := range w.scope {
		diffs = append(diffs, w.shown(j)...)
	}
	if len(diffs) == 0 && len(w.proposes) > 0 {
		diffs = append(diffs, w.proposes...)
	}
	status := "waiting"
	switch {
	case w.refused():
		status = "refused"
	case w.settled():
		status = "settled"
	case w.blocked():
		status = "blocked"
	}
	targets := w.headedFor()
	if len(targets) == 0 {
		targets = append([]string(nil), w.scope...)
	}
	return approveOrderView{
		Ref:         w.base + "/" + w.name,
		Base:        w.base,
		Name:        w.name,
		Targets:     targets,
		Description: strings.TrimSpace(w.description),
		Created:     strings.TrimSpace(w.made),
		Diffs:       diffs,
		GUIURL:      buildConfigHubGUIURL(hubBaseURL, w.base, w.name),
		Status:      status,
	}
}

func defaultApproveUXActions(cub string, c cubclient.Client, defaultNote string) approveUXActions {
	hubURL := resolveHubBaseURL(c)
	return approveUXActions{
		list: func() ([]approveOrderView, error) {
			waiting, _, err := gatherWaiting(c)
			if err != nil {
				return nil, err
			}
			dir, _ := os.Getwd()
			if dir != "" {
				if scoped, _ := scopeWaiting(waiting, nil, dir); len(scoped) > 0 {
					waiting = scoped
				}
			}
			views := make([]approveOrderView, 0, len(waiting))
			for _, w := range waiting {
				views = append(views, waitingOrderToView(w, hubURL))
			}
			return views, nil
		},
		approve: func(ref, note string) error {
			why := strings.TrimSpace(note)
			if why == "" {
				why = defaultNote
			}
			_, err := approveOrder(cub, []string{ref, "--yes", "--note", why}, nil, "")
			return err
		},
		reject: func(ref, reason string) error {
			why := strings.TrimSpace(reason)
			if why == "" {
				why = "Rejected by owner via cub variant approve"
			}
			return refuse(cub, []string{ref, "--reason", why}, nil)
		},
		openGUI: openBrowserURL,
	}
}

// runApproveGUI opens (or prints) the ConfigHub Web GUI for waiting orders.
func runApproveGUI(out io.Writer, c cubclient.Client, names []string, noOpen bool) error {
	hubURL := resolveHubBaseURL(c)
	var targetURL string
	if len(names) == 1 && strings.Contains(names[0], "/") {
		parts := strings.SplitN(names[0], "/", 2)
		targetURL = buildConfigHubGUIURL(hubURL, parts[0], parts[1])
		fmt.Fprintf(out, "ConfigHub GUI: %s\n", targetURL)
	} else {
		waiting, _, err := gatherWaiting(c)
		if err != nil {
			targetURL = buildConfigHubGUIURL(hubURL, "", "")
			fmt.Fprintf(out, "ConfigHub GUI: %s\n", targetURL)
		} else if len(waiting) == 0 {
			targetURL = buildConfigHubGUIURL(hubURL, "", "")
			fmt.Fprintf(out, "Nothing is waiting. ConfigHub GUI: %s\n", targetURL)
		} else {
			for i, w := range waiting {
				v := waitingOrderToView(w, hubURL)
				fmt.Fprintf(out, "[%d/%d] %s -> %s\n      GUI: %s\n", i+1, len(waiting), v.Ref, strings.Join(v.Targets, ", "), v.GUIURL)
			}
			targetURL = buildConfigHubGUIURL(hubURL, waiting[0].base, waiting[0].name)
		}
	}
	if !noOpen {
		if err := openBrowserURL(targetURL); err != nil {
			fmt.Fprintf(out, "(Could not open browser automatically: %v)\n", err)
		}
	}
	return nil
}

// runApproveTUI walks through waiting change orders interactively with
// [a]pprove / [r]eject / [g]ui (ConfigHub GUI) / [s]kip / [q]uit.
func runApproveTUI(in io.Reader, out io.Writer, actions approveUXActions, defaultNote string, color bool) error {
	orders, err := actions.list()
	if err != nil {
		return err
	}
	if len(orders) == 0 {
		fmt.Fprintln(out, "Nothing is waiting for approval.")
		return nil
	}

	bold := func(s string) string {
		if !color {
			return s
		}
		return "\033[1m" + s + "\033[0m"
	}
	amber := func(s string) string {
		if !color {
			return s
		}
		return "\033[33m" + s + "\033[0m"
	}
	green := func(s string) string {
		if !color {
			return s
		}
		return "\033[32m" + s + "\033[0m"
	}
	red := func(s string) string {
		if !color {
			return s
		}
		return "\033[31m" + s + "\033[0m"
	}

	reader := bufio.NewReader(in)
	approvedCount, rejectedCount, skippedCount := 0, 0, 0

	for i, o := range orders {
		fmt.Fprintf(out, "\n%s %s -> %s\n",
			amber(fmt.Sprintf("[%d/%d]", i+1, len(orders))),
			bold(o.Ref),
			strings.Join(o.Targets, ", "),
		)
		if o.Description != "" {
			fmt.Fprintf(out, "  Reason:  %q\n", o.Description)
		}
		if o.Created != "" {
			fmt.Fprintf(out, "  Created: %s\n", o.Created)
		}
		if len(o.Diffs) > 0 {
			fmt.Fprintln(out, "  Changes:")
			for _, d := range o.Diffs {
				switch {
				case strings.HasPrefix(d, "-"):
					fmt.Fprintf(out, "    %s\n", red(d))
				case strings.HasPrefix(d, "+"):
					fmt.Fprintf(out, "    %s\n", green(d))
				default:
					fmt.Fprintf(out, "    %s\n", d)
				}
			}
		}
		fmt.Fprintf(out, "  GUI:     %s\n", o.GUIURL)

		for {
			fmt.Fprintf(out, "  [a]pprove  [r]eject  [g]ui (ConfigHub GUI)  [s]kip  [q]uit > ")
			line, readErr := reader.ReadString('\n')
			if readErr != nil && strings.TrimSpace(line) == "" {
				fmt.Fprintln(out, "\nStopped.")
				return nil
			}
			choice := strings.ToLower(strings.TrimSpace(line))
			switch choice {
			case "a", "approve":
				if err := actions.approve(o.Ref, defaultNote); err != nil {
					fmt.Fprintf(out, "  %s %v\n", red("error:"), err)
				} else {
					fmt.Fprintf(out, "  %s %s\n", green("approved:"), o.Ref)
					approvedCount++
				}
				goto nextOrder
			case "r", "reject":
				fmt.Fprintf(out, "  Rejection reason (shown to agent): ")
				reasonLine, _ := reader.ReadString('\n')
				reason := strings.TrimSpace(reasonLine)
				if reason == "" {
					reason = "Rejected in cub variant approve TUI"
				}
				if err := actions.reject(o.Ref, reason); err != nil {
					fmt.Fprintf(out, "  %s %v\n", red("error:"), err)
				} else {
					fmt.Fprintf(out, "  %s %s (%s)\n", amber("rejected:"), o.Ref, reason)
					rejectedCount++
				}
				goto nextOrder
			case "g", "gui":
				fmt.Fprintf(out, "  Opening ConfigHub GUI: %s\n", o.GUIURL)
				if actions.openGUI != nil {
					if err := actions.openGUI(o.GUIURL); err != nil {
						fmt.Fprintf(out, "  (Open manually: %s)\n", o.GUIURL)
					}
				}
				// Stay on this order so the user can approve here or skip/quit after reviewing in GUI.
			case "s", "skip", "":
				skippedCount++
				goto nextOrder
			case "q", "quit":
				fmt.Fprintf(out, "\nSummary: %d approved, %d rejected, %d skipped.\n", approvedCount, rejectedCount, skippedCount)
				return nil
			default:
				fmt.Fprintln(out, "  Enter a, r, g, s, or q.")
			}
		}
	nextOrder:
	}
	fmt.Fprintf(out, "\nSummary: %d approved, %d rejected, %d skipped.\n", approvedCount, rejectedCount, skippedCount)
	return nil
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func newApproveWebHandler(actions approveUXActions, csrfToken, hubBaseURL string) http.Handler {
	var mu sync.Mutex
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		orders, err := actions.list()
		if err != nil {
			http.Error(w, "failed to load waiting orders: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, renderApproveWebHTML(orders, csrfToken, buildConfigHubGUIURL(hubBaseURL, "", "")))
	})

	mux.HandleFunc("/api/waiting", func(w http.ResponseWriter, r *http.Request) {
		orders, err := actions.list()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"orders": orders})
	})

	checkCSRF := func(r *http.Request) bool {
		got := r.Header.Get("X-CSRF-Token")
		return len(got) == len(csrfToken) && subtle.ConstantTimeCompare([]byte(got), []byte(csrfToken)) == 1
	}

	mux.HandleFunc("/api/approve", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !checkCSRF(r) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		var req struct {
			Ref  string `json:"ref"`
			Note string `json:"note"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil || strings.TrimSpace(req.Ref) == "" {
			http.Error(w, "missing ref", http.StatusBadRequest)
			return
		}
		mu.Lock()
		err := actions.approve(strings.TrimSpace(req.Ref), strings.TrimSpace(req.Note))
		mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ref": req.Ref, "action": "approved"})
	})

	mux.HandleFunc("/api/reject", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !checkCSRF(r) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		var req struct {
			Ref    string `json:"ref"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil || strings.TrimSpace(req.Ref) == "" {
			http.Error(w, "missing ref", http.StatusBadRequest)
			return
		}
		mu.Lock()
		err := actions.reject(strings.TrimSpace(req.Ref), strings.TrimSpace(req.Reason))
		mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ref": req.Ref, "action": "rejected"})
	})

	return mux
}

func renderApproveWebHTML(orders []approveOrderView, csrfToken, guiRootURL string) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ConfigHub Approval Inbox</title>
<style>
:root{--paper:#fff;--warm:#f5f4ef;--obs:#171614;--ink:#171614;--muted:#57534e;--accent:#b83b04;--amber:#e6a817;--rule:#e5e2dc;--ok:#15803d;--sans:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;--mono:ui-monospace,SFMono-Regular,Menlo,monospace}
*{box-sizing:border-box}body{margin:0;background:var(--paper);color:var(--ink);font:15px/1.55 var(--sans);-webkit-font-smoothing:antialiased}
.sheet{max-width:740px;margin:0 auto;padding:24px 18px 64px}
.mast{display:flex;align-items:center;justify-content:space-between;padding-bottom:14px;margin-bottom:24px;border-bottom:2px solid var(--ink);font-family:var(--mono);font-size:12px;letter-spacing:.08em;text-transform:uppercase}
.mast a{color:var(--accent);text-decoration:none}
h1{font-size:28px;line-height:1.12;letter-spacing:-.025em;margin:0 0 8px}
.sub{color:var(--muted);margin:0 0 24px;font-size:14px}
.card{border:1px solid var(--rule);border-top:2px solid var(--ink);padding:16px 18px;margin-bottom:18px;background:var(--paper)}
.meta{font-family:var(--mono);font-size:11px;letter-spacing:.06em;text-transform:uppercase;color:var(--accent);margin:0 0 6px}
.ref{font-family:var(--mono);font-size:16px;font-weight:700;margin:0 0 8px}
.why{background:var(--warm);border-left:3px solid var(--accent);padding:8px 12px;margin:0 0 12px;font-size:14px}
pre{margin:0 0 14px;background:var(--obs);color:#faf8f5;padding:12px 14px;font:12.5px/1.55 var(--mono);overflow-x:auto;white-space:pre-wrap}
.actions{display:flex;flex-wrap:wrap;gap:8px;align-items:center}
button,.gui-link{font-family:var(--mono);font-size:12px;letter-spacing:.04em;padding:9px 14px;cursor:pointer;text-decoration:none;border:1px solid var(--ink)}
.btn-approve{background:var(--obs);color:#faf8f5}
.btn-reject{background:var(--paper);color:var(--accent);border-color:var(--accent)}
.gui-link{background:var(--warm);color:var(--ink);border-color:var(--rule);margin-left:auto}
.reason-in{width:100%;margin-top:8px;padding:8px 10px;border:1px solid var(--rule);font:13px var(--sans)}
.empty{background:var(--warm);padding:24px;border:1px solid var(--rule);font-size:15px}
.status{font-family:var(--mono);font-size:12px;margin-top:10px;color:var(--ok)}
</style></head><body><main class="sheet">
<header class="mast"><span>CONFIGHUB · APPROVAL INBOX</span><a href="`)
	b.WriteString(html.EscapeString(guiRootURL))
	b.WriteString(`" target="_blank" rel="noopener">Open ConfigHub GUI ↗</a></header>
<h1>Waiting for your approval</h1>
<p class="sub">Owner-authenticated 1-tap inbox (localhost / Tailscale). Approve or reject below, or inspect in ConfigHub GUI.</p>`)

	if len(orders) == 0 {
		b.WriteString(`<div class="empty">Nothing is waiting for approval.</div>`)
	}
	for _, o := range orders {
		b.WriteString(`<article class="card" data-ref="`)
		b.WriteString(html.EscapeString(o.Ref))
		b.WriteString(`"><p class="meta">TARGETS: `)
		b.WriteString(html.EscapeString(strings.Join(o.Targets, ", ")))
		if o.Created != "" {
			b.WriteString(" · ")
			b.WriteString(html.EscapeString(o.Created))
		}
		b.WriteString(`</p><p class="ref">`)
		b.WriteString(html.EscapeString(o.Ref))
		b.WriteString(`</p>`)
		if o.Description != "" {
			b.WriteString(`<div class="why"><strong>Why:</strong> `)
			b.WriteString(html.EscapeString(o.Description))
			b.WriteString(`</div>`)
		}
		if len(o.Diffs) > 0 {
			b.WriteString(`<pre>`)
			b.WriteString(html.EscapeString(strings.Join(o.Diffs, "\n")))
			b.WriteString(`</pre>`)
		}
		b.WriteString(`<div class="actions"><button class="btn-approve" type="button" onclick="act(this,'approve')">Approve</button><button class="btn-reject" type="button" onclick="act(this,'reject')">Reject</button><a class="gui-link" href="`)
		b.WriteString(html.EscapeString(o.GUIURL))
		b.WriteString(`" target="_blank" rel="noopener">Open in ConfigHub GUI ↗</a></div>`)
		b.WriteString(`<input class="reason-in" type="text" placeholder="Optional note / rejection reason…"><div class="status"></div></article>`)
	}

	b.WriteString(`<script>const CSRF=`)
	b.WriteString(fmt.Sprintf("%q", csrfToken))
	b.WriteString(`;
async function act(btn, kind){
  const card = btn.closest('.card');
  const ref = card.getAttribute('data-ref');
  const note = card.querySelector('.reason-in').value.trim();
  const st = card.querySelector('.status');
  st.textContent = kind === 'approve' ? 'Approving…' : 'Rejecting…';
  const body = kind === 'approve' ? {ref, note} : {ref, reason: note || 'Rejected in Approval Inbox'};
  const res = await fetch('/api/' + kind, {
    method: 'POST',
    headers: {'Content-Type': 'application/json', 'X-CSRF-Token': CSRF},
    body: JSON.stringify(body)
  });
  if (!res.ok) { st.style.color = '#b83b04'; st.textContent = 'Error: ' + (await res.text()); return; }
  st.style.color = '#15803d';
  st.textContent = kind === 'approve' ? '✓ Approved & promoted' : '✗ Rejected';
  card.querySelectorAll('button').forEach(x => x.disabled = true);
}
</script></main></body></html>`)
	return b.String()
}

// runApproveWeb starts the local/Tailscale Vo 1-tap Approval Inbox HTTP server.
func runApproveWeb(out io.Writer, c cubclient.Client, actions approveUXActions, bindAddr string, noOpen bool) error {
	if strings.TrimSpace(bindAddr) == "" {
		bindAddr = "127.0.0.1:8787"
	}
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return fmt.Errorf("approve --web: listen %s: %w", bindAddr, err)
	}
	csrf := randomHexToken(24)
	hubURL := resolveHubBaseURL(c)
	srv := &http.Server{
		Handler:           newApproveWebHandler(actions, csrf, hubURL),
		ReadHeaderTimeout: 10 * time.Second,
	}
	displayURL := "http://" + ln.Addr().String()
	if strings.HasPrefix(ln.Addr().String(), "[::]:") || strings.HasPrefix(ln.Addr().String(), "0.0.0.0:") {
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		displayURL = "http://127.0.0.1:" + port
	}
	fmt.Fprintf(out, "ConfigHub Approval Inbox listening on %s (Ctrl-C to stop)\n", displayURL)
	fmt.Fprintf(out, "ConfigHub Web GUI: %s\n", buildConfigHubGUIURL(hubURL, "", ""))
	if !noOpen {
		_ = openBrowserURL(displayURL)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
