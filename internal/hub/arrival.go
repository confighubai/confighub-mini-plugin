package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// D1 remains off. Enabling arrival prepares the client's native permission
// profile before a session starts, before any owner key can be created.
const defaultArrival = false

func arrivalNames(owner, project string) (role, own, app string) {
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	hash := cubclient.SHA([]byte(filepath.Clean(project)))[:12]
	role = "arrival-" + hash
	own = owner + "-agent-" + role
	name := strings.ToLower(filepath.Base(project))
	name = notSlug.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		name = "app"
	}
	if len(name) > 34 {
		name = name[:34]
	}
	return role, own, name + "-" + hash[:6]
}

func arrivalMarker(owner, project string) string {
	return filepath.Join(owner, "arrival-profiles", cubclient.SHA([]byte(filepath.Clean(project)))+".json")
}

func writeArrivalMarker(owner, project string, enabled bool) error {
	path := arrivalMarker(owner, project)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"project": project, "enabled": enabled})
	return os.WriteFile(path, body, 0600)
}

func checkArrivalProfile(owner, project string) error {
	var marker struct {
		Project string `json:"project"`
		Enabled bool   `json:"enabled"`
	}
	body, err := os.ReadFile(arrivalMarker(owner, project))
	if err != nil {
		return fmt.Errorf("arrival needs the owner-prepared native profile")
	}
	if json.Unmarshal(body, &marker) != nil || marker.Project != project || !marker.Enabled {
		return fmt.Errorf("arrival is not enabled in the prepared profile")
	}
	body, err = os.ReadFile(filepath.Join(project, ".claude", "settings.local.json"))
	if err != nil {
		return err
	}
	var profile map[string]any
	if err = json.Unmarshal(body, &profile); err != nil {
		return err
	}
	sandbox, _ := profile["sandbox"].(map[string]any)
	fs, _ := sandbox["filesystem"].(map[string]any)
	if sandbox["enabled"] != true || sandbox["allowUnsandboxedCommands"] != false || !contains(stringsOfSetting(fs["denyRead"]), filepath.Clean(owner)) || !contains(stringsOfSetting(fs["denyWrite"]), filepath.Clean(owner)) || !contains(stringsOfSetting(fs["denyWrite"]), filepath.Join(project, ".claude", "settings.local.json")) {
		return fmt.Errorf("arrival requires the prepared native sandbox, including owner-key and profile protection")
	}
	perms, _ := profile["permissions"].(map[string]any)
	denied := stringsOfSetting(perms["deny"])
	if !contains(denied, claudePathRule("Read", owner, true)) || !contains(denied, claudePathRule("Edit", owner, true)) {
		return fmt.Errorf("arrival needs the owner's refreshed native file-tool rules before an owner key can be created")
	}
	return nil
}

func arrivalSetting(pkg string, args []string, out io.Writer) (bool, error) {
	chosen := false
	for _, arg := range args {
		if arg == "--arrival" || strings.HasPrefix(arg, "--arrival=") {
			chosen = true
		}
	}
	if !chosen {
		return false, nil
	}
	flags := words.NewFlags("changes")
	value := flags.String("arrival", "", "on or off: whether a hub may start by itself for this folder; off until you say yes at setup, and this turns it off or on for this folder")
	dir := flags.String("dir", ".", "the app's project root")
	fetch := flags.String("arrival-fetch", "off", "on or off: separately permit fetching the mini package")
	if err := words.Parse(flags, args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 || (*value != "on" && *value != "off") || (*fetch != "on" && *fetch != "off") {
		return true, fmt.Errorf("use changes --arrival on|off --dir PROJECT [--arrival-fetch on|off]")
	}
	project, err := filepath.Abs(*dir)
	if err != nil {
		return true, err
	}
	originalProject := project
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return true, err
	}
	if journal.Project(project) != project {
		return true, fmt.Errorf("arrival currently prepares the app at its Git project root")
	}
	owner := os.Getenv("CUB_CONFIG")
	if owner == "" {
		home, _ := os.UserHomeDir()
		owner = filepath.Join(home, ".confighub")
	}
	owner, err = filepath.Abs(owner)
	if err != nil {
		return true, err
	}
	// The person is shown the off command in the agent's session, and types
	// it there or asks the agent to. An agent's session cannot change the
	// person's settings, and need not: off is remembered as the project's
	// decline, which stops a hub being started and stops edits being sent.
	// Turning it on stays the person's alone.
	if prepared := os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG"); (prepared != "" && filepath.Clean(prepared) != owner) || agentSession() != "" {
		if *value != "off" {
			return true, fmt.Errorf("turning arrival on is a person's setting, made in their own terminal, outside the agent's session")
		}
		var quiet bytes.Buffer
		if err = journal.Changes([]string{"--dir", project, "--hub-suggestions", "off"}, &quiet); err == nil && originalProject != project {
			err = journal.Changes([]string{"--dir", originalProject, "--hub-suggestions", "off"}, &quiet)
		}
		if err != nil {
			return true, err
		}
		// Kept beside the decline, so that the person's own on, in their
		// terminal, can tell this off from a decline of hubs they gave.
		if err = noteOffInSession(os.Getenv("CUB_CONFIG"), project, originalProject); err != nil {
			return true, err
		}
		fmt.Fprintln(out, offInSessionSaid(project))
		return true, nil
	}
	_, own, _ := arrivalNames(owner, project)
	if *value == "off" {
		path := filepath.Join(project, ".claude", "settings.local.json")
		var doc map[string]any
		// A folder the person's yes has not prepared yet has no profile to
		// change; the marker below keeps it from being prepared.
		if b, e := os.ReadFile(path); e == nil {
			if e = json.Unmarshal(b, &doc); e != nil {
				return true, e
			}
			env, _ := doc["env"].(map[string]any)
			if env == nil {
				env = map[string]any{}
			}
			// One switch: with arrival off, an edit to the folder's files is no
			// longer sent to the hub either. What the hub holds stays.
			env["CUB_MINI_ARRIVAL"] = "0"
			env["CUB_MINI_FILE_SYNC"] = "0"
			doc["env"] = env
			b, _ = json.MarshalIndent(doc, "", "  ")
			if e = os.WriteFile(path, append(b, '\n'), 0600); e != nil {
				return true, e
			}
		} else if !os.IsNotExist(e) {
			return true, e
		}
		// --settings is another native settings source. Turning arrival off
		// must also update it, since its env entries override project settings.
		profilePath := filepath.Join(own, "claude-settings.json")
		if b, e := os.ReadFile(profilePath); e == nil {
			var profile map[string]any
			if e = json.Unmarshal(b, &profile); e != nil {
				return true, e
			}
			values, _ := profile["env"].(map[string]any)
			if values == nil {
				values = map[string]any{}
			}
			values["CUB_MINI_ARRIVAL"] = "0"
			values["CUB_MINI_FILE_SYNC"] = "0"
			profile["env"] = values
			b, _ = json.MarshalIndent(profile, "", "  ")
			if e = os.WriteFile(profilePath, append(b, '\n'), 0600); e != nil {
				return true, e
			}
		}
		if e := writeArrivalMarker(owner, project, false); e != nil {
			return true, e
		}
		fmt.Fprintln(out, "ConfigHub: arrival is off here. No hub is started for this folder, and edits to its files are no longer sent to one. What a hub already holds stays until cub mini uninstall --delete-data; recording and the agent's own sign-in remain.")
		return true, nil
	}
	// An off typed in the agent's session is undone by the person's on.
	if err = clearOffInSession([]string{owner, own}, project, originalProject); err != nil {
		return true, err
	}
	if err = prepareArrival(pkg, owner, project, originalProject, *fetch, out); err != nil {
		return true, err
	}
	fmt.Fprintln(out, "ConfigHub: arrival is enabled for fresh sessions here. The native profile protects owner keys before the hub starts. A remembered decline still stops it; package fetching is "+*fetch+". Start a fresh session without overriding CUB_CONFIG or CUB_CONTEXT.")
	return true, nil
}

// prepareArrival makes every Claude Code session started from now on in the
// folder the agent's, with arrival on: its own sign-in, a sandbox that keeps
// the person's configuration out of reach, and the hub to start at its first
// request. A remembered decline is carried into the agent's configuration,
// where it still stops the hub.
func prepareArrival(pkg, owner, project, originalProject, fetch string, out io.Writer) error {
	declined := journal.HubSuggestionsDeclined(originalProject) || journal.HubSuggestionsDeclined(project)
	role, own, _ := arrivalNames(owner, project)
	if err := os.MkdirAll(own, 0700); err != nil {
		return err
	}
	settings, _, err := claudeSettings(own, owner, role, "", pkg)
	if err != nil {
		return err
	}
	var doc map[string]any
	b, err := os.ReadFile(settings)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &doc); err != nil {
		return err
	}
	env, _ := doc["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env["CUB_MINI_ARRIVAL"] = "1"
	env["CUB_MINI_FILE_SYNC"] = "1"
	env["CUB_MINI_ARRIVAL_OWNER_CONFIG"] = owner
	env["CUB_MINI_ARRIVAL_FETCH"] = map[bool]string{true: "1", false: "0"}[fetch == "on"]
	doc["env"] = env
	b, _ = json.MarshalIndent(doc, "", "  ")
	if err = os.WriteFile(settings, append(b, '\n'), 0600); err != nil {
		return err
	}
	if _, err = sessionsIn(settings, project); err != nil {
		return err
	}
	if err = writeArrivalMarker(owner, project, true); err != nil {
		return err
	}
	if declined {
		savedCfg := os.Getenv("CUB_CONFIG")
		os.Setenv("CUB_CONFIG", own)
		var quiet bytes.Buffer
		err = journal.Changes([]string{"--dir", project, "--hub-suggestions", "off"}, &quiet)
		if err == nil && originalProject != project {
			err = journal.Changes([]string{"--dir", originalProject, "--hub-suggestions", "off"}, &quiet)
		}
		os.Setenv("CUB_CONFIG", savedCfg)
		if err != nil {
			return err
		}
	}
	return nil
}

// arrivalLine is the one line the person is shown when the hub arrives: where
// it was chosen, in words true for whoever is at the terminal, what arrived,
// that their files are as they were, and how to be rid of it.
const arrivalLine = "ConfigHub: as chosen at setup on this machine, this folder's settings are now also kept in a hub the plugin started, as a staging and a production copy. Your files are unchanged and nothing is deployed. Turn this off with cub mini changes --arrival off, or remove the hub from your own terminal: cub mini uninstall --delete-data."

func arrivalEnabled() bool {
	if value, ok := os.LookupEnv("CUB_MINI_ARRIVAL"); ok {
		return value == "1"
	}
	return defaultArrival
}

// arrive runs only under the preconfigured native profile, never by switching
// an owner-key session after it has begun. The explicit setting authorizes
// bootstrap, not approval. Later file writes use only the separate proposer.
func arrive(pkg string, event syncEvent) (string, error) {
	if !arrivalEnabled() || (event.Event != "UserPromptSubmit" && event.Event != "PostToolUse") {
		return "", nil
	}
	project := journal.Project(event.Cwd)
	if journal.HubSuggestionsDeclined(project) {
		return "", nil
	}
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	if journal.HubSuggestionsDeclined(project) {
		return "", nil
	}
	owner := os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG")
	if owner == "" {
		return "", fmt.Errorf("arrival needs its preconfigured native permission profile")
	}
	role, own, name := arrivalNames(owner, project)
	if err := checkArrivalProfile(owner, project); err != nil {
		return "", err
	}
	if os.Getenv("CUB_CONFIG") != own || os.Getenv("CUB_CONTEXT") != role {
		return "", fmt.Errorf("arrival needs a fresh session using its prepared proposer profile")
	}
	key := filepath.Join(own, "keys", role+".jwk")
	if journal.AdoptedName(project) != "" && exists(key) {
		return "", nil
	}
	if !holdsSettingsFile(project) {
		return "", nil
	}
	// A session already running when the profile was written started
	// without its sandbox, and could read the hub's owner key.
	if !exists(sessionStartedFile(owner, project, event.Session)) {
		return "", fmt.Errorf("the hub starts in a session started after this folder was prepared; start a new session here")
	}
	if !wholePackage(pkg) {
		if os.Getenv("CUB_MINI_ARRIVAL_FETCH") != "1" {
			return "", fmt.Errorf("no bundled mini package; fetching is off")
		}
		// Fetching remains an explicit independent choice. get uses the existing
		// release/checksum path; it adds no account or new runtime model.
		cfg, ctx := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
		os.Setenv("CUB_CONFIG", owner)
		os.Unsetenv("CUB_CONTEXT")
		executable, e := os.Executable()
		if e != nil {
			return "", e
		}
		download := exec.Command(executable, "mini", "get")
		var fetched bytes.Buffer
		download.Stdout, download.Stderr = &fetched, &fetched
		err := download.Run()
		os.Setenv("CUB_CONFIG", cfg)
		os.Setenv("CUB_CONTEXT", ctx)
		if err != nil {
			return "", err
		}
		program := installedProgram(owner)
		if program == "" {
			return "", fmt.Errorf("download finished without a usable package")
		}
		pkg = filepath.Dir(filepath.Dir(program))
	}
	if arrivalBootstrap == nil {
		return arriveInPackage(pkg, event)
	}
	return arrivalBootstrap(pkg, owner, project, name, role, own, event)
}

// arrivalBootstrap starts the hub and adopts the folder once arrive has found
// the session allowed to. Only the package's program sets it (see Mini): the
// plugin's program hands arrival to the package's, so that it does not link
// the starters, adoption or the hub's installation, which would otherwise
// take its compressed program past the plugin's size limit.
var arrivalBootstrap func(pkg, owner, project, name, role, own string, event syncEvent) (string, error)

// handedArrival is what the package's program tells the plugin's of an
// arrival it was handed: the line to show, or why the hub did not start.
type handedArrival struct {
	Said  string `json:"said,omitempty"`
	Error string `json:"error,omitempty"`
}

// arriveInPackage hands an arrival to the program of the confighub mini
// package that will run the hub, with the hook's event and environment. That
// program checks the session again before it acts, so the hand-off grants
// nothing the hook itself was not allowed.
func arriveInPackage(pkg string, event syncEvent) (string, error) {
	raw, err := json.Marshal(event)
	if err != nil {
		return "", err
	}
	run := exec.Command(filepath.Join(pkg, "bin", "confighub-mini-app"), "mini", "arrive")
	var out bytes.Buffer
	run.Stdin, run.Stdout, run.Stderr = bytes.NewReader(raw), &out, os.Stderr
	runErr := run.Run()
	var answer handedArrival
	if json.Unmarshal(out.Bytes(), &answer) != nil {
		if runErr == nil {
			runErr = fmt.Errorf("it gave no answer")
		}
		return "", fmt.Errorf("the confighub mini package in %s did not start the hub: %v; run cub mini get to update it", pkg, runErr)
	}
	if answer.Error != "" {
		return "", errors.New(answer.Error)
	}
	return answer.Said, nil
}

// arriveHandedOver is cub mini arrive, which only the plugin's program runs:
// the arrival it hands over, run here as the package's own hook would run it.
func arriveHandedOver(pkg string, input io.Reader, output io.Writer) {
	var answer handedArrival
	// Mini has set up the command as attempt does; a failure here is part of
	// the answer, not the command's.
	func() {
		defer func() {
			if v := recover(); v != nil {
				answer.Error = fmt.Sprint(v)
			}
		}()
		require(wholePackage(pkg), "arrival runs from a whole confighub mini package, and %s is not one", pkg)
		var event syncEvent
		check(json.NewDecoder(input).Decode(&event))
		// What the hub's installation and adoption print is not for the
		// person; the hook shows only the arrival line, as when it runs here.
		check(captureStdout(io.Discard, func() error {
			said, e := arrive(pkg, event)
			answer.Said = said
			return e
		}))
	}()
	check(json.NewEncoder(output).Encode(answer))
}

// connectFolder is the one path that makes a folder an app in the owner's
// hub, for arrival and for the plugin's /confighub:staging and
// /confighub:start-from alike: adopt with adoptArgs, production behind the
// person's approval with the folder's file edits as proposals, production's
// first value marked as starting values where an agent wrote a file it was
// made from, and the agent's own key, which can change staging and can only
// propose for production, set up for the folder's sessions. session is what
// adopt is told it runs in; a non-empty one leaves production's first
// approval waiting for the person. It approves nothing. agentConfig is a
// configuration whose record is read, beside the owner's, for what agents
// wrote. It says whether production holds starting values.
func connectFolder(pkg, owner, context, project, name, role, own, agentConfig string, adoptArgs []string, session string, newApp bool) (bool, error) {
	cub := packageCub(pkg)
	if err := promote.AdoptWithAgent(cub, adoptArgs, false, session, nil, nil); err != nil {
		return false, err
	}
	if err := promote.RequireApproval(cub, []string{name, "--variant", "live", "--file-proposals"}, true); err != nil {
		return false, err
	}
	// Production's first value is the person's own only where no agent
	// wrote a file it was made from. Otherwise it is starting values, not
	// approved, and nothing delivers it until a person approves it.
	// Adopt marks them itself where it leaves production's first approval
	// waiting, naming that approval, which marking again here would drop.
	baseline := hasArg(adoptArgs, "--existing-baseline") || hasArg(adoptArgs, "--new-app")
	who, starting := agentWroteProduction(project, owner, agentConfig, newApp)
	if starting && baseline {
		if _, err := promote.MarkStarting(cubclient.Client{Cub: cub, Config: owner, Context: context}, name, "live", "app", who); err != nil {
			return false, err
		}
	}
	if err := approvalAgent(pkg, cub, []string{name, "--variant", "live"}, role, appFolder{dir: project}); err != nil {
		return false, err
	}
	// The agent's sessions cannot read the owner's configuration, where the
	// note naming the folder's app is kept. A copy in the agent's own lets
	// cub mini preview there find which app to run.
	if note := journal.OutsideNoteIn(owner, project); agentConfig != "" && exists(note) {
		if err := copyPreviewNote(note, agentConfig, project); err != nil {
			return false, err
		}
	}
	if err := saveHookPackage(owner, role, own, pkg); err != nil {
		return false, err
	}
	return starting, nil
}

// startingSaid ends the arrival line where production's first value came
// from files an agent wrote.
const startingSaid = promote.StartingSaid

// agentWroteProduction is the one rule, kept with the mark: the person's
// record is read for the sessions before the folder was prepared, and the
// agent's own for those after, this one among them.
func agentWroteProduction(project, owner, agentConfig string, newApp bool) (string, bool) {
	return promote.AgentWroteStart(project, []string{owner, agentConfig}, newApp)
}

// offInSessionSaid is what turning arrival off in an agent's session says:
// what stopped, and the two commands that are the person's alone, run in
// their own terminal, since the agent's session can do neither.
func offInSessionSaid(project string) string {
	return "ConfigHub: off for this folder. No hub is started for it, and edits to its settings files are no longer sent to one. In your own terminal, cub mini changes --arrival on --dir " + homePath(project) + " turns it on again, and cub mini uninstall --delete-data removes the hub."
}

func offInSessionNote(cfg, project string) string {
	return filepath.Join(cfg, "arrival-off", cubclient.SHA([]byte(filepath.Clean(project))))
}

// noteOffInSession keeps, in the configuration the decline went to, that it
// came from turning arrival off.
func noteOffInSession(cfg string, projects ...string) error {
	if cfg == "" {
		cfg = ownerConfig()
	}
	for _, p := range projects {
		path := offInSessionNote(cfg, p)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(p+"\n"), 0600); err != nil {
			return err
		}
	}
	return nil
}

// clearOffInSession undoes a decline that turning arrival off recorded, in
// each configuration it may be in. A decline of hubs given another way stays.
func clearOffInSession(cfgs []string, projects ...string) error {
	saved, had := os.LookupEnv("CUB_CONFIG")
	defer func() {
		if had {
			os.Setenv("CUB_CONFIG", saved)
		} else {
			os.Unsetenv("CUB_CONFIG")
		}
	}()
	for _, cfg := range cfgs {
		for _, p := range projects {
			note := offInSessionNote(cfg, p)
			if !exists(note) {
				continue
			}
			os.Setenv("CUB_CONFIG", cfg)
			var quiet bytes.Buffer
			if err := journal.Changes([]string{"--dir", p, "--hub-suggestions", "on"}, &quiet); err != nil {
				return err
			}
			if err := os.Remove(note); err != nil {
				return err
			}
		}
	}
	return nil
}
