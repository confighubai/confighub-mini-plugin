package promote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// pullState is what the last pull wrote, kept beside the files so that the
// next one can tell a new revision from a file changed by hand on this
// machine since.
type pullState struct {
	Space string               `json:"space"`
	Files map[string]pullWrote `json:"files"`
	// RestartOwed: files were written and the restart has not yet worked, so
	// the service may still run the old ones. The next pull tries it again.
	RestartOwed bool `json:"restartOwed,omitempty"`
}

type pullWrote struct {
	Unit     string `json:"unit"`
	Revision int    `json:"revision"`
	SHA256   string `json:"sha256"`
	At       string `json:"at"`
}

const pullStateFile = ".cub-mini-pull.json"

// pullExtensions names each settings format's file the way ConfigHub's own
// render-configmap does, so that a file pulled here is the one uploaded.
var pullExtensions = map[string]string{
	"AppConfig/Env":        ".env",
	"AppConfig/TOML":       ".toml",
	"AppConfig/INI":        ".ini",
	"AppConfig/Properties": ".properties",
	"AppConfig/JSON":       ".json",
	"AppConfig/YAML":       ".yaml",
	"AppConfig/Text":       ".txt",
	"Kubernetes/YAML":      ".yaml",
}

// Pull is "cub mini pull": the copy that runs, written as the service's files
// on the machine that runs it. It reads the listed revision with "cub revision data" for each Unit of
// COMPONENT-VARIANT, with the rest filled in: the file each Unit is, the
// hub's own marker left out, the service restarted only when a file changed,
// and a file changed by hand here since the last pull named, with what
// differed, before it is written over. It only reads the hub, so the key it
// runs with needs the right to read that one Space and nothing else, which
// cub mini pull-key gives. The variant takes a change only once approved,
// where an approval is required, so what reaches these files is what was
// approved.
func Pull(cub string, args []string) error {
	journal.CountFlow("M6")
	flags := words.NewFlags("pull")
	variant := flags.String("variant", "", "the copy that runs here, such as live (required)")
	dir := flags.String("dir", "", "the directory the service reads its files from (required)")
	restart := flags.String("restart", "", "a command run after a file changed, such as \"systemctl restart api\"")
	timer := flags.String("timer", "", "install a systemd timer that runs this pull this often, such as 30s or 5m, and start it")
	dry := flags.Bool("dry-run", false, "say what would be written, and write nothing")
	restartTimeout := flags.Duration("restart-timeout", 2*time.Minute, "how long a restart command may run before it counts as failed")
	var positional []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	switch {
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to pull from")
	case len(positional) != 1 || *variant == "" || *dir == "":
		return fmt.Errorf("name the Component, the variant and the directory: cub mini pull COMPONENT --variant VARIANT --dir DIRECTORY")
	}
	component := positional[0]
	space := component + "-" + *variant
	if *timer != "" {
		return installPullTimer(cub, config, context, component, *variant, *dir, *restart, *timer, *dry)
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	listed, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return Unreachable(c, err, "cub auth login --new-context --private-key=KEY.jwk --server HUB")
	}
	if len(listed) == 0 {
		return fmt.Errorf("%s has no Units: nothing to pull", space)
	}
	state := readPullState(*dir)
	if state.Space != "" && state.Space != space {
		return fmt.Errorf("%s was last pulled from %s; pull %s into a directory of its own", *dir, state.Space, space)
	}
	state.Space = space
	if state.Files == nil {
		state.Files = map[string]pullWrote{}
	}
	type pulled struct {
		file, slug, reason string
		revision           int
		data               []byte
	}
	var files []pulled
	for _, r := range listed {
		u := object(r, "Unit")
		slug := cubclient.String(u, "Slug")
		ext, ok := pullExtensions[cubclient.String(u, "ToolchainType")]
		if !ok {
			return fmt.Errorf("%s/%s is %s, which is not a settings file; cub mini pull writes settings files", space, slug, cubclient.String(u, "ToolchainType"))
		}
		// A value outside the rules set for this Space cannot be released, so it
		// does not reach the service either, and nothing of the Space is written.
		if broken := brokenRules(u); len(broken) > 0 {
			return fmt.Errorf("%s/%s breaks the rules set for it (%s), so nothing was written and the service keeps what it has; fix the value in the hub", space, slug, strings.Join(broken, ", "))
		}
		revision := cubclient.Number(u, "HeadRevisionNum")
		if revision < 1 {
			return fmt.Errorf("%s/%s has no known revision, so nothing was written", space, slug)
		}
		// Fetch the revision we listed, not a head that may have moved since.
		// Its bytes, reason and local receipt must describe the same change.
		data, err := c.Run("revision", "data", slug, fmt.Sprint(revision), "--space", space)
		if err != nil {
			return hubError(err)
		}
		files = append(files, pulled{
			file:     slug + ext,
			slug:     slug,
			reason:   cubclient.String(u, "LastChangeDescription"),
			revision: revision,
			data:     withoutMarker(data, ext),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].file < files[j].file })
	// Starting values an agent wrote are not delivered until a person has
	// approved that exact revision.
	if err := MayDeliver(c, space, "not pulled, and nothing was written"); err != nil {
		return err
	}

	changed := 0
	for _, f := range files {
		path := filepath.Join(*dir, f.file)
		want := sha(f.data)
		last, pulledBefore := state.Files[f.file]
		if st, err := os.Lstat(path); err == nil && st.IsDir() {
			return fmt.Errorf("%s is a folder, and the hub's copy of %s needs a file there. Move the folder away, and pull again", path, f.file)
		}
		onDisk, err := readPlainFile(path)
		have := ""
		if err == nil {
			have = sha(onDisk)
		}
		// A file that is not what the last pull wrote was changed here by
		// hand. It is written over, and what differed is said, since the
		// hub is where the service's settings are decided.
		if pulledBefore && have != "" && have != last.SHA256 {
			fmt.Printf("%-24s changed by hand here since the last pull; the hub's copy is written over it:\n", f.file)
			for _, line := range differing(onDisk, f.data) {
				fmt.Printf("%26s%s\n", "", line)
			}
		}
		switch {
		case have == want:
			fmt.Printf("%-24s unchanged (revision %d)\n", f.file, f.revision)
			if !pulledBefore || last.SHA256 != want || last.Revision != f.revision {
				state.Files[f.file] = pullWrote{Unit: f.slug, Revision: f.revision, SHA256: want, At: time.Now().UTC().Format(time.RFC3339)}
			}
			continue
		case *dry:
			fmt.Printf("%-24s would be written: revision %d: %s\n", f.file, f.revision, f.reason)
			changed++
			continue
		}
		if err := os.MkdirAll(*dir, 0o755); err != nil {
			return err
		}
		if err := writeWhole(path, f.data); err != nil {
			return err
		}
		fmt.Printf("%-24s written: revision %d: %s\n", f.file, f.revision, f.reason)
		state.Files[f.file] = pullWrote{Unit: f.slug, Revision: f.revision, SHA256: want, At: time.Now().UTC().Format(time.RFC3339)}
		changed++
	}
	if *dry {
		if changed == 0 {
			fmt.Println("Nothing would change.")
		} else {
			fmt.Printf("%s would be written. Nothing has been changed.\n", words.Count(changed, "file"))
		}
		return nil
	}
	owed := *restart != "" && (changed > 0 || state.RestartOwed)
	// A file-only pull cannot discharge a restart that failed earlier.
	// Keep the debt until a restart command actually succeeds.
	state.RestartOwed = state.RestartOwed || owed
	if err := writePullState(*dir, state); err != nil {
		return err
	}
	switch {
	case *restart == "" && state.RestartOwed:
		fmt.Println("A restart is still pending. Pull again with --restart COMMAND to retry it; the service may still be running the old settings.")
	case !owed && *restart != "":
		fmt.Println("Nothing changed; not restarted.")
	case owed:
		if changed == 0 {
			fmt.Println("The last restart did not work, so it is tried again.")
		}
		fmt.Printf("Restarting: %s\n", *restart)
		if err := runRestart(*restart, *restartTimeout); err != nil {
			return fmt.Errorf("the files were written, but %v. The service may still be running the old ones. The next pull tries the restart again", err)
		}
		state.RestartOwed = false
		return writePullState(*dir, state)
	}
	return nil
}

// runRestart runs the person's restart command, and stops it if it hangs: a
// pull runs on a timer, and one that never ends stops every pull after it.
func runRestart(command string, timeout time.Duration) error {
	cmd := exec.Command("sh", "-c", command)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("the restart command could not start")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("the restart command failed with code %d", exit.ExitCode())
		}
		if err != nil {
			return fmt.Errorf("the restart command failed")
		}
		return nil
	case <-time.After(timeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return fmt.Errorf("the restart command had not finished after %s, and was stopped", timeout)
	}
}

// readPlainFile reads a file, and treats a symbolic link as no file at all: what
// a link points to is not the service's folder, and must not decide anything.
func readPlainFile(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(path)
}

// writeWhole writes to one side and moves it into place: the service never reads
// half a file, and a symbolic link at path is replaced, not written through to
// wherever it points.
func writeWhole(path string, data []byte) error {
	t, err := os.CreateTemp(filepath.Dir(path), ".cub-mini-pull-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	if _, err = t.Write(data); err == nil {
		err = t.Chmod(0o644)
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), path)
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func readPullState(dir string) pullState {
	var s pullState
	b, err := os.ReadFile(filepath.Join(dir, pullStateFile))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func writePullState(dir string, s pullState) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeWhole(filepath.Join(dir, pullStateFile), append(b, '\n'))
}

// withoutMarker leaves out the hub's own marker in a settings file, which
// names the file to the hub (configHub.configName) and is not a setting of
// the service's. It is the marker ConfigHub's render-configmap strips.
func withoutMarker(data []byte, ext string) []byte {
	lines := strings.Split(string(data), "\n")
	var kept []string
	inMarker := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		switch ext {
		case ".env", ".properties":
			if strings.HasPrefix(t, "configHub.") {
				continue
			}
		case ".toml", ".ini":
			if strings.HasPrefix(t, "[") {
				inMarker = t == "[configHub]" || strings.HasPrefix(t, "[configHub.")
			}
			if inMarker {
				continue
			}
		case ".yaml":
			if strings.HasPrefix(line, "configHub:") {
				inMarker = true
				continue
			}
			if inMarker && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
				continue
			}
			inMarker = false
		case ".json":
			// JSON's marker is a top-level key; it is taken out by structure below.
		}
		kept = append(kept, line)
	}
	out := strings.Join(kept, "\n")
	if ext == ".json" {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil {
			if _, has := m["configHub"]; has {
				delete(m, "configHub")
				if b, err := json.MarshalIndent(m, "", "  "); err == nil {
					out = string(b) + "\n"
				}
			}
		}
	}
	// A blank line left where the marker was, at the end, is dropped.
	out = strings.TrimRight(out, "\n") + "\n"
	return []byte(out)
}

// differing says, line by line, what a file on disk has that the hub's copy
// does not, and the other way round. It is enough to tell what a hand edit
// changed in a settings file; it is not a diff of long files.
func differing(onDisk, hub []byte) []string {
	in := func(b []byte) map[string]bool {
		m := map[string]bool{}
		for _, l := range strings.Split(string(b), "\n") {
			if t := strings.TrimSpace(l); t != "" {
				m[t] = true
			}
		}
		return m
	}
	disk, want := in(onDisk), in(hub)
	var out []string
	for _, l := range strings.Split(string(onDisk), "\n") {
		if t := strings.TrimSpace(l); t != "" && !want[t] {
			out = append(out, "here:    "+t)
		}
	}
	for _, l := range strings.Split(string(hub), "\n") {
		if t := strings.TrimSpace(l); t != "" && !disk[t] {
			out = append(out, "the hub: "+t)
		}
	}
	return out
}

// installPullTimer puts this pull on a systemd timer: a service unit that runs
// it with this cub configuration and context, and a timer that starts it this
// often. As root the units are the system's; otherwise they are this user's,
// which need the user's services to run without a login (loginctl
// enable-linger). The service's restart command runs as the same user.
func installPullTimer(cub, config, context, component, variant, dir, restart, every string, dry bool) error {
	if _, err := time.ParseDuration(every); err != nil {
		return fmt.Errorf("--timer takes how often to pull, such as 30s or 5m: %w", err)
	}
	name := "cub-mini-pull-" + component + "-" + variant
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	command := fmt.Sprintf("%s mini pull %s --variant %s --dir %s", cub, component, variant, absDir)
	if restart != "" {
		command += fmt.Sprintf(" --restart %q", restart)
	}
	service := fmt.Sprintf(`[Unit]
Description=%s-%s pulled from the hub into %s

[Service]
Type=oneshot
Environment=CUB_CONFIG=%s
Environment=CUB_CONTEXT=%s
ExecStart=%s
`, component, variant, absDir, config, context, command)
	timer := fmt.Sprintf(`[Unit]
Description=Pull %s-%s every %s

[Timer]
OnBootSec=10s
OnUnitActiveSec=%s
AccuracySec=1s

[Install]
WantedBy=timers.target
`, component, variant, every, every)
	unitDir, systemctl := "/etc/systemd/system", []string{"systemctl"}
	if os.Geteuid() != 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		unitDir, systemctl = filepath.Join(home, ".config", "systemd", "user"), []string{"systemctl", "--user"}
	}
	servicePath, timerPath := filepath.Join(unitDir, name+".service"), filepath.Join(unitDir, name+".timer")
	fmt.Printf("%s\n  runs: %s\n%s\n  every %s\n", servicePath, command, timerPath, every)
	if dry {
		fmt.Println("Nothing has been changed.")
		return nil
	}
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(servicePath, []byte(service), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(timerPath, []byte(timer), 0o644); err != nil {
		return err
	}
	for _, step := range [][]string{{"daemon-reload"}, {"enable", "--now", name + ".timer"}} {
		cmd := exec.Command(systemctl[0], append(append([]string{}, systemctl[1:]...), step...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s %s: %v: %s", strings.Join(systemctl, " "), strings.Join(step, " "), err, strings.TrimSpace(string(out)))
		}
	}
	fmt.Printf("The timer %s is running. What it did last: %s status %s\n", name, strings.Join(systemctl, " "), name+".service")
	if len(systemctl) > 1 {
		fmt.Println("A user's timers stop at logout unless: loginctl enable-linger " + os.Getenv("USER"))
	}
	return nil
}
