package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// legacyInstallHub is wired only by Mini so confighub-plugin never links the
// retired embedded server launcher.
var legacyInstallHub func(pkg, dir, owner, key string, use bool) (Runtime, string, error)

// keepChanges keeps what an agent changed in a session in the folder's hub. The
// Claude Code hook starts it in the background at the end of a turn, when
// keeping in the hub is turned on, and it writes what it did to the record.
//
// Each file becomes a Component the first time: its base is the file as it was
// before the agent changed it, and a variant, local, takes each value the agent
// changed with "cub mini set", which keeps it, with its reason, through later
// versions of the base. It writes only to this cub configuration's own confighub-mini,
// and starts one only where the first command would.
func keepChanges(pkg, project, session string) {
	unlock, ok := journal.Lock(project, session)
	if !ok {
		return
	}
	defer unlock()
	files, through := journal.ToKeep(project, session)
	if len(files) == 0 {
		return
	}
	notes := map[string]string{}
	all := func(note string) {
		for _, f := range files {
			notes[f.File] = note
		}
	}
	defer func() {
		if r := recover(); r != nil {
			all(fmt.Sprintf("not kept: %v", r))
		}
		if err := journal.Kept(project, session, through, notes); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	owner := os.Getenv("CUB_CONFIG")
	if owner == "" {
		owner = filepath.Join(must(os.UserHomeDir()), ".confighub")
	}
	check(os.Setenv("CUB_CONFIG", owner))
	dir := filepath.Join(owner, "servers", "mini")
	if !exists(filepath.Join(dir, "runtime.json")) {
		if !exists(filepath.Join(pkg, "manifest.json")) || legacyInstallHub == nil {
			// The plugin on its own carries the record, not a hub.
			all("not kept: there is no hub here, and this plugin carries none; start a Local Hub with \"cub plugin install server && cub server local up\"")
			return
		}
		if !newConfiguration(pkg) {
			all("not kept: there is no hub in this cub configuration, and it has contexts of its own; start one with cub local start")
			return
		}
		QuietRuntime = true
		if _, _, err := legacyInstallHub(pkg, dir, owner, "confighub-admin", true); err != nil {
			all("not kept: starting a hub failed: " + err.Error())
			return
		}
	}
	context := strings.TrimSpace(string(readIfExists(filepath.Join(dir, "owner-context"))))
	if context == "" {
		all("not kept: this hub has no owner's context")
		return
	}
	check(os.Setenv("CUB_CONTEXT", context))
	check(os.Unsetenv("CUB_SERVER"))
	cub := packageCub(pkg)
	c := cubclient.Client{Cub: cub, Config: owner, Context: context}
	if _, err := c.Run("space", "list"); err != nil {
		all("not kept: the hub did not answer; cub mini install starts it again")
		return
	}
	for _, f := range files {
		notes[f.File] = keepFile(c, cub, project, session, f)
	}
}

func keepFile(c cubclient.Client, cub, project, session string, f journal.KeepFile) string {
	if ok, why := journal.Keepable(f); !ok {
		return "not kept: " + why
	}
	component := componentFor(project, f.File)
	if _, err := c.Run("space", "get", component+"-local"); err != nil {
		if _, why := makeComponent(c, component, f, "As "+f.File+" was before an agent changed it"); why != "" {
			return "not kept: " + why
		}
	}
	unit := strings.TrimSuffix(filepath.Base(f.File), filepath.Ext(f.File))
	if strings.HasPrefix(filepath.Base(f.File), ".") {
		unit = component
	}
	if err := journal.RecordKept(project, journal.KeptFile{Component: component, File: f.File, Unit: unit, Variant: "local"}); err != nil {
		return "not kept: " + err.Error()
	}
	kept := 0
	var left []string
	var before map[string]int
	if len(f.Costs) > 0 {
		before = promote.UnitHeads(c, component+"-local")
	}
	for _, v := range f.Values {
		args, why := journal.SetArgs(f, v)
		if why != "" {
			left = append(left, v.Path+" ("+why+")")
			continue
		}
		reason := v.Reason
		if reason == "" {
			reason = "Asked: " + strings.Join(strings.Fields(f.Asked), " ")
			if len(reason) > 200 {
				reason = reason[:200] + " …"
			}
		}
		if reason == "Asked: " {
			reason = "Changed by an agent"
		}
		set := append(append([]string{component}, args...), "--variant", "local", "--change-desc", reason)
		if err := promote.Set(cub, set); err != nil {
			left = append(left, v.Path+" ("+firstLine(err)+")")
			continue
		}
		kept++
	}
	note := fmt.Sprintf("kept in the hub: %s in %s-local, the Component %s", words.Count(kept, "value"), component, component)
	if kept > 0 {
		note += witness(c, component+"-local", project, session)
		// What the turns that made them cost, beside the revisions.
		moved := promote.Moved(before, promote.UnitHeads(c, component+"-local"))
		for _, cost := range f.Costs {
			if said, err := promote.AttachCost(c, component+"-local", moved, cost); err != nil {
				note += "; " + err.Error()
			} else if said != "" {
				note += "; " + said
			}
		}
	}
	if len(left) > 0 {
		note += "; not kept: " + strings.Join(left, ", ")
	}
	return note
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// makeComponent makes a file's Component: its base the file as it was before
// the changes f holds, and a local variant of it, which takes them. It says
// why when it cannot.
func makeComponent(c cubclient.Client, component string, f journal.KeepFile, desc string) (masked []string, why string) {
	before, err := journal.Before(f)
	if err != nil {
		return nil, "the file as it was could not be worked out: " + err.Error()
	}
	// The hub keeps no credential the record would not keep: one in the
	// file is copied as a stand-in, to be set in the hub by a person.
	before, masked = journal.MaskCredentials(f.File, before)
	tmp, err := os.MkdirTemp("", "confighub-mini-keep-")
	if err != nil {
		return nil, err.Error()
	}
	defer os.RemoveAll(tmp)
	name := filepath.Base(f.File)
	if strings.HasPrefix(name, ".") {
		name = component + name
	}
	// ConfigHub's AppConfig/JSON toolchain expects strict .json; journal.Before
	// already stripped JSONC comments and trailing commas for .jsonc files.
	if strings.HasSuffix(strings.ToLower(name), ".jsonc") {
		name = name[:len(name)-1]
	}
	file := filepath.Join(tmp, name)
	if err := os.WriteFile(file, before, 0o600); err != nil {
		return nil, err.Error()
	}
	if _, err := c.Run("variant", "upload", file, "--component", component, "--variant", "base", "--space", component+"-base",
		"--change-desc", desc, "--yes"); err != nil {
		return nil, firstLine(err)
	}
	if f.Kind == "Kubernetes" {
		// The base holds the file as it was, pod templates included.
		if _, err := promote.KeepPodTemplates(c, component+"-base", []string{file}, ""); err != nil {
			return nil, firstLine(err)
		}
	}
	if _, err := c.Run("variant", "create", "local", component+"-base", "--change-desc", desc); err != nil {
		return nil, firstLine(err)
	}
	return masked, ""
}

// componentFor names a file's Component after its folder and its path in it,
// as cub allows names: shop/k8s/api.yaml is shop-k8s-api.
func componentFor(project, file string) string {
	name := componentName(project, file)
	// Two files can make one name, k8s/api.yaml and k8s-api.yaml, or two long
	// paths cut to the same 50 letters: the first file to take a name keeps
	// it, and another is told apart by its path.
	if other := journal.ComponentFile(project, name); other != "" && other != file {
		sum := sha256.Sum256([]byte(file))
		name = strings.TrimRight(name[:min(len(name), 43)], "-") + "-" + hex.EncodeToString(sum[:])[:6]
	}
	if err := journal.ClaimComponent(project, name, file); err != nil {
		fmt.Fprintln(os.Stderr, "cub mini: the Component's name could not be noted:", err)
	}
	return name
}

func componentName(project, file string) string {
	name := filepath.Base(project) + "-" + strings.TrimSuffix(file, filepath.Ext(file))
	if strings.HasPrefix(filepath.Base(file), ".") {
		name = filepath.Base(project) + "-" + strings.TrimPrefix(filepath.Base(file), ".")
		if d := filepath.Dir(file); d != "." {
			name = filepath.Base(project) + "-" + d + "-" + strings.TrimPrefix(filepath.Base(file), ".")
		}
	}
	name = strings.Trim(notSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		name = "f-" + name
	}
	if len(name) > 50 {
		name = strings.TrimRight(name[:50], "-")
	}
	return name
}

func firstLine(err error) string {
	s := strings.TrimSpace(err.Error())
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// witness keeps, beside the revisions just written, the digest of the signed
// record they came from, as a ConfigHub attestation: recorded with the hub's
// own time, and never changed afterwards, so that the record cannot later be
// rewritten, or backdated, even by the holder of the key it was signed with.
func witness(c cubclient.Client, space, project, session string) string {
	statement, record, key, ok := journal.LatestSigned(project, session)
	if !ok {
		return ""
	}
	if _, err := c.Run("attestation", "create", "--space", space, "--type", "AgentRecord",
		"--claim", "confighub.com/agent-record-statement="+statement,
		"--claim", "confighub.com/agent-record="+record,
		"--claim", "confighub.com/agent-record-key="+key,
		"--claim", "confighub.com/agent-session="+session,
		"--note", "The signed record of the agent session that made these revisions", "--quiet"); err != nil {
		return "; the signed record's digest not kept: " + firstLine(err)
	}
	return "; the signed record's digest kept beside it"
}
