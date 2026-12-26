package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PreviewStatusFunc returns read-only status text for previews in dir.
type PreviewStatusFunc func(dir string) (bool, string, error)

// MCPConfig configures the strictly read-only local stdio MCP server.
type MCPConfig struct {
	Version       string
	PreviewStatus PreviewStatusFunc
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type mcpToolDef struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	InputSchema map[string]any     `json:"inputSchema"`
	Annotations mcpToolAnnotations `json:"annotations"`
}

type mcpToolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// ServeMCP runs a zero-server, strictly read-only JSON-RPC 2.0 MCP server over
// r/w exposing exactly five safe inspection tools:
//   - repo_fit_check (filenames only; never reads .env* or secrets)
//   - config_why
//   - config_changes
//   - preview_status
//   - available_connections (metadata only; never resolves secrets)
func ServeMCP(args []string, r io.Reader, w io.Writer, cfg MCPConfig) error {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			fmt.Fprintln(w, "usage: confighub agent mcp\n\nStarts a strictly read-only local stdio MCP server (JSON-RPC 2.0) exposing:\n  repo_fit_check, config_why, config_changes, preview_status, available_connections")
			return nil
		}
		return fmt.Errorf("unknown flag %q; see confighub agent mcp --help", a)
	}
	if cfg.Version == "" {
		cfg.Version = "0.99.66"
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(mcpResponse{
				JSONRPC: "2.0",
				Error:   &mcpError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}
		// Notifications have no id and expect no reply.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := dispatchMCP(req, cfg)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func dispatchMCP(req mcpRequest, cfg MCPConfig) mcpResponse {
	switch req.Method {
	case "initialize":
		return mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{
					"name":    "confighub-agent-mcp",
					"version": cfg.Version,
				},
			},
		}
	case "ping":
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": readOnlyMCPTools()}}
	case "tools/call":
		var params mcpToolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &mcpError{Code: -32602, Message: "invalid params: " + err.Error()},
			}
		}
		res, rpcErr := callReadOnlyMCPTool(params, cfg)
		if rpcErr != nil {
			return mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
		}
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	default:
		return mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &mcpError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func readOnlyMCPTools() []mcpToolDef {
	ro := mcpToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   false,
	}
	return []mcpToolDef{
		{
			Name:        "repo_fit_check",
			Description: "Inspect top-level and config filenames only (never reads .env* or secrets) to identify three ConfigHub opportunities across Apps, Access, and Agents plus the quickest local win.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{"type": "string", "description": "Repository directory (defaults to current working directory)."},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "config_why",
			Description: "Return recorded change history and reasons for a single configuration setting key.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"key"},
				"properties": map[string]any{
					"key":  map[string]any{"type": "string", "description": "Setting key name or suffix (e.g. LATE_ORDER_HOURS or replicas)."},
					"dir":  map[string]any{"type": "string", "description": "Repository directory (defaults to current working directory)."},
					"repo": map[string]any{"type": "boolean", "description": "Read only committed repository records instead of local machine history."},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "config_changes",
			Description: "Return a bounded structured JSON summary of recorded agent configuration changes in a repository.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir":     map[string]any{"type": "string", "description": "Repository directory (defaults to current working directory)."},
					"session": map[string]any{"type": "string", "description": "Optional session ID prefix filter."},
					"limit":   map[string]any{"type": "integer", "description": "Maximum number of change entries to return (default 20)."},
					"repo":    map[string]any{"type": "boolean", "description": "Read only committed repository records."},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "preview_status",
			Description: "Inspect read-only status of any attached ConfigHub app and running local previews in a directory.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{"type": "string", "description": "Repository directory (defaults to current working directory)."},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "available_connections",
			Description: "Return strictly non-secret metadata from .confighub/connections.yaml (service, environment, mode, env_var, secret_ref_kind, api_base_origin, has_webhook). Never resolves credentials or returns full webhook/API paths.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir":  map[string]any{"type": "string", "description": "Repository directory (defaults to current working directory)."},
					"path": map[string]any{"type": "string", "description": "Optional explicit path to connections.yaml."},
				},
			},
			Annotations: ro,
		},
	}
}

func callReadOnlyMCPTool(params mcpToolCallParams, cfg MCPConfig) (map[string]any, *mcpError) {
	dir := resolveMCPDir(stringArg(params.Arguments, "dir"))
	switch params.Name {
	case "repo_fit_check":
		res, err := runMCPRepoFitCheck(dir)
		return mcpToolResult(res, err), nil

	case "config_why":
		key := strings.TrimSpace(stringArg(params.Arguments, "key"))
		if key == "" {
			return nil, &mcpError{Code: -32602, Message: "config_why requires a non-empty 'key' argument"}
		}
		text, err := readChangesEnvelopeReadOnly(dir, key, "", 0, boolArg(params.Arguments, "repo"))
		if err != nil {
			return mcpToolResult(nil, err), nil
		}
		return mcpTextResult(text, false), nil

	case "config_changes":
		limit := intArg(params.Arguments, "limit", 20)
		if limit <= 0 {
			limit = 20
		}
		text, err := readChangesEnvelopeReadOnly(dir, "", strings.TrimSpace(stringArg(params.Arguments, "session")), limit, boolArg(params.Arguments, "repo"))
		if err != nil {
			return mcpToolResult(nil, err), nil
		}
		return mcpTextResult(text, false), nil

	case "preview_status":
		res, err := runMCPPreviewStatus(dir, cfg.PreviewStatus)
		return mcpToolResult(res, err), nil

	case "available_connections":
		explicitPath := strings.TrimSpace(stringArg(params.Arguments, "path"))
		items, err := AvailableConnections(dir, explicitPath)
		if err != nil {
			return mcpToolResult(nil, err), nil
		}
		return mcpToolResult(map[string]any{
			"dir":             dir,
			"count":           len(items),
			"metadata_only":   true,
			"secrets_read":    0,
			"connections":     items,
		}, nil), nil

	default:
		return nil, &mcpError{Code: -32602, Message: "unknown tool: " + params.Name}
	}
}

// readChangesEnvelopeReadOnly reads recorded changes directly from disk without
// triggering backfill writes or CountFlow usage-counter writes.
func readChangesEnvelopeReadOnly(dir, why, sessionPrefix string, limit int, repoOnly bool) (string, error) {
	project := Project(dir)
	list := records(project, repoOnly)
	var sets [][]Entry
	var ids []string
	for _, s := range list {
		if sessionPrefix != "" && !strings.HasPrefix(s.id, sessionPrefix) {
			continue
		}
		sets = append(sets, s.entries)
		ids = append(ids, s.id)
	}
	var out bytes.Buffer
	if err := writeChangesEnvelope(&out, io.Discard, project, why, ids, sets, limit, true); err != nil {
		return "", err
	}
	return out.String(), nil
}

func runMCPRepoFitCheck(dir string) (map[string]any, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("list directory %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)

	has := make(map[string]bool, len(names))
	var configFiles []string
	for _, name := range names {
		lower := strings.ToLower(name)
		has[lower] = true
		switch {
		case strings.HasPrefix(lower, ".env"):
			configFiles = append(configFiles, name)
		case lower == "app-config.json" || lower == "vercel.json" || lower == "fly.toml" || lower == "procfile" ||
			lower == "docker-compose.yml" || lower == "docker-compose.yaml" || lower == "dockerfile" ||
			lower == "chart.yaml" || lower == "values.yaml" || lower == "kustomization.yaml" ||
			lower == "config" || lower == "k8s" || lower == "helm" || lower == "argocd" || lower == "flux":
			configFiles = append(configFiles, name)
		}
	}
	// Check .confighub/connections.yaml presence without reading secret values.
	hasConnections := false
	if _, statErr := os.Stat(filepath.Join(dir, DefaultConnectionsRelPath)); statErr == nil {
		hasConnections = true
		configFiles = append(configFiles, DefaultConnectionsRelPath)
	}
	_, isAttached := ReadAdoptedNote(dir)

	var appOpp, accessOpp, agentOpp, quickest string
	switch {
	case has["chart.yaml"] || has["argocd"] || has["flux"] || has["k8s"] || has["helm"]:
		appOpp = "Inventory Helm/GitOps workloads read-only (/cub:inventory) and track values diffs without cluster credentials."
		accessOpp = "Gate production GitOps promotion on human approval (cub variant approve --change-order) rather than raw kubectl apply."
		agentOpp = "Stop coding agents from silently reverting values.yaml/manifests across sessions and export redacted PR notes."
		quickest = "Enable local Zero Hub config recall and export a redacted PR note (cub agent changes --export-md diff.md)."
	case has["vercel.json"] || has["fly.toml"] || has["procfile"]:
		appOpp = "Separate staging and live settings and compare rule changes in named previews (cub agent preview --try)."
		accessOpp = "Share working test-mode staging access via capped in-memory proxies (cub agent share --mode test --proxy --approve-wait) without pasting .env in Slack."
		agentOpp = "Hold silent config undos and direct production host commands pre-write across Claude Code, Codex CLI, and Antigravity."
		quickest = "Enable local Zero Hub hooks to record and protect your app config file changes before adding a Hub."
	case len(configFiles) > 0:
		appOpp = "Track runtime settings in " + configFiles[0] + " and compare changes in isolated previews without breaking the working copy."
		accessOpp = "Keep test keys out of Slack and disk with revocable test-mode proxies (cub agent share --mode test --proxy --approve-wait)."
		agentOpp = "Remember why each setting changed across fresh chats and share zero-install PR review notes."
		quickest = "Enable local Zero Hub hooks to record and protect changes to " + configFiles[0] + "."
	default:
		appOpp = "No configuration or deployment surface detected in top-level filenames; you can skip ConfigHub for now."
		accessOpp = "No service configuration files detected."
		agentOpp = "Local recall becomes useful once you add app-config.json, .env.example, or host config files."
		quickest = "Skip installation for now, or add app-config.json when you introduce runtime settings."
	}

	return map[string]any{
		"dir":                dir,
		"detected_files":     configFiles,
		"attached":           isAttached,
		"has_connections":    hasConnections,
		"secret_files_read":  0,
		"app_opportunity":    appOpp,
		"access_opportunity": accessOpp,
		"agent_opportunity":  agentOpp,
		"quickest_win":       quickest,
		"hooks_only_uninstall": map[string]string{
			"claude_code":        "claude plugin uninstall cub@confighub (or cub agent setup --remove)",
			"codex_cli":          "cub agent setup --remove",
			"google_antigravity": "cub agent setup --remove",
		},
	}, nil
}

func runMCPPreviewStatus(dir string, fn PreviewStatusFunc) (map[string]any, error) {
	note, attached := ReadAdoptedNote(dir)
	res := map[string]any{
		"dir":      dir,
		"attached": attached,
		"app":      note.Name,
		"status":   "no running preview registered for this directory",
	}
	if fn != nil {
		handled, out, err := fn(dir)
		if err != nil {
			res["status"] = err.Error()
			return res, nil
		}
		if handled && strings.TrimSpace(out) != "" {
			res["status"] = strings.TrimSpace(out)
		}
	}
	return res, nil
}

func mcpToolResult(payload any, err error) map[string]any {
	if err != nil {
		return mcpTextResult(err.Error(), true)
	}
	raw, mErr := json.MarshalIndent(payload, "", "  ")
	if mErr != nil {
		return mcpTextResult(mErr.Error(), true)
	}
	return mcpTextResult(string(raw), false)
}

func mcpTextResult(text string, isError bool) map[string]any {
	out := map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": text},
		},
	}
	if isError {
		out["isError"] = true
	}
	return out
}

func resolveMCPDir(raw string) string {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

func stringArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func boolArg(args map[string]any, key string) bool {
	if args == nil {
		return false
	}
	if v, ok := args[key].(bool); ok {
		return v
	}
	return false
}

func intArg(args map[string]any, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return fallback
	}
}
