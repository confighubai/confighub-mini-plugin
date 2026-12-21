package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Read-back is only called by an explicit changes --why --vercel request.
// Hooks never call this code. The CLI supplies authentication and transport;
// no provider client, credential store or background polling is added here.
type vercelSnapshot struct {
	dir, project, environment string
	values                    map[string]vercelSetting
}

type vercelSetting struct {
	value  *string
	hidden bool
}

type vercelEnv struct {
	Key        string          `json:"key"`
	Value      *string         `json:"value"`
	Type       string          `json:"type"`
	Visibility string          `json:"visibility"`
	Target     json.RawMessage `json:"target"`
	GitBranch  string          `json:"gitBranch"`
}

var vercelID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func readVercel(ctx context.Context, cwd, project, environment string) (*vercelSnapshot, error) {
	// Git may spell the same macOS directory with /private while --dir uses
	// its symlink. Canonicalize both so the search cannot cross the repo root.
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = real
	}
	if real, err := filepath.EvalSymlinks(project); err == nil {
		project = real
	}
	var link struct {
		ProjectID string `json:"projectId"`
		OrgID     string `json:"orgId"`
	}
	dir := cwd
	for {
		data, err := readVercelFile(filepath.Join(dir, ".vercel", "project.json"))
		if err == nil {
			if len(data) > maxFile || json.Unmarshal(data, &link) != nil || !vercelID.MatchString(link.ProjectID) || !vercelID.MatchString(link.OrgID) {
				return nil, fmt.Errorf("the Vercel project link is invalid; run vercel link in the app's folder")
			}
			break
		}
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("cannot read the Vercel project link; check .vercel/project.json")
		}
		if dir == project || filepath.Dir(dir) == dir {
			return nil, fmt.Errorf("no linked Vercel project here; run vercel link in the app's folder first")
		}
		dir = filepath.Dir(dir)
	}
	cmd := exec.CommandContext(ctx, "vercel", "env", "ls", "--environment", environment, "--json", "--project", link.ProjectID, "--scope", link.OrgID)
	cmd.Dir = dir
	// Do not let a builder's ambient project override the link being displayed.
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		if key != "VERCEL_PROJECT_ID" && key != "VERCEL_ORG_ID" && key != "CI" && key != "NO_COLOR" && key != "VERCEL_TELEMETRY_DISABLED" {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "CI=1", "NO_COLOR=1", "VERCEL_TELEMETRY_DISABLED=1")
	cmd.WaitDelay = time.Second
	var output vercelOutput
	cmd.Stdout, cmd.Stderr = &output, io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("Vercel read-back timed out or was cancelled; no current value was inferred")
		}
		// CLI errors can echo credentials or returned values. Never repeat them.
		return nil, fmt.Errorf("Vercel read-back failed; check vercel whoami, project access and a CLI supporting env ls --json; no current value was inferred")
	}
	var doc struct {
		Envs *[]vercelEnv `json:"envs"`
	}
	invalid := func() (*vercelSnapshot, error) {
		return nil, fmt.Errorf("Vercel returned an unsupported or incomplete response; use a CLI supporting env ls --json; no current value was inferred")
	}
	if output.tooLarge || json.Unmarshal(output.buffer.Bytes(), &doc) != nil || doc.Envs == nil {
		return invalid()
	}
	snapshot := &vercelSnapshot{dir: dir, project: link.ProjectID, environment: environment, values: map[string]vercelSetting{}}
	for _, env := range *doc.Envs {
		var targets []string
		if len(env.Target) == 0 || string(env.Target) == "null" {
			return invalid()
		}
		if json.Unmarshal(env.Target, &targets) != nil {
			var target string
			if json.Unmarshal(env.Target, &target) != nil {
				return invalid()
			}
			targets = []string{target}
		}
		if !contains(targets, environment) || env.GitBranch != "" {
			continue
		}
		if !envName.MatchString(env.Key) {
			return invalid()
		}
		if _, duplicate := snapshot.values[env.Key]; duplicate {
			return invalid()
		}
		value := vercelSetting{value: env.Value, hidden: env.Type == "sensitive" || env.Visibility == "secret" || Secret(env.Key)}
		if env.Value != nil && (*env.Value == "[SENSITIVE]" || Credential(env.Key, *env.Value)) {
			value.hidden = true
		}
		// Unknown future types or visibility labels do not become public values.
		if env.Type != "plain" && env.Type != "encrypted" && env.Type != "system" && env.Type != "sensitive" || env.Visibility != "" && env.Visibility != "config" && env.Visibility != "secret" {
			value.value = nil
		}
		snapshot.values[env.Key] = value
	}
	return snapshot, nil
}

// The child may return secrets even when only one ordinary setting was asked
// for. Keep a bounded buffer in memory, discard stderr, and write no download
// file or snapshot to the repository or the journal.
type vercelOutput struct {
	buffer   bytes.Buffer
	tooLarge bool
}

func (b *vercelOutput) Write(p []byte) (int, error) {
	n := len(p)
	if left := maxFile - b.buffer.Len(); len(p) > left {
		p = p[:left]
		b.tooLarge = true
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

func (s *vercelSnapshot) write(w io.Writer, query string) {
	// Local env files are read only from this app's linked directory, including
	// ignored files. They are not sent to Vercel or taken into the record.
	local := map[string]map[string]string{}
	entries, _ := os.ReadDir(s.dir)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !(name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".env")) {
			continue
		}
		data, err := readVercelFile(filepath.Join(s.dir, name))
		if err != nil {
			continue
		}
		if values, ok := Flat(name, data); ok {
			local[name] = values
		}
	}
	// A secret copied under an innocent name must not be printed as ordinary
	// configuration. Apply the same withheld values across this one display.
	var secrets []string
	for _, v := range s.values {
		if v.hidden && v.value != nil && len(*v.value) >= 4 {
			secrets = append(secrets, *v.value)
		}
	}
	for _, values := range local {
		for key, value := range values {
			if (Credential(key, value) || s.values[key].hidden) && len(value) >= 4 {
				secrets = append(secrets, value)
			}
		}
	}
	hidden := func(key, value string) bool {
		if Credential(key, value) {
			return true
		}
		for _, secret := range secrets {
			if strings.Contains(value, secret) {
				return true
			}
		}
		return false
	}
	fits := func(key string) bool { return fitsPath(query, servicePath("Vercel", s.environment, key)) }
	keys := make([]string, 0, len(s.values))
	for key := range s.values {
		if fits(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	fmt.Fprintf(w, "\nVercel %s, project %s (read back now):\n", s.environment, s.project)
	if len(keys) == 0 {
		fmt.Fprintln(w, "  No matching variable returned; no value inferred.")
	}
	for _, key := range keys {
		v := s.values[key]
		switch {
		case v.hidden || v.value != nil && hidden(key, *v.value):
			fmt.Fprintf(w, "  %s: not shown; it looks like a credential or is marked secret\n", key)
		case v.value == nil:
			fmt.Fprintf(w, "  %s: value unavailable; no value inferred\n", key)
		default:
			fmt.Fprintf(w, "  %s = %s\n", key, strconv.Quote(*v.value))
		}
	}
	fmt.Fprintln(w, "Project environment settings, not a running deployment. Branch-specific preview overrides are not included.")
	files := make([]string, 0, len(local))
	for file := range local {
		files = append(files, file)
	}
	sort.Strings(files)
	first := true
	for _, file := range files {
		keys = nil
		for key := range local[file] {
			if envName.MatchString(key) && fits(key) {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			if first {
				fmt.Fprintln(w, "Local environment files in the linked app (not sent to Vercel):")
				first = false
			}
			value := local[file][key]
			v, there := s.values[key]
			label := file
			if strings.ContainsAny(file, "\n\r\t\x1b") {
				label = strconv.Quote(file)
			}
			if hidden(key, value) || v.hidden {
				fmt.Fprintf(w, "  %s: %s: not shown; it looks like a credential or is marked secret\n", label, key)
				continue
			}
			comparison := "not returned by Vercel"
			if there && v.value != nil {
				comparison = "differs from Vercel"
				if *v.value == value {
					comparison = "matches Vercel"
				}
			} else if there {
				comparison = "Vercel value unavailable"
			}
			fmt.Fprintf(w, "  %s: %s = %s (%s)\n", label, key, strconv.Quote(value), comparison)
		}
	}
}

func readVercelFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, fmt.Errorf("not a small regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFile {
		return nil, fmt.Errorf("file exceeds read-back limit")
	}
	return data, nil
}
