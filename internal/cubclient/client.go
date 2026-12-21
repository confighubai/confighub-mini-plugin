// Package native connects app clients to the existing ConfigHub lifecycle.
// It deliberately delegates record, merge, identity and release semantics to cub.
package cubclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Object = map[string]any
type Client struct {
	Cub, Config, Context string
	RequestContext       context.Context
	command              func([]byte, ...string) ([]byte, error) // test seam for ordinary cub
}
type Coordinate struct {
	ServerURL      string `json:"serverURL"`
	OrganizationID string `json:"organizationID"`
}
type Selection struct{ Component, Base, Space, Unit, BaseUnit string }
type Snapshot struct {
	Format           string     `json:"format"`
	Hub              Coordinate `json:"hub"`
	Selection        Selection  `json:"selection"`
	UnitID           string     `json:"unitID"`
	RevisionID       string     `json:"revisionID"`
	Revision         int        `json:"revision"`
	UpstreamUnitID   string     `json:"upstreamUnitID,omitempty"`
	UpstreamRevision int        `json:"upstreamRevision,omitempty"`
	SHA256           string     `json:"sha256"`
	YAML             string     `json:"yaml"`
	Reason           string     `json:"reason"`
	CapturedAt       string     `json:"capturedAt"`
}
type Receipt struct {
	Format        string   `json:"format"`
	Operation     string   `json:"operation"`
	Source        Snapshot `json:"source"`
	Provider      Snapshot `json:"provider"`
	Destination   Snapshot `json:"destination"`
	GUI           string   `json:"gui"`
	Release       Object   `json:"release,omitempty"`
	EvidenceSpace string   `json:"evidenceSpace,omitempty"`
	CompletedAt   string   `json:"completedAt"`
}

func SHA(b []byte) string                           { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (c Client) Run(args ...string) ([]byte, error) { return c.Input(nil, args...) }
func (c Client) Input(input []byte, args ...string) ([]byte, error) {
	if c.Context == "" {
		return nil, fmt.Errorf("an explicit cub context is required")
	}
	if c.command != nil {
		return c.command(input, args...)
	}
	bin := c.Cub
	if bin == "" {
		bin = "cub"
	}
	parent := c.RequestContext
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	commandArgs := append([]string{"--context", c.Context}, args...)
	useSelfMini := false
	if len(args) > 0 && args[0] == "mini" {
		cfgDir := c.Config
		if cfgDir == "" {
			cfgDir = os.Getenv("CUB_CONFIG")
		}
		if cfgDir == "" {
			if home, err := os.UserHomeDir(); err == nil {
				cfgDir = filepath.Join(home, ".confighub")
			}
		}
		_, pluginErr := os.Stat(filepath.Join(cfgDir, "plugins", "mini"))
		if pluginErr != nil {
			if self, err := os.Executable(); err == nil && self != "" && !strings.HasSuffix(filepath.Base(self), ".test") {
				bin = self
				commandArgs = args
				useSelfMini = true
			}
		}
	}
	// Bootstrap a named context in a new private directory before it can be
	// selected. This exception cannot redirect a normal record operation.
	if len(args) >= 3 && args[0] == "context" && args[1] == "create" && args[2] == c.Context && c.Config != "" {
		commandArgs = args
	}
	cmd := exec.CommandContext(ctx, bin, commandArgs...)
	// Explicit contexts must not inherit a plugin's active token or hub URL.
	for _, e := range os.Environ() {
		key := strings.SplitN(e, "=", 2)[0]
		if !strings.HasPrefix(key, "CUB_") && !strings.HasPrefix(key, "CONFIGHUB_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "CONFIGHUB_AGENT=1")
	if c.Config != "" {
		cmd.Env = append(cmd.Env, "CUB_CONFIG="+c.Config)
	}
	if useSelfMini {
		cmd.Env = append(cmd.Env, "CUB_CONTEXT="+c.Context)
	}
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// What cub printed is returned too: "cub api" prints the hub's answer
		// to a refused request, which says why.
		return out, fmt.Errorf("cub %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
func (c Client) Object(kind string, args ...string) (Object, error) {
	b, err := c.Run(append(args, "-o", "json")...)
	if err != nil {
		return nil, err
	}
	var v Object
	if err = json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("decode %s: %w", kind, err)
	}
	if nested, ok := v[kind].(map[string]any); ok {
		return nested, nil
	}
	return v, nil
}
func (c Client) Coordinate() (Coordinate, error) {
	b, err := c.Run("context", "list", "-o", "json")
	if err != nil {
		return Coordinate{}, err
	}
	var entries []struct {
		Name       string     `json:"name"`
		Coordinate Coordinate `json:"coordinate"`
	}
	if err = json.Unmarshal(b, &entries); err != nil {
		return Coordinate{}, err
	}
	for _, e := range entries {
		if e.Name == c.Context && e.Coordinate.ServerURL != "" {
			return e.Coordinate, nil
		}
	}
	return Coordinate{}, fmt.Errorf("context %q not found", c.Context)
}
func String(o Object, k string) string { v, _ := o[k].(string); return v }
func Number(o Object, k string) int    { v, _ := o[k].(float64); return int(v) }
func HasConflicts(v any) bool {
	b, _ := json.Marshal(v)
	s := string(b)
	return s != "null" && s != "[]" && s != "{}"
}

var slugRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func ValidateSelection(s Selection) error {
	for _, x := range []string{s.Component, s.Base, s.Space, s.Unit, s.BaseUnit} {
		if !slugRE.MatchString(x) {
			return fmt.Errorf("invalid or missing native slug %q", x)
		}
	}
	if s.Base == s.Space {
		return fmt.Errorf("Base and customer Variant must be distinct")
	}
	return nil
}
func (c Client) Snapshot(s Selection) (Snapshot, error) {
	if err := ValidateSelection(s); err != nil {
		return Snapshot{}, err
	}
	u, err := c.Object("Unit", "unit", "get", s.Unit, "--space", s.Space)
	if err != nil {
		return Snapshot{}, err
	}
	if HasConflicts(u["Conflicts"]) {
		return Snapshot{}, fmt.Errorf("unresolved native conflicts in %s/%s", s.Space, s.Unit)
	}
	id, n := String(u, "HeadRevisionID"), Number(u, "HeadRevisionNum")
	if id == "" || n < 1 {
		return Snapshot{}, fmt.Errorf("missing native revision")
	}
	b, err := c.Run("revision", "data", s.Unit, fmt.Sprint(n), "--space", s.Space)
	if err != nil {
		return Snapshot{}, err
	}
	r, err := c.Object("Revision", "revision", "get", s.Unit, fmt.Sprint(n), "--space", s.Space)
	if err != nil {
		return Snapshot{}, err
	}
	again, err := c.Object("Unit", "unit", "get", s.Unit, "--space", s.Space)
	if err != nil {
		return Snapshot{}, err
	}
	if String(r, "RevisionID") != id || String(again, "HeadRevisionID") != id || String(again, "UnitID") != String(u, "UnitID") || String(again, "UpstreamUnitID") != String(u, "UpstreamUnitID") || Number(again, "UpstreamRevisionNum") != Number(u, "UpstreamRevisionNum") || HasConflicts(again["Conflicts"]) {
		return Snapshot{}, fmt.Errorf("configuration changed during read")
	}
	hub, err := c.Coordinate()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Format: "minihub-native-snapshot-v1", Hub: hub, Selection: s, UnitID: String(u, "UnitID"), RevisionID: id, Revision: n, UpstreamUnitID: String(u, "UpstreamUnitID"), UpstreamRevision: Number(u, "UpstreamRevisionNum"), SHA256: SHA(b), YAML: string(b), Reason: String(r, "Description"), CapturedAt: time.Now().UTC().Format(time.RFC3339Nano)}, nil
}
func ValidateSnapshot(s Snapshot) error {
	if s.Format != "minihub-native-snapshot-v1" || s.UnitID == "" || s.RevisionID == "" || s.Revision < 1 || s.Hub.ServerURL == "" || s.Hub.OrganizationID == "" || s.SHA256 != SHA([]byte(s.YAML)) {
		return fmt.Errorf("invalid snapshot or configuration hash")
	}
	return ValidateSelection(s.Selection)
}
func (c Client) CheckCurrent(s Snapshot) error {
	if err := ValidateSnapshot(s); err != nil {
		return err
	}
	current, err := c.Snapshot(s.Selection)
	if err != nil {
		return err
	}
	if current.Hub != s.Hub || current.UnitID != s.UnitID || current.RevisionID != s.RevisionID || current.SHA256 != s.SHA256 || current.UpstreamUnitID != s.UpstreamUnitID || current.UpstreamRevision != s.UpstreamRevision {
		return fmt.Errorf("review is stale or belongs to a different hub")
	}
	return nil
}

// ProviderSnapshot captures the version this customer actually adopted, even
// when the provider has moved on. Head would silently change the merge base.
func (c Client) ProviderSnapshot(source Snapshot) (Snapshot, error) {
	if err := c.CheckCurrent(source); err != nil {
		return Snapshot{}, err
	}
	if source.UpstreamUnitID == "" || source.UpstreamRevision < 1 {
		return Snapshot{}, fmt.Errorf("source has no captured provider relationship")
	}
	s := source.Selection
	u, err := c.Object("Unit", "unit", "get", s.BaseUnit, "--space", s.Base)
	if err != nil {
		return Snapshot{}, err
	}
	if String(u, "UnitID") != source.UpstreamUnitID {
		return Snapshot{}, fmt.Errorf("selected Base is not the source's provider")
	}
	r, err := c.Object("Revision", "revision", "get", s.BaseUnit, fmt.Sprint(source.UpstreamRevision), "--space", s.Base)
	if err != nil {
		return Snapshot{}, err
	}
	b, err := c.Run("revision", "data", s.BaseUnit, fmt.Sprint(source.UpstreamRevision), "--space", s.Base)
	if err != nil {
		return Snapshot{}, err
	}
	s.Space, s.Base, s.Unit = s.Base, s.Space, s.BaseUnit
	p := Snapshot{Format: source.Format, Hub: source.Hub, Selection: s, UnitID: source.UpstreamUnitID, RevisionID: String(r, "RevisionID"), Revision: source.UpstreamRevision, SHA256: SHA(b), YAML: string(b), Reason: String(r, "Description"), CapturedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	return p, ValidateSnapshot(p)
}
func SaveFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".native-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
