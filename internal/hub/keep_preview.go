package hub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/previewapp"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

var previewSettingName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")

// Called from the ordinary agent session after the person accepts the offer.
// Only the app's restricted profile runs its program.
func keepLocalPreview(args []string, out io.Writer) error {
	if len(args) == 1 && args[0] == "--show" {
		return showKeptInClaude(out)
	}
	flags := words.NewFlags("keep-preview")
	why := flags.String("change-desc", "", "why the preview differs")
	var settings []string
	flags.Func("set", "an existing app setting to try, as KEY=VALUE (repeatable)", func(pair string) error {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || !previewSettingName.MatchString(key) || strings.ContainsAny(value, "\r\n") || journal.Credential(key, value) {
			return fmt.Errorf("use a non-secret KEY=VALUE on one line")
		}
		settings = append(settings, pair)
		return nil
	})
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (len(settings) > 0) != (strings.TrimSpace(*why) != "") {
		return fmt.Errorf("in the app folder use mini keep-preview, or mini keep-preview --set KEY=VALUE --change-desc WHY")
	}
	project, err := os.Getwd()
	if err != nil {
		return err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return err
	}
	if err := validatePreview(project, settings); err != nil {
		return err
	}
	owner, err := personConfig()
	if err != nil {
		return err
	}
	if agentKeyIn(owner) != "" {
		return fmt.Errorf("use cub mini preview in the app's scoped session")
	}
	if _, err = os.Lstat(filepath.Join(project, journal.AdoptedFile)); !os.IsNotExist(err) {
		return fmt.Errorf("this checkout has an attachment already; use its scoped preview")
	}
	// Serialize setup for this folder, including a retry after a partial run.
	note := journal.OutsideNoteIn(owner, project)
	unlock := lock(filepath.Join(owner, "preview-setup-locks", cubclient.SHA([]byte(project))))
	defer unlock()
	name := strings.ToLower(strings.ReplaceAll(filepath.Base(project), "_", "-"))
	if !appNameRule.MatchString(name) {
		_, _, name = arrivalNames(owner, project)
	}
	role := name + "-agent"
	expectedConfig := filepath.Clean(owner) + "-agent-" + role
	cfg, ctx := journal.RegisteredAgentSession(project)
	if cfg != "" || ctx != "" {
		if cfg != expectedConfig || ctx != role {
			return fmt.Errorf("this folder already has a different app session")
		}
		if err := copyPreviewNote(note, cfg, project); err != nil {
			return err
		}
		if len(settings) > 0 {
			return fmt.Errorf("this app already has a saved preview. Run mini keep-preview without --set to show it, or change it in the app's scoped session")
		}
		program, err := filepath.EvalSymlinks(filepath.Join(cfg, "plugins", "mini", "bin", "confighub-mini-app"))
		if err != nil {
			return err
		}
		return showSavedPreview(filepath.Join(filepath.Dir(program), "cub"), project, cfg, role, out)
	}
	fmt.Fprintln(out, "Setting up the local preview. The first download can take a minute. Wait for the preview address.")
	existing := journal.AdoptedName(project)
	if existing != "" && existing != name {
		return fmt.Errorf("this folder is attached to %s; use its existing preview", existing)
	}
	req := appJobRequest{Job: "hub", Dir: project}
	if existing == "" {
		req.Preview = &requestedPreview{App: name, Settings: settings, Reason: *why}
	}
	cub, answer, err := startLocalJob(owner, "keep-preview", out, req)
	if err != nil {
		return err
	}
	if !answer.PreviewAttached {
		client := cubclient.Client{Cub: cub, Config: owner, Context: answer.Context}
		hasTry := false
		if existing != "" {
			listing, e := client.Run("mini", "tries", name)
			if e != nil {
				return e
			}
			for _, line := range strings.Split(string(listing), "\n") {
				fields := strings.Fields(line)
				if len(fields) > 1 && fields[0] == name+"-try-preview" {
					hasTry = true
				}
			}
		}
		run := func(args ...string) error {
			result, err := client.Run(args...)
			if err != nil {
				return fmt.Errorf("%s: %w (%s)", strings.Join(args[:2], " "), err, strings.TrimSpace(string(result)))
			}
			return nil
		}
		if err = wireKeptPreview(run, project, name, settings, *why, existing != "", hasTry); err != nil {
			return err
		}
	}
	cfg, ctx = journal.RegisteredAgentSession(project)
	if cfg != expectedConfig || ctx != role {
		return fmt.Errorf("the app's scoped session was not prepared")
	}
	if err = copyPreviewNote(note, cfg, project); err != nil {
		return err
	}
	return showSavedPreview(cub, project, cfg, role, out)
}

func validatePreview(project string, settings []string) error {
	if _, err := previewapp.Entry(project); err != nil {
		return err
	}
	f := filepath.Join(project, ".env")
	info, err := os.Lstat(f)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return fmt.Errorf("a kept preview needs a regular .env in this app")
	}
	input, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	fields, _ := journal.Flat(".env", input)
	for _, pair := range settings {
		k, value, ok := strings.Cut(pair, "=")
		if !ok || !previewSettingName.MatchString(k) || strings.ContainsAny(value, "\r\n") || journal.Credential(k, value) {
			return fmt.Errorf("use a non-secret KEY=VALUE on one line")
		}
		if _, ok := fields[k]; !ok {
			return fmt.Errorf("%s is not in this app's .env", k)
		}
	}
	return nil
}

func showSavedPreview(cub, project, cfg, role string, out io.Writer) error {
	switch agentSession() {
	case "Claude Code":
		// Claude applies new folder permissions to its next Bash call. The
		// process doing the setup still has the owner's original permissions.
		program, err := os.Executable()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Your preview settings are saved. To show the page in this chat, run this next as a separate Bash call, then fetch the address it prints:\n%s mini keep-preview --show\n", shellWord(program))
		return nil
	case "Codex":
		return startKeptWithCodex(cub, project, cfg, role, out)
	default:
		fmt.Fprintf(out, "Your preview settings are saved. To start the preview in the app session, reopen Claude Code in this folder or use %s.\n", filepath.Join(cfg, "run-codex"))
		return nil
	}
}

// The Codex sandbox command runs one fixed command with the same app profile
// as run-codex. It starts neither a chat nor a second model.
func startKeptWithCodex(cub, project, cfg, role string, out io.Writer) error {
	cmd := exec.Command("codex", "sandbox", "-C", project, "-P", "confighub-agent", "--", cub, "mini", "preview")
	cmd.Env = keptPreviewEnv(cfg, role)
	cmd.Env = append(cmd.Env, "CODEX_HOME="+filepath.Join(cfg, "codex"))
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("the app profile could not start the saved preview. Run mini keep-preview without --set to retry: %w", err)
	}
	return nil
}

func keptPreviewEnv(cfg, role string) []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key != "CODEX_HOME" && !strings.HasPrefix(key, "CUB_") && !strings.HasPrefix(key, "CONFIGHUB_") {
			env = append(env, entry)
		}
	}
	return append(env, "CUB_CONFIG="+cfg, "CUB_CONTEXT="+role)
}

// A folder's new settings do not retroactively constrain the shell that ran
// keep-preview. Launch only once the next shell cannot open the owner's profile.
func showKeptInClaude(out io.Writer) error {
	project, err := os.Getwd()
	if err != nil {
		return err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return err
	}
	cfg, role := journal.RegisteredAgentSession(project)
	owner, ok := strings.CutSuffix(cfg, "-agent-"+role)
	active, err := personConfig()
	if err != nil {
		return err
	}
	if !ok || owner == "" || role == "" || inside(cfg, project) || inside(owner, project) || (active != owner && active != cfg) {
		return fmt.Errorf("this app has no registered preview session")
	}
	if note, found := journal.ReadPrivateAdoptedNote(journal.OutsideNoteIn(cfg, project)); !found || role != note.Name+"-agent" {
		return fmt.Errorf("this folder has no saved local preview")
	}
	file, err := os.Open(filepath.Join(owner, "config.yaml"))
	if err == nil {
		file.Close()
	}
	if !errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("this shell cannot verify the app’s restricted permissions. Reopen Claude Code in the app folder to start the saved preview")
	}
	program, err := filepath.EvalSymlinks(filepath.Join(cfg, "plugins", "mini", "bin", "confighub-mini-app"))
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(program), "cub"), "mini", "preview")
	cmd.Env = keptPreviewEnv(cfg, role)
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	return cmd.Run()
}

// The scoped profile can find the app without reading the owner's profile or
// writing a tracking file in the project. Preserve any newer scoped note.
func copyPreviewNote(source, cfg, project string) error {
	target := journal.OutsideNoteIn(cfg, project)
	if info, err := os.Lstat(target); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("invalid preview tracking file")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".preview-note-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), target)
}

func wireKeptPreview(run func(...string) error, project, name string, settings []string, why string, attached, hasTry bool) error {
	if !attached {
		if err := run("mini", "adopt", project, "--name", name, "--note-outside", "--existing-baseline", "--own-values"); err != nil {
			return err
		}
	}
	if !hasTry {
		if err := run("mini", "try", name, "preview"); err != nil {
			return err
		}
	}
	for _, pair := range settings {
		if err := run("mini", "set", name, pair, "--variant", "try-preview", "--change-desc", why); err != nil {
			return err
		}
	}
	return run("mini", "require-approval", name, "--variant", "live", "--agent", name+"-agent", "--try", "preview", "--dir", project)
}
