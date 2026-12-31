package journal

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
)

// DefaultActiveSessionTTL is the freshness window within which a cross-harness
// active-session marker is treated as live for automatic CONFIGHUB_AGENT
// attribution across Claude Code, Codex CLI, and Google Antigravity.
const DefaultActiveSessionTTL = 15 * time.Second

// ActiveSession records the most recent coding-agent session active in a
// project folder so any harness — including Codex CLI and Google Antigravity,
// which do not expose Claude Code's CLAUDE_ENV_FILE — provides consistent
// informational return-address provenance (`<harness>-<host>-<short-id>` plus
// full `session_id` and `cwd`).
type ActiveSession struct {
	Agent     string    `json:"agent"`
	Harness   string    `json:"harness"`
	Host      string    `json:"host"`
	SessionID string    `json:"session_id,omitempty"`
	Cwd       string    `json:"cwd"`
	Explicit  bool      `json:"explicit,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

func harnessName(codex, agy bool) string {
	switch {
	case agy:
		return "agy"
	case codex:
		return "codex"
	default:
		return "claude"
	}
}

func activeSessionDir() string {
	return filepath.Join(filepath.Dir(Dir()), "active-session")
}

// ActiveSessionPath returns the marker file path for the project containing cwd.
func ActiveSessionPath(cwd string) string {
	project := Project(cwd)
	if project == "" {
		project = cwd
	}
	return filepath.Join(activeSessionDir(), key(project)+".json")
}

// RecordActiveSession writes the active coding-agent session marker atomically
// (mode 0600) for the project containing cwd. If CONFIGHUB_AGENT is explicitly
// set in the environment, it is preserved verbatim with Explicit=true.
func RecordActiveSession(cwd, harness, sessionID string, now time.Time) (ActiveSession, error) {
	if strings.TrimSpace(cwd) == "" {
		return ActiveSession{}, nil
	}
	project := Project(cwd)
	if project == "" {
		project = cwd
	}
	host, _ := sessionHostname()
	if short, _, ok := strings.Cut(host, "."); ok {
		host = short
	}
	host = sanitizeIdentityToken(host, 24)
	if host == "" {
		host = "local"
	}
	h := sanitizeIdentityToken(harness, 16)
	if h == "" {
		h = "agent"
	}

	explicit := strings.TrimSpace(os.Getenv("CONFIGHUB_AGENT"))
	agent := explicit
	isExplicit := explicit != ""
	if !isExplicit {
		agent = defaultAgentIdentity(h, host, sessionID)
	}

	rec := ActiveSession{
		Agent:     agent,
		Harness:   h,
		Host:      host,
		SessionID: strings.TrimSpace(sessionID),
		Cwd:       cwd,
		Explicit:  isExplicit,
		UpdatedAt: now.UTC(),
	}
	path := ActiveSessionPath(project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return ActiveSession{}, err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return ActiveSession{}, err
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return ActiveSession{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return ActiveSession{}, err
	}
	return rec, nil
}

// ReadActiveSession reads the active-session marker for cwd. If maxAge > 0 and
// the marker is older than maxAge relative to now, it returns (zero, false).
func ReadActiveSession(cwd string, maxAge time.Duration, now time.Time) (ActiveSession, bool) {
	if strings.TrimSpace(cwd) == "" {
		return ActiveSession{}, false
	}
	b, err := os.ReadFile(ActiveSessionPath(cwd))
	if err != nil {
		return ActiveSession{}, false
	}
	var rec ActiveSession
	if err := json.Unmarshal(b, &rec); err != nil || rec.Agent == "" {
		return ActiveSession{}, false
	}
	if maxAge > 0 && !rec.UpdatedAt.IsZero() && now.UTC().Sub(rec.UpdatedAt) > maxAge {
		return ActiveSession{}, false
	}
	return rec, true
}

type agentStatusReport struct {
	Active             bool           `json:"active"`
	HooksState         string         `json:"hooks_state"`
	CodexHooksVerified *bool          `json:"codex_hooks_verified,omitempty"`
	Halted             bool           `json:"halted"`
	Space              string         `json:"space"`
	SpaceScope    string         `json:"space_scope"`
	WiredClients  []string       `json:"wired_clients,omitempty"`
	Agent         string         `json:"agent"`
	AgentSource   string         `json:"agent_source"`
	SessionID     string         `json:"session_id,omitempty"`
	Project       string         `json:"project"`
	Mode          string         `json:"mode"`
	AdoptedApp    string         `json:"adopted_app,omitempty"`
	ProfileConfig string         `json:"profile_config,omitempty"`
	ProfileCtx    string         `json:"profile_context,omitempty"`
	LedgerDir     string         `json:"ledger_dir"`
	MarkerPath    string         `json:"marker_path"`
	ActiveSession *ActiveSession `json:"active_session,omitempty"`
	MarkerFresh   bool           `json:"marker_fresh"`
}

// AgentStatus implements `cub agent status [--dir DIR] [--json]`: a read-only,
// zero-network transparency view of the active agent identity, cross-harness
// session marker, scoped profile, and local ledger for the current project.
func AgentStatus(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("agent status", flag.ContinueOnError)
	fs.SetOutput(w)
	dir := fs.String("dir", "", "project directory to inspect (defaults to current directory)")
	asJSON := fs.Bool("json", false, "output JSON")
	maxAge := fs.Duration("max-age", DefaultActiveSessionTTL, "freshness window for the active-session marker")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cwd := strings.TrimSpace(*dir)
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	project := Project(cwd)
	if project == "" {
		project = cwd
	}
	adopted := AdoptedName(project)
	mode := "Zero Hub mode"
	if adopted != "" {
		mode = "Adopted (" + adopted + ")"
	}
	profCfg, profCtx := RegisteredAgentSession(cwd)
	markerPath := ActiveSessionPath(project)
	ledgerDir := filepath.Join(Dir(), key(project))

	rec, hasMarker := ReadActiveSession(project, 0, now)
	fresh := false
	if hasMarker {
		fresh = *maxAge <= 0 || rec.UpdatedAt.IsZero() || now.Sub(rec.UpdatedAt) <= *maxAge
	}

	envAgent := strings.TrimSpace(os.Getenv("CONFIGHUB_AGENT"))
	envSession := strings.TrimSpace(os.Getenv("CONFIGHUB_SESSION_ID"))

	wired := WiredClients()
	halted := haltFileExists()
	codexWired := false
	for _, c := range wired {
		if c == "Codex CLI" {
			codexWired = true
		}
	}
	codexVerified := CodexHooksVerified(project)
	onlyUnapprovedCodex := codexWired && len(wired) == 1 && !codexVerified && envSession == "" && !fresh
	active := !halted && !onlyUnapprovedCodex && (len(wired) > 0 || envSession != "" || fresh)
	hooksState := "off"
	switch {
	case halted:
		hooksState = "halted"
	case onlyUnapprovedCodex:
		hooksState = "installed_pending_approval"
	case active:
		hooksState = "active"
	}
	spaceName, spaceScope := SpaceScopeSummary(project)

	report := agentStatusReport{
		Active:        active,
		HooksState:    hooksState,
		Halted:        halted,
		Space:         spaceName,
		SpaceScope:    spaceScope,
		WiredClients:  wired,
		Project:       project,
		Mode:          mode,
		AdoptedApp:    adopted,
		ProfileConfig: profCfg,
		ProfileCtx:    profCtx,
		LedgerDir:     ledgerDir,
		MarkerPath:    markerPath,
		MarkerFresh:   fresh,
	}
	if codexWired {
		v := codexVerified
		report.CodexHooksVerified = &v
	}
	if hasMarker {
		c := rec
		report.ActiveSession = &c
	}

	switch {
	case envAgent != "":
		report.Agent = envAgent
		report.AgentSource = "explicit CONFIGHUB_AGENT"
		report.SessionID = envSession
		if report.SessionID == "" && hasMarker {
			report.SessionID = rec.SessionID
		}
	case hasMarker && fresh:
		report.Agent = rec.Agent
		report.AgentSource = fmt.Sprintf("active session (%s, %s ago)", rec.Harness, now.Sub(rec.UpdatedAt).Truncate(time.Second))
		report.SessionID = rec.SessionID
	case hasMarker:
		report.Agent = rec.Agent
		report.AgentSource = fmt.Sprintf("last session (%s, stale %s ago)", rec.Harness, now.Sub(rec.UpdatedAt).Truncate(time.Second))
		report.SessionID = rec.SessionID
	default:
		host, _ := sessionHostname()
		report.Agent = defaultAgentIdentity("agent", host, envSession)
		report.AgentSource = "default — no active session marker yet"
		report.SessionID = envSession
	}

	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}

	color := card.UseColor(w)
	switch {
	case report.Halted:
		fmt.Fprintf(w, "status:   %s · Space: %s (~/.confighub/halt active — run 'cub agent resume')\n", card.BadgeHalted(color), report.Space)
	case report.Active:
		detail := "session-scoped"
		if len(report.WiredClients) > 0 {
			detail = strings.Join(report.WiredClients, ", ")
		}
		fmt.Fprintf(w, "status:   %s · Space: %s (%s · %s)\n", card.BadgeOn(color), report.Space, report.SpaceScope, detail)
	default:
		fmt.Fprintf(w, "status:   %s · not recording (run 'cub agent setup' or 'cub agent claude --space %s')\n", card.BadgeOff(color), report.Space)
	}
	fmt.Fprintf(w, "agent:    %s (%s)\n", report.Agent, report.AgentSource)
	if report.SessionID != "" {
		fmt.Fprintf(w, "session:  %s\n", report.SessionID)
	}
	fmt.Fprintf(w, "project:  %s [%s]\n", report.Project, report.Mode)
	if report.ProfileConfig != "" {
		fmt.Fprintf(w, "profile:  %s (context %s)\n", report.ProfileConfig, report.ProfileCtx)
	} else {
		fmt.Fprintf(w, "profile:  none (Zero Hub or user credentials)\n")
	}
	fmt.Fprintf(w, "ledger:   %s\n", report.LedgerDir)
	fmt.Fprintf(w, "marker:   %s\n", report.MarkerPath)
	return nil
}
