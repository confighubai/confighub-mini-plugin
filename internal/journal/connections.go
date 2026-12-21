package journal

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConnectionsFile models a declarative `.confighub/connections.yaml` manifest
// separating non-secret routing/mode per environment from secret references.
type ConnectionsFile struct {
	App         string                              `yaml:"app" json:"app"`
	Connections map[string]DeclarativeConnectionSpec `yaml:"connections" json:"connections"`
}

// DeclarativeConnectionSpec holds per-environment bindings for one service
// (for example, `stripe`, `supabase`, `openai`).
type DeclarativeConnectionSpec struct {
	Environments map[string]ConnectionEnvSpec `yaml:"environments" json:"environments"`
}

// ConnectionEnvSpec configures one environment of a declarative ServiceConnection.
type ConnectionEnvSpec struct {
	Mode            string `yaml:"mode" json:"mode"`
	SecretRef       string `yaml:"secret_ref" json:"secret_ref"`
	EnvVar          string `yaml:"env_var,omitempty" json:"env_var,omitempty"`
	APIBase         string `yaml:"api_base,omitempty" json:"api_base,omitempty"`
	WebhookEndpoint string `yaml:"webhook_endpoint,omitempty" json:"webhook_endpoint,omitempty"`
}

// DefaultConnectionsRelPath is the conventional project-relative path checked
// automatically by `confighub mini exec`.
const DefaultConnectionsRelPath = ".confighub/connections.yaml"

// loadDeclarativeConnections reads `.confighub/connections.yaml` (or an explicit
// path) and extracts ServiceConnection entries matching envName. If defaultPath
// is false and path does not exist, an error is returned; if using the default
// path and the file is absent, nil connections are returned without error.
func loadDeclarativeConnections(project, explicitPath, envName string) (string, []ServiceConnection, error) {
	path := explicitPath
	isDefault := false
	if path == "" {
		path = filepath.Join(project, DefaultConnectionsRelPath)
		isDefault = true
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(project, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if isDefault && os.IsNotExist(err) {
			return "", nil, nil
		}
		return "", nil, fmt.Errorf("read connections file %s: %w", path, err)
	}
	var cfg ConnectionsFile
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return "", nil, fmt.Errorf("parse connections file %s: %w", path, err)
	}

	envKey := strings.ToLower(strings.TrimSpace(envName))
	if envKey == "" {
		envKey = "sandbox"
	}

	names := make([]string, 0, len(cfg.Connections))
	for name := range cfg.Connections {
		names = append(names, name)
	}
	sort.Strings(names)

	var out []ServiceConnection
	for _, name := range names {
		spec := cfg.Connections[name]
		envSpec, ok := lookupEnvSpec(spec.Environments, envKey)
		if !ok {
			continue
		}
		if strings.TrimSpace(envSpec.Mode) == "" || strings.TrimSpace(envSpec.SecretRef) == "" {
			return "", nil, fmt.Errorf("connection %q env %q in %s must specify both mode and secret_ref", name, envKey, path)
		}
		rawSpec := fmt.Sprintf("%s=%s:%s", name, strings.TrimSpace(envSpec.Mode), strings.TrimSpace(envSpec.SecretRef))
		conn, err := parseServiceConnection(rawSpec)
		if err != nil {
			return "", nil, fmt.Errorf("connection %q env %q in %s: %w", name, envKey, path, err)
		}
		if v := strings.TrimSpace(envSpec.EnvVar); v != "" {
			if strings.ContainsAny(v, "= \t\r\n") {
				return "", nil, fmt.Errorf("connection %q env %q env_var %q contains invalid characters", name, envKey, v)
			}
			conn.EnvVar = v
		} else if conn.EnvVar == "" {
			conn.EnvVar = defaultConnectionEnvVar(name)
		}
		conn.APIBase = strings.TrimSpace(envSpec.APIBase)
		conn.WebhookEndpoint = strings.TrimSpace(envSpec.WebhookEndpoint)
		conn.Source = filepath.Base(path)
		out = append(out, conn)
	}
	return strings.TrimSpace(cfg.App), out, nil
}

func lookupEnvSpec(envs map[string]ConnectionEnvSpec, want string) (ConnectionEnvSpec, bool) {
	if len(envs) == 0 {
		return ConnectionEnvSpec{}, false
	}
	if spec, ok := envs[want]; ok {
		return spec, true
	}
	for k, spec := range envs {
		if strings.EqualFold(strings.TrimSpace(k), want) {
			return spec, true
		}
	}
	return ConnectionEnvSpec{}, false
}

func defaultConnectionEnvVar(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	clean := strings.Trim(b.String(), "_")
	if clean == "" {
		clean = "SERVICE"
	}
	return clean + "_API_KEY"
}

func mergeServiceConnections(base, override []ServiceConnection) []ServiceConnection {
	if len(base) == 0 {
		return override
	}
	if len(override) == 0 {
		return base
	}
	byName := make(map[string]ServiceConnection, len(base)+len(override))
	order := make([]string, 0, len(base)+len(override))
	for _, c := range base {
		k := strings.ToLower(c.Name)
		if _, exists := byName[k]; !exists {
			order = append(order, k)
		}
		byName[k] = c
	}
	for _, c := range override {
		k := strings.ToLower(c.Name)
		if _, exists := byName[k]; !exists {
			order = append(order, k)
		}
		byName[k] = c
	}
	out := make([]ServiceConnection, 0, len(order))
	for _, k := range order {
		out = append(out, byName[k])
	}
	return out
}

// resolveExternalSecret resolves `1password://vault/item/field` via `op read`
// and `vault://path#field` via `vault kv get`. Secrets are returned strictly in
// memory and never logged or persisted.
func resolveExternalSecret(conn ServiceConnection) (string, error) {
	switch conn.Scheme {
	case "1password":
		ref := "op://" + conn.Target
		var stdout, stderr bytes.Buffer
		cmd := exec.Command("op", "read", "--no-newline", ref)
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return "", fmt.Errorf("service connection %q (1password://): op read failed: %s", conn.Name, msg)
			}
			return "", fmt.Errorf("service connection %q (1password://): op read failed: %w", conn.Name, err)
		}
		val := strings.TrimRight(stdout.String(), "\r\n")
		if val == "" {
			return "", fmt.Errorf("service connection %q (1password://): empty secret returned for %s", conn.Name, ref)
		}
		return val, nil

	case "vault":
		secretPath, field, ok := strings.Cut(conn.Target, "#")
		secretPath = strings.TrimSpace(secretPath)
		field = strings.TrimSpace(field)
		if !ok || secretPath == "" || field == "" {
			return "", fmt.Errorf("service connection %q (vault://): expected vault://path#field", conn.Name)
		}
		var stdout, stderr bytes.Buffer
		cmd := exec.Command("vault", "kv", "get", "-field="+field, secretPath)
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return "", fmt.Errorf("service connection %q (vault://): vault kv get failed: %s", conn.Name, msg)
			}
			return "", fmt.Errorf("service connection %q (vault://): vault kv get failed: %w", conn.Name, err)
		}
		val := strings.TrimRight(stdout.String(), "\r\n")
		if val == "" {
			return "", fmt.Errorf("service connection %q (vault://): empty secret returned for %s#%s", conn.Name, secretPath, field)
		}
		return val, nil
	}
	return "", fmt.Errorf("unsupported external scheme %q", conn.Scheme)
}

// RebindRequiredSecretRef is the placeholder written into connection blueprints
// so a second app must explicitly bind its own credentials and cannot silently
// inherit an already-exported environment variable from the source app.
const RebindRequiredSecretRef = "rebind-required://set-your-own-credential"

// ConnectionMetadata describes one declared service connection without ever
// reading, resolving, or exposing any secret value, vault path, URL credentials,
// webhook tokens, or URL paths/queries.
type ConnectionMetadata struct {
	App           string `json:"app,omitempty"`
	Service       string `json:"service"`
	Environment   string `json:"environment"`
	Mode          string `json:"mode"`
	EnvVar        string `json:"env_var"`
	SecretRefKind string `json:"secret_ref_kind"`
	APIBaseOrigin string `json:"api_base_origin,omitempty"`
	HasWebhook    bool   `json:"has_webhook,omitempty"`
	Source        string `json:"source"`
}

// AvailableConnections inspects `.confighub/connections.yaml` (or explicitPath)
// and returns strictly non-secret connection metadata sorted by service and
// environment. URLs are reduced to scheme+host origin only (dropping userinfo,
// paths, query tokens, and webhook URLs). It never resolves environment
// variables, 1Password, or Vault.
func AvailableConnections(project, explicitPath string) ([]ConnectionMetadata, error) {
	path := explicitPath
	isDefault := false
	if path == "" {
		path = filepath.Join(project, DefaultConnectionsRelPath)
		isDefault = true
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(project, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if isDefault && os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read connections file %s: %w", path, err)
	}
	var cfg ConnectionsFile
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse connections file %s: %w", path, err)
	}

	svcNames := make([]string, 0, len(cfg.Connections))
	for name := range cfg.Connections {
		svcNames = append(svcNames, name)
	}
	sort.Strings(svcNames)

	relSource := DefaultConnectionsRelPath
	if explicitPath != "" {
		relSource = filepath.Base(path)
	}
	var out []ConnectionMetadata
	for _, svc := range svcNames {
		spec := cfg.Connections[svc]
		envNames := make([]string, 0, len(spec.Environments))
		for envName := range spec.Environments {
			envNames = append(envNames, envName)
		}
		sort.Strings(envNames)
		for _, envName := range envNames {
			es := spec.Environments[envName]
			envVar := strings.TrimSpace(es.EnvVar)
			if envVar == "" {
				envVar = defaultConnectionEnvVar(svc)
			}
			out = append(out, ConnectionMetadata{
				App:           strings.TrimSpace(cfg.App),
				Service:       svc,
				Environment:   envName,
				Mode:          strings.ToLower(strings.TrimSpace(es.Mode)),
				EnvVar:        envVar,
				SecretRefKind: secretRefScheme(es.SecretRef),
				APIBaseOrigin: sanitizeOriginURL(es.APIBase),
				HasWebhook:    strings.TrimSpace(es.WebhookEndpoint) != "",
				Source:        relSource,
			})
		}
	}
	return out, nil
}

// sanitizeOriginURL returns strictly "scheme://host" for http/https URLs,
// stripping any embedded userinfo, paths, query strings, or fragments that
// might carry secrets or tenant identifiers.
func sanitizeOriginURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return scheme + "://" + u.Host
}

func secretRefScheme(ref string) string {
	ref = strings.TrimSpace(ref)
	if scheme, _, ok := strings.Cut(ref, "://"); ok && scheme != "" {
		return strings.ToLower(strings.TrimSpace(scheme))
	}
	if ref == "" {
		return "unset"
	}
	return "unknown"
}

// RenderConnectionsBlueprintYAML produces a credential-free `.confighub/connections.yaml`
// blueprint for a second app from existing connection metadata. It preserves
// service names, mode, env_var, and origin-only api_base while setting every
// secret_ref to RebindRequiredSecretRef (and omitting webhook_endpoint) so
// the second builder must explicitly bind their own credentials and permissions.
func RenderConnectionsBlueprintYAML(targetApp string, items []ConnectionMetadata) ([]byte, error) {
	out := ConnectionsFile{
		App:         strings.TrimSpace(targetApp),
		Connections: make(map[string]DeclarativeConnectionSpec),
	}
	for _, item := range items {
		spec := out.Connections[item.Service]
		if spec.Environments == nil {
			spec.Environments = make(map[string]ConnectionEnvSpec)
		}
		envVar := strings.TrimSpace(item.EnvVar)
		if envVar == "" {
			envVar = defaultConnectionEnvVar(item.Service)
		}
		spec.Environments[item.Environment] = ConnectionEnvSpec{
			Mode:      item.Mode,
			EnvVar:    envVar,
			SecretRef: RebindRequiredSecretRef,
			APIBase:   sanitizeOriginURL(item.APIBaseOrigin),
		}
		out.Connections[item.Service] = spec
	}
	return yaml.Marshal(&out)
}
