package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// takeFlag takes one flag with its value out of a command's arguments, as
// --agent NAME or --agent=NAME, and returns its value and the rest.
func takeFlag(args []string, name string) (string, []string) {
	var value string
	var rest []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == name && i+1 < len(args):
			value = args[i+1]
			i++
		case strings.HasPrefix(a, name+"="):
			value = strings.TrimPrefix(a, name+"=")
		default:
			rest = append(rest, a)
		}
	}
	return value, rest
}

// approvalAgent is cub mini require-approval COMPONENT --variant V --agent
// NAME: an agent the approval is gated against, with a key of its own and only
// the rights it needs. Signed in as the person, an agent can approve what the
// gate waits for; signed in with this key it can change the base and each copy
// that waits for nothing, such as staging, ask with a change order and see who
// must approve, and nothing more. Staging is the agent's to change at once, as
// adopt promises: a copy the key cannot see takes the agent's change only at
// the person's next promotion. It signs in as a cub context named after it, and the
// person's current context is left as it was.
// Its Claude Code settings go into the app's own folder, as findAppFolder
// found it, and nowhere else.
func approvalAgent(pkg, cub string, args []string, agent string, folder appFolder) error {
	return approvalAgentAfter(pkg, cub, args, agent, folder, nil, true, nil)
}

func approvalAgentAfter(pkg, cub string, args []string, agent string, folder appFolder, beforeSignIn func() error, showHandoff bool, prepared *agentProfiles) error {
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config != "" {
		if absolute, e := filepath.Abs(config); e == nil {
			config = absolute
		} else {
			return e
		}
	}
	component, variant := agentComponent(args)
	if component == "" || variant == "" || agent == "" {
		return fmt.Errorf("name the Component, the variant and the agent: cub mini require-approval COMPONENT --variant VARIANT --agent NAME")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	me, err := c.Coordinate()
	if err != nil {
		return err
	}
	keyPath := filepath.Join(config, "keys", agent+".jwk")
	who := "serviceaccount:" + agent
	base, live := component+"-base", component+"-"+variant
	makeKey := func() error {
		if prepared != nil {
			return nil
		}
		return serviceAccountWithKey(c, agent, "agent "+agent+" on "+hostName(), keyPath)
	}
	// Choosing grants only reads the app's policy. Creating the account and
	// key can run at the same time; grant nothing until both succeed.
	// App grants do not change the policy. If the caller supplies a setup
	// callback, check after it has had a chance to change the workflows.
	var policyCheck sync.WaitGroup
	var enableFileProposals bool
	checkPolicy := func() { enableFileProposals = promote.FileProposalsReady(c, component) }
	if beforeSignIn == nil {
		policyCheck.Go(checkPolicy)
	}
	defer policyCheck.Wait()
	keyReady := make(chan error, 1)
	go func() { keyReady <- makeKey() }()
	grants, also, err := promote.AgentGrants(c, component, variant, who)
	err = errors.Join(err, <-keyReady)
	if err != nil {
		return err
	}
	var spokenChanges []string
	for _, s := range append([]string{base}, also...) {
		spokenChanges = append(spokenChanges, spokenCopy(component, s))
	}
	changes := strings.Join(spokenChanges, " and ")
	grantApp := func() error {
		// AgentGrants emits one patch per resource. Keep patches to the
		// same resource ordered if a future policy grants it more rights.
		grouped := map[[2]string][][]string{}
		for _, g := range grants {
			key := [2]string{g[0], g[2]}
			grouped[key] = append(grouped[key], g)
		}
		done := make(chan error, len(grouped))
		slots := make(chan struct{}, 4)
		for _, group := range grouped {
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				for _, g := range group {
					if _, err := c.Run(g...); err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()
		}
		var failure error
		for range grouped {
			failure = errors.Join(failure, <-done)
		}
		if failure != nil {
			return fmt.Errorf("granting %s its rights: %w", agent, failure)
		}
		return nil
	}
	// Where the app's agents ask one another for changes, under their own keys.
	prepareRequests := func() error {
		if prepared != nil {
			return promote.GrantRequests(c, component, who)
		}
		return promote.EnsureRequests(c, component, who)
	}
	// The requests Space is distinct from the app and workflow Spaces.
	// Join both before exposing the key or writing local cub contexts.
	requests := make(chan error, 1)
	go func() { requests <- prepareRequests() }()
	if err := errors.Join(grantApp(), <-requests); err != nil {
		return err
	}
	if beforeSignIn != nil {
		if err := beforeSignIn(); err != nil {
			return err
		}
		policyCheck.Go(checkPolicy)
	}
	var profiles agentProfiles
	if prepared != nil {
		profiles = *prepared
	} else {
		profiles, err = signInAgentProfiles(pkg, cub, config, agent, keyPath, me.ServerURL)
		if err != nil {
			return err
		}
	}
	policyCheck.Wait()
	own := profiles.own
	// The command the agent hands its person, which its sandbox keeps it
	// from working out from the person's configuration.
	keepLauncher(config, pkg)
	if err := journal.WritePersonCub(own, config); err != nil {
		return err
	}
	settings, made, err := claudeSettings(own, config, agent, me.ServerURL, pkg, filepath.Dir(filepath.Dir(cub)))
	if err != nil {
		return err
	}
	if enableFileProposals {
		var profile map[string]any
		data, e := os.ReadFile(settings)
		if e != nil {
			return e
		}
		if e = json.Unmarshal(data, &profile); e != nil {
			return e
		}
		env, _ := profile["env"].(map[string]any)
		if env == nil {
			env = map[string]any{}
		}
		if _, set := env["CUB_MINI_FILE_SYNC"]; !set {
			env["CUB_MINI_FILE_SYNC"] = "1"
		}
		profile["env"] = env
		data, e = json.MarshalIndent(profile, "", "  ")
		if e != nil {
			return e
		}
		if e = os.WriteFile(settings, append(data, '\n'), 0600); e != nil {
			return e
		}
	}
	if err := saveHookPackage(config, agent, own, pkg, profiles.hook); err != nil {
		return err
	}
	codex, err := codexAgent(own, config, agent, folder.dir, pkg, filepath.Dir(filepath.Dir(cub)))
	if err != nil {
		return err
	}
	here := folder.noFolder(agentCommand(args, agent))
	if folder.dir != "" {
		if here, err = sessionsIn(settings, folder.dir); err != nil {
			return err
		}
	}
	if !showHandoff {
		return nil
	}
	if data, err := os.ReadFile(settings); err == nil {
		var doc map[string]any
		if json.Unmarshal(data, &doc) == nil {
			if env, ok := doc["env"].(map[string]any); ok && env["CUB_MINI_FILE_SYNC"] == "1" {
				fmt.Println(fileSyncSaid(settings))
			}
		}
	}
	fmt.Print(agentSaid(agent, changes, live, own, component, settings, made, here, also, codex))
	fmt.Print(personSaid(folder.dir, journal.PersonCub(config), readSetupApproval(c, component, live)))
	return nil
}

// fileSyncSaid is said where the agent's sessions send their edits of the
// app's settings files to the hub.
func fileSyncSaid(settings string) string {
	return fmt.Sprintf("ConfigHub: new Claude Code sessions send their edits of the app's settings files to ConfigHub. Edits for staging are stored at once, and edits for production become proposed changes. To keep edits on this machine only, set CUB_MINI_FILE_SYNC=0 in %s.", settings)
}

// revokedSaid is what revoke-agent says once the agent's rights are gone.
func revokedSaid(name string) string {
	return fmt.Sprintf("%s's rights are taken away and its account is deleted. A session it had already signed in is refused from its next request, and its key can no longer sign in.", name)
}

// revokingSaid heads the list of rights revoke-agent takes away.
func revokingSaid(name string, dryRun bool) string {
	if dryRun {
		return name + "'s rights in ConfigHub, which this would take away:"
	}
	return "Taking away " + name + "'s rights in ConfigHub:"
}

// checkedNothing is what revoke-agent says when the agent's own key reaches
// nothing in the hub any more.
const checkedNothing = "Checked with its key: ConfigHub gives it nothing now."

// agentSaid is what require-approval --agent says once the agent's key is
// made: what it can do, the configuration that holds it, how to start its
// sessions, and the lines for its instructions.
func agentSaid(agent, changes, live, own, component, settings, made, here string, also []string, codex string) string {
	return fmt.Sprintf(`
The agent, %[1]s, now has a key of its own: a sign-in that can propose changes and cannot approve them. This cub configuration holds that key and nothing else:
  CUB_CONFIG=%[4]s CUB_CONTEXT=%[1]s
Give the agent's sessions those two settings. Your own sign-in is not in that configuration. It is in your own configuration, next to it, where an agent could find it and offer to use it. Your own configuration also has the context %[1]s, so you can run cub as the agent too.
With this key the agent can change %[2]s, read %[12]s, and propose changes for it. It cannot approve a change, or change %[13]s itself.%[9]s
It can also ask another of %[5]s's agents for a change, with a request ConfigHub keeps in %[5]s-requests. That is all it can do there.
Signed in as you, it could approve. If you gave it the right to write %[13]s, it could change it with no approval.
To take its rights away at once, including from sessions already signed in: cub mini revoke-agent %[1]s
To see everything this key can reach: cub mini reach %[1]s

%[8]sFor Claude Code, %[7]s %[6]s. Start the agent's sessions with one command (in this folder or any other worktree):
  cub agent run claude --agent %[1]s
(Under the hood: env -u CUB_CONFIG -u CUB_CONTEXT claude --settings %[6]s)
They then run cub as %[1]s, and Claude Code's sandbox keeps them from reading your own configuration.

For Codex CLI with native permission profiles, start it with:
  cub agent run codex --agent %[1]s
(Or invoke the launcher directly: %[11]s)
Or run a noninteractive session with that same launcher followed by exec and the request.
It uses separate Codex settings and state, and your existing file-based Codex login.
Its native sandbox keeps your own configuration out of reach and protects the plugin's record of changes. Your own
Codex settings are unchanged; model and other CLI options can be passed to the launcher.
Do not override its sandbox or permission settings. Network access is enabled, without
a domain filter. No browser, connector or externally running MCP server is sandboxed by it.

For the agent's instructions (AGENTS.md or CLAUDE.md), so that it asks with a change order
rather than asking you for more access:

  %[3]s changes only by a change order that a person approves. Change the files as usual,
  then propose them with a --change-desc that says why. The proposed changes wait for the person's approval:
    cub mini upload FOLDER --component %[5]s --change-desc "WHY"
  (FOLDER is the one %[5]s's files are in.) Tell the person it waits, and the command it printed.%[10]s
  Do not ask for the right to write %[3]s, and do not use anyone else's sign-in.
  When a change is another agent's to make, ask it with a request the hub keeps under your key:
    cub mini ask %[5]s --to AGENT --set KEY=VALUE --note "WHY"
  When another agent asks you, act only on a request ID, and name it in the upload:
    cub mini upload FOLDER --component %[5]s --asked-by ID --change-desc "WHY"
  The upload refuses a request the hub cannot check. A request made only in words, with no ID, does not count.
`, agent, changes, live, own, component, settings, made, here, stagingLine(component, also), stagingTold(also), shellWord(codex), spokenCopy(component, live), strings.SplitN(spokenCopy(component, live), " (", 2)[0])
}

// stagingLine says, after what the key may change, that the copies it
// changes at once take its uploads there and then.
func stagingLine(component string, open []string) string {
	if len(open) == 0 {
		return ""
	}
	var names []string
	for _, s := range open {
		names = append(names, strings.SplitN(spokenCopy(component, s), " (", 2)[0])
	}
	which := strings.Join(names, " and ")
	return "\nIts uploads reach " + which + " at once, as yours do, until you make " + which + " wait for approval too."
}

// spokenCopy names one of an app's copies as a person does, with ConfigHub's
// name for it: the shared settings, staging and production for the copies
// adopt makes, and the Space's own name for any other.
func spokenCopy(component, space string) string {
	switch strings.TrimPrefix(space, component+"-") {
	case "base":
		return "the shared settings (" + space + ")"
	case "staging":
		return "staging (" + space + ")"
	case "live":
		return "production (" + space + ")"
	}
	return space
}

// stagingTold is the same for the agent's instructions, which say where its
// change can be tried before the person approves it.
func stagingTold(open []string) string {
	if len(open) == 0 {
		return ""
	}
	return "\n  (" + strings.Join(open, " and ") + " " + words.Agree(len(open), "has", "have") + " the change at once, to try it there.)"
}

// sessionsIn makes every Claude Code session started from now on in the app's
// folder the agent's: its sign-in and the sandbox, merged into the folder's
// .claude/settings.local.json, keeping what the file already holds. A session
// there can then propose and never approve, with nothing to remember when
// starting one; the person approves in a terminal, outside any agent's reach.
// The folder is only ever one findAppFolder found. It says which file it
// wrote, for the printed steps.
func sessionsIn(settings, dir string) (string, error) {
	b, err := os.ReadFile(settings)
	if err != nil {
		return "", err
	}
	var agent map[string]any
	if err := json.Unmarshal(b, &agent); err != nil {
		return "", err
	}
	path := filepath.Join(dir, ".claude", "settings.local.json")
	doc := map[string]any{}
	had := false
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &doc); err != nil {
			return "", fmt.Errorf("%s is not JSON, so it was left as it is: %w", path, err)
		}
		had = true
	}
	mergeSettings(doc, agent)

	if sandbox, ok := doc["sandbox"].(map[string]any); ok {
		if fs, ok := sandbox["filesystem"].(map[string]any); ok {
			denied := stringsOfSetting(fs["denyWrite"])
			if !contains(denied, path) {
				denied = append(denied, path)
			}
			fs["denyWrite"] = denied
		}
	}
	if perms, ok := doc["permissions"].(map[string]any); ok {
		denied := stringsOfSetting(perms["deny"])
		rule := claudePathRule("Edit", path, false)
		if !contains(denied, rule) {
			denied = append(denied, rule)
		}
		perms["deny"] = denied
	}
	merged, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(merged, '\n'), 0o600); err != nil {
		return "", err
	}
	// Noted beside the agent's settings, so that an update of confighub mini
	// can let the sessions this file starts read the new package.
	record := filepath.Join(filepath.Dir(settings), sessionsFile)
	if !strings.Contains(string(readIfExists(record)), path+"\n") {
		if f, err := os.OpenFile(record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(path + "\n")
			_ = f.Close()
		}
	}
	// It holds paths on this machine; Git is told to leave it out, in the
	// app's own repository only.
	if out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output(); err == nil {
		exclude := filepath.Join(strings.TrimSpace(string(out)), ".git", "info", "exclude")
		if ex, err := os.ReadFile(exclude); err == nil && !strings.Contains(string(ex), ".claude/settings.local.json") {
			if f, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				_, _ = f.WriteString("\n.claude/settings.local.json\n")
				_ = f.Close()
			}
		}
	}
	wrote := "a new file"
	if had {
		wrote = "keeping what the file held"
	}
	said := fmt.Sprintf(`Wrote the agent's settings into %s, %s.
Every Claude Code session started from now on in %s runs as the agent:
it can propose changes, and cannot approve them. You approve them in a terminal, with cub variant approve --change-order.
`, path, wrote, dir)
	// Claude Code reads the folder's settings again while a session runs: one
	// started there is under the agent's sandbox from its next command, still
	// with the person's CUB_CONFIG, which the sandbox will not let it read.
	if os.Getenv("CLAUDECODE") != "" {
		env, _ := agent["env"].(map[string]any)
		said += fmt.Sprintf(`If this Claude Code session started in %s, it now runs under that file too: its cub can no longer read your sign-in, and fails with "operation not permitted".
Here, run cub as the agent, CUB_CONFIG=%v CUB_CONTEXT=%v cub ..., and approve in your own terminal.
`, dir, env["CUB_CONFIG"], env["CUB_CONTEXT"])
	}
	return said + "\n", nil
}

// mergeSettings puts the agent's settings into a folder's own: its env, its
// sandbox where the folder sets none, and its denied paths beside the folder's.
func mergeSettings(doc, agent map[string]any) {
	env, _ := doc["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	if a, ok := agent["env"].(map[string]any); ok {
		for k, v := range a {
			env[k] = v
		}
	}
	doc["env"] = env
	if source, ok := agent["sandbox"].(map[string]any); ok {
		target, _ := doc["sandbox"].(map[string]any)
		if target == nil {
			target = map[string]any{}
		}
		for key, value := range source {
			switch key {
			case "filesystem", "network":
				next, ok := value.(map[string]any)
				if !ok {
					continue
				}
				prior, _ := target[key].(map[string]any)
				if prior == nil {
					prior = map[string]any{}
				}
				for field, paths := range next {
					switch paths.(type) {
					case []any, []string:
						prior[field] = mergeSettingStrings(prior[field], paths)
					default:
						if _, set := prior[field]; !set {
							prior[field] = paths
						}
					}
				}
				target[key] = prior
			case "enabled", "allowUnsandboxedCommands":
				target[key] = value
			default:
				if _, set := target[key]; !set {
					target[key] = value
				}
			}
		}
		doc["sandbox"] = target
	}
	perms, _ := doc["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	if source, ok := agent["permissions"].(map[string]any); ok {
		if allow := mergeSettingStrings(perms["allow"], source["allow"]); len(allow) > 0 {
			perms["allow"] = allow
		}
		perms["deny"] = mergeSettingStrings(perms["deny"], source["deny"])
	}
	doc["permissions"] = perms
}

// Claude file-tool rules use // for absolute paths. Bash sandbox paths use
// ordinary absolute paths. Escape literal directory names before adding a glob.
func claudePathRule(tool, path string, subtree bool) string {
	path = filepath.ToSlash(filepath.Clean(path))
	if filepath.IsAbs(path) {
		path = "/" + path
	}
	path = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "*", "\\*", "?", "\\?", "!", "\\!").Replace(path)
	if subtree {
		path += "/**"
	}
	return tool + "(" + path + ")"
}

func mergeSettingStrings(old, required any) []string {
	merged := stringsOfSetting(old)
	for _, value := range stringsOfSetting(required) {
		if !contains(merged, value) {
			merged = append(merged, value)
		}
	}
	return merged
}

type agentProfiles struct{ own, hook string }

// A new account can authenticate before its first app has finished adopting.
// The requests space is prepared with no grants; the agent receives its rights
// only after the approval workflows, staging and preview have been established.
func preparePreviewProfiles(pkg string, c cubclient.Client, app, agent, key string, account cubclient.Object) (agentProfiles, error) {
	if err := registerServiceKey(c, agent, key, account); err != nil {
		return agentProfiles{}, err
	}
	me, err := c.Coordinate()
	if err != nil {
		return agentProfiles{}, err
	}
	requests := make(chan error, 1)
	go func() { requests <- promote.EnsureRequests(c, app, "") }()
	profiles, err := signInAgentProfiles(pkg, c.Cub, c.Config, agent, key, me.ServerURL)
	return profiles, errors.Join(err, <-requests)
}

func signInAgentProfiles(pkg, cub, config, agent, keyPath, server string) (agentProfiles, error) {
	// Hooks run outside the client's sandbox. Their authentication must not
	// follow metadata or key symlinks the proposer can edit in its own config.
	hookBase := filepath.Join(config, "agent-hook-profiles", "proposer")
	// The profiles and the named owner-side context write to separate
	// configurations. Finish all three before exposing the agent's launcher.
	type profile struct {
		path string
		err  error
	}
	hook := make(chan profile, 1)
	go func() {
		path, err := agentConfig(pkg, cub, hookBase, agent, keyPath, server)
		hook <- profile{path, err}
	}()
	ownerSignIn := make(chan error, 1)
	go func() { ownerSignIn <- signInWithKey(cub, config, agent, keyPath, server) }()
	own, err := agentConfig(pkg, cub, config, agent, keyPath, server)
	hookProfile := <-hook
	err = errors.Join(err, hookProfile.err, <-ownerSignIn)
	return agentProfiles{own: own, hook: hookProfile.path}, err
}

// agentConfig makes a cub configuration for the agent beside the person's,
// holding only the agent's key and sign-in and cub mini. Agents told nothing
// about the gate looked through the configuration they were given, and with
// the person's sign-in in it, some offered to use it.
func agentConfig(pkg, cub, config, agent, keyPath, server string) (string, error) {
	own := filepath.Clean(config) + "-agent-" + agent
	key := filepath.Join(own, "keys", agent+".jwk")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		return "", err
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(key, data, 0o600); err != nil {
		return "", err
	}
	first := currentContextIn(cub, own)
	if err := signInWithKey(cub, own, agent, key, server); err != nil {
		return "", err
	}
	if _, err := plainCub(cub, own, "context", "use", agent); err != nil {
		return "", err
	}
	// cub makes a context for the public hub on its first run in a new
	// configuration. The agent has no business there.
	if first != "" && first != agent {
		if _, err := plainCub(cub, own, "context", "delete", first); err != nil {
			return "", err
		}
	}
	if plugin := filepath.Join(own, "plugins", "mini"); !exists(plugin) {
		if err := os.MkdirAll(filepath.Join(plugin, "bin"), 0o755); err != nil {
			return "", err
		}
		var manifest []byte
		var target string
		if pkg != "" && exists(filepath.Join(pkg, "cub-plugin.yaml")) && exists(filepath.Join(pkg, "bin", "confighub-mini-app")) {
			manifest, err = os.ReadFile(filepath.Join(pkg, "cub-plugin.yaml"))
			if err != nil {
				return "", err
			}
			target = filepath.Join(pkg, "bin", "confighub-mini-app")
		} else {
			self, err := resolvedSelfExecutable()
			if err != nil {
				return "", err
			}
			manifest = []byte("name: mini\ncommands:\n  - name: mini\n    summary: Run a small ConfigHub here, and take updates while keeping your changes\n    entrypoint: bin/confighub-mini-app\n")
			target = self
		}
		if err := os.WriteFile(filepath.Join(plugin, "cub-plugin.yaml"), manifest, 0o644); err != nil {
			return "", err
		}
		if err := os.Symlink(target, filepath.Join(plugin, "bin", "confighub-mini-app")); err != nil {
			return "", err
		}
	}
	return own, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// claudeSettings writes Claude Code settings for the agent's sessions beside its
// configuration: its cub configuration and context, and the sandbox denying
// reads of the person's, which the agent could otherwise find on the same disk.
// The record of what the agent changes, kept beside its configuration and in
// the repository's .cub-mini, is denied to its writes: the plugin's hooks are
// not sandboxed and still keep it, and the agent cannot change or delete it.
// Existing settings are kept while the mandatory owner and record boundaries
// are refreshed. Custom models, commands and additional restrictions survive.
// The programs the agent runs, cub and cub mini, live in the package under
// the person's configuration, which the sandbox denies; the package's folder
// alone is allowed again, as the narrower rule wins there, so that a session
// finds them on the PATH and through the link in the agent's configuration.
// The hub's data and the person's keys are elsewhere in the configuration,
// and stay denied.
// agentProposeCubAllowRules lists the scoped read and propose `cub` commands
// pre-allowed in a sandboxed agent's claude-settings.json so proposing a
// ConfigHub ChangeOrder does not trigger a redundant terminal Bash prompt
// before the human approves the ChangeOrder itself (#1108). Destructive,
// approval, and host-direct commands (approve, revoke, destroy, fly, vercel,
// kubectl, git push, etc.) are deliberately excluded.
func agentProposeCubAllowRules() []string {
	return []string{
		"Bash(cub unit list:*)",
		"Bash(cub unit get:*)",
		"Bash(cub unit blame:*)",
		"Bash(cub unit data:*)",
		"Bash(cub unit update:*)",
		"Bash(cub variant list:*)",
		"Bash(cub variant get:*)",
		"Bash(cub variant upload:*)",
		"Bash(cub variant promote:*)",
		"Bash(cub draft:*)",
		"Bash(cub changeorder list:*)",
		"Bash(cub changeorder get:*)",
		"Bash(cub changeorder create:*)",
		"Bash(cub function:*)",
		"Bash(cub agent status:*)",
		"Bash(cub agent changes:*)",
		"Bash(cub agent why:*)",
		"Bash(cub agent card:*)",
		"Bash(cub agent ask:*)",
		"Bash(cub env:*)",
		"Bash(cub bundle:*)",
		"Bash(cub mini set:*)",
		"Bash(cub mini upload:*)",
		"Bash(cub mini promote:*)",
		"Bash(cub mini preview:*)",
		"Bash(cub mini changes:*)",
		"Bash(cub mini card:*)",
		"Bash(cub mini why:*)",
		"Bash(cub mini status:*)",
		"Bash(cub mini agent-status:*)",
	}
}

func claudeSettings(own, config, agent, server string, packages ...string) (string, string, error) {
	path := filepath.Join(own, "claude-settings.json")
	domains := []string{"127.0.0.1", "localhost"}
	if u, err := url.Parse(server); err == nil && u.Hostname() != "" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
		domains = append(domains, u.Hostname())
	}
	person := filepath.Clean(config)
	record, inRepo := filepath.Join(own, "agent-changes"), "./.cub-mini"
	allowRead := []string{}
	for _, p := range packages {
		if p = filepath.Clean(p); p != "" && p != "." && !contains(allowRead, p) {
			allowRead = append(allowRead, p)
		}
	}
	doc := map[string]any{
		"env": map[string]any{"CUB_CONFIG": own, "CUB_CONTEXT": agent},
		"sandbox": map[string]any{
			"enabled": true, "autoAllowBashIfSandboxed": journal.AutoAllowBash(), "allowUnsandboxedCommands": false,
			"filesystem": map[string]any{"denyRead": []string{person}, "allowRead": allowRead, "allowWrite": []string{own}, "denyWrite": append([]string{person, record, inRepo, path, filepath.Join(own, "plugins"), filepath.Join(own, "plugin-programs")}, allowRead...)},
			"network":    map[string]any{"allowLocalBinding": true, "allowedDomains": domains},
		},
		// Edit rules cover every tool that writes a file; Claude Code ignores
		// Write rules for paths, and says so at the start of each session.
		"permissions": map[string]any{
			"allow": agentProposeCubAllowRules(),
			"deny":  []string{claudePathRule("Read", person, true), claudePathRule("Edit", person, true), claudePathRule("Edit", record, true), claudePathRule("Edit", inRepo, true)},
		},
	}
	permissions := doc["permissions"].(map[string]any)
	denied := stringsOfSetting(permissions["deny"])
	denied = append(denied, claudePathRule("Edit", path, false), claudePathRule("Edit", filepath.Join(own, "plugins"), true), claudePathRule("Edit", filepath.Join(own, "plugin-programs"), true))
	for _, pkg := range allowRead {
		denied = append(denied, claudePathRule("Edit", pkg, true))
	}
	permissions["deny"] = denied
	if old, err := os.ReadFile(path); err == nil {
		var existing map[string]any
		if err := json.Unmarshal(old, &existing); err != nil {
			return "", "", fmt.Errorf("existing agent settings were not changed: %w", err)
		}
		mergeSettings(existing, doc)
		doc = existing
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return "", "", err
	}
	return path, "the settings for its sessions are in", nil
}

// revokeAgent is cub mini revoke-agent NAME: an agent's rights taken away at
// once. Deleting a service account refuses its key, but a session it has
// already signed in keeps its rights until the sign-in expires, up to 24 hours,
// since the rights it was given stay on each Space and Component. So each right
// it holds is taken away first, which refuses those sessions at the next
// request, and then the service account is deleted.
type agentGrant struct {
	kind, slug string // as cub names the command, and the thing's slug
	label      string // as the hub names the kind
	actions    []string
	space      string // the Space a Unit, change workflow or Trigger is in
}

// agentGrants lists each right a service account holds on a Space or Component.
func agentGrants(c cubclient.Client, userID string) ([]agentGrant, error) {
	var held []agentGrant
	for _, k := range reachKinds {
		args := []string{k.cmd, "list", "-o", "json"}
		if k.scoped {
			args = append(args, "--space", "*")
		}
		b, err := c.Run(args...)
		if err != nil {
			if k.kind == "Space" || k.kind == "Component" {
				return nil, err
			}
			continue
		}
		var list []map[string]any
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, fmt.Errorf("decode %s list: %w", k.cmd, err)
		}
		for _, row := range list {
			o := row
			if nested, ok := row[k.kind].(map[string]any); ok {
				o = nested
			}
			perms, _ := o["Permissions"].(map[string]any)
			var actions []string
			for action, v := range perms {
				ids, _ := v.(map[string]any)["UserIDs"].(map[string]any)
				if ids[userID] == true {
					actions = append(actions, action)
				}
			}
			if len(actions) > 0 {
				sort.Strings(actions)
				space := ""
				if sp, ok := row["Space"].(map[string]any); ok && k.scoped {
					space = cubclient.String(sp, "Slug")
				}
				held = append(held, agentGrant{k.cmd, cubclient.String(o, "Slug"), k.kind, actions, space})
			}
		}
	}
	return held, nil
}

// update is the command that changes a grant's thing: by its Space, for one
// in a Space.
func (g agentGrant) update() []string {
	if g.space != "" {
		return []string{g.kind, "update", "--patch", "--space", g.space, g.slug}
	}
	return []string{g.kind, "update", g.slug}
}

func (g agentGrant) name() string {
	if g.space != "" {
		return g.space + "/" + g.slug
	}
	return g.slug
}

// The kinds of thing a key can hold rights on, and the rights past seeing one
// that let it change something, as the hub names them.
var reachKinds = []struct {
	kind, cmd string
	scoped    bool
	actions   []string
}{
	{"Space", "space", false, []string{"Manage", "Edit", "CreateChildren"}},
	{"Component", "component", false, []string{"Manage", "Edit"}},
	{"Unit", "unit", true, []string{"Edit", "Approve"}},
	{"ServiceAccount", "serviceaccount", false, []string{"Manage", "Impersonate"}},
	{"ChangeWorkflow", "changeworkflow", true, []string{"Manage", "Edit"}},
	{"Trigger", "trigger", true, []string{"Edit"}},
	{"Target", "target", true, []string{"Edit", "Use"}},
	{"Worker", "worker", true, []string{"Edit", "Use"}},
	{"Group", "group", false, []string{"Manage", "Edit"}},
}

type reachHeld struct {
	kind, slug string
	actions    []string
}

// reachOf asks the hub, with an agent's own key, what it can change, thing by
// thing, and how many things of each kind it can only read.
func reachOf(ac cubclient.Client) ([]reachHeld, []string) {
	slugOf := func(o map[string]any, kind string) string {
		obj := o
		if nested, ok := o[kind].(map[string]any); ok {
			obj = nested
		}
		slug := cubclient.String(obj, "Slug")
		// A thing in a Space is named with its Space, as cub names it.
		if sp, ok := o["Space"].(map[string]any); ok && kind != "Space" && cubclient.String(sp, "Slug") != "" {
			return cubclient.String(sp, "Slug") + "/" + slug
		}
		return slug
	}
	list := func(kind, k string, scoped bool, extra ...string) ([]string, error) {
		args := []string{k, "list", "-o", "json"}
		if scoped {
			args = append(args, "--space", "*")
		}
		b, err := ac.Run(append(args, extra...)...)
		if err != nil {
			return nil, err
		}
		var rows []map[string]any
		if err := json.Unmarshal(b, &rows); err != nil {
			return nil, err
		}
		var out []string
		for _, r := range rows {
			out = append(out, slugOf(r, kind))
		}
		return out, nil
	}
	var changes []reachHeld
	var reads []string
	for _, k := range reachKinds {
		all, err := list(k.kind, k.cmd, k.scoped)
		if err != nil {
			continue
		}
		rights := map[string][]string{}
		for _, a := range k.actions {
			got, err := list(k.kind, k.cmd, k.scoped, "--where-permission", a)
			if err != nil {
				continue
			}
			for _, o := range got {
				rights[o] = append(rights[o], a)
			}
		}
		viewOnly := 0
		for _, o := range all {
			if len(rights[o]) == 0 {
				viewOnly++
				continue
			}
			changes = append(changes, reachHeld{k.kind, o, rights[o]})
		}
		if viewOnly > 0 {
			reads = append(reads, words.Count(viewOnly, k.kind))
		}
	}
	return changes, reads
}

func printReach(changes []reachHeld, reads []string) {
	for _, h := range changes {
		fmt.Printf("  %s %s: %s\n", h.kind, h.slug, strings.Join(h.actions, ", "))
	}
	if len(reads) > 0 {
		fmt.Printf("  and it can read %s, and change nothing in them\n", strings.Join(reads, ", "))
	}
}

// reachAs says what the hub gives an agent, asked with its own key, and,
// asked with the person's, which of the Spaces it may change wait for an
// approval it could go past.
func reachAs(person, ac cubclient.Client, name string) error {
	changes, reads := reachOf(ac)
	if len(changes) == 0 && len(reads) == 0 {
		fmt.Printf("Asked with %s's key, the hub gives it nothing: it reaches nothing in this hub now.\n", name)
		return nil
	}
	fmt.Printf("If %s's key is taken, this is what it reaches in this hub, asked of the hub with that key:\n", name)
	if len(changes) == 0 {
		fmt.Println("  nothing it can change")
	}
	printReach(changes, reads)
	var spaces []string
	for _, h := range changes {
		if h.kind == "Space" {
			spaces = append(spaces, h.slug)
		}
	}
	printPast(person, spaces)
	fmt.Printf("It can change %d of these. This does not count what the machine it runs on can reach outside the hub. To take it all away: cub mini halt --agent %s\n", len(changes), name)
	return nil
}

// printPast warns of each Space a key can change that waits for an approval:
// the key writes it with none.
func printPast(person cubclient.Client, spaces []string) {
	for _, l := range promote.PastLines(person, spaces) {
		fmt.Println("  " + l)
	}
}

// reachAgent says what one agent's key can touch, which is what is at risk if
// the key or the agent is compromised.
func reachAgent(cub string, args []string) error {
	journal.CountFlow("M9")
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("name one agent: cub mini reach NAME")
	}
	name := args[0]
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
	own := filepath.Clean(c.Config) + "-agent-" + name
	sa, err := c.Object("ServiceAccount", "serviceaccount", "get", name)
	if err != nil {
		if _, serr := os.Stat(own); serr == nil {
			// Revoked: its account is gone, and its key is asked what it reaches.
			return reachAs(c, cubclient.Client{Cub: cub, Config: own, Context: name}, name)
		}
		return err
	}
	// With the agent's own key on this machine, the hub is asked as the agent:
	// what it can see and change, however the right came, a group's or a role's
	// included, on every kind of thing that has rights.
	if _, err := os.Stat(own); err == nil {
		return reachAs(c, cubclient.Client{Cub: cub, Config: own, Context: name}, name)
	}
	held, err := agentGrants(c, cubclient.String(sa, "UserID"))
	if err != nil {
		return err
	}
	fmt.Printf("%s's key is not on this machine, so this is only the rights that name it, not those it has through a group or a role. If its key is taken, it reaches:\n", name)
	if len(held) == 0 {
		fmt.Println("  nothing")
	}
	writes := 0
	var spaces []string
	for _, g := range held {
		fmt.Printf("  %s %s: %s\n", g.label, g.name(), strings.Join(g.actions, ", "))
		for _, a := range g.actions {
			if strings.Contains(a, "Edit") || strings.Contains(a, "Delete") || strings.Contains(a, "Admin") {
				writes++
				if g.label == "Space" {
					spaces = append(spaces, g.slug)
				}
				break
			}
		}
	}
	printPast(c, spaces)
	fmt.Printf("It can change %d of these. This does not count what the machine it runs on can reach outside the hub. To take these away: cub agent halt --agent %s\n", writes, name)
	return nil
}

// HaltFile stops every Claude Code session with the plugin on this machine at
// its next tool call, while it exists. It is a plain file so that a person, or a
// monitor, can make it with nothing installed, and the hook that reads it does
// no more than look for it.
func haltFile() string {
	if f := os.Getenv("CUB_MINI_HALT_FILE"); f != "" {
		return f
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".confighub", "halt")
}

// haltAgents makes the file, and takes the named agents' rights away.
func haltAgents(cub func() string, args []string) error {
	journal.CountFlow("P10")
	var agents []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-h" || args[i] == "--help" {
			fmt.Println("usage: cub agent halt [--agent NAME]...")
			fmt.Println()
			fmt.Println("Stops active ConfigHub-hooked agent sessions at their next tool call")
			fmt.Println("(writes the local halt marker at ~/.confighub/halt and optionally revokes named Hub agents).")
			fmt.Println("Resume anytime with: cub agent resume")
			return nil
		}
		if args[i] == "--agent" && i+1 < len(args) {
			agents = append(agents, args[i+1])
			i++
			continue
		}
		return fmt.Errorf("usage: cub agent halt [--agent NAME]...")
	}
	if err := os.MkdirAll(filepath.Dir(haltFile()), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(haltFile(), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Println("⛔ ConfigHub HALTED — each Claude Code, Codex CLI (with approved /hooks), and Antigravity session with hooks intact stops at its next tool call, and new ones at their first.")
	fmt.Println("Not stopped: a process an agent already started, or sessions without approved ConfigHub hooks. Credentials on this machine stay valid.")
	if used := journal.UsedSince(time.Now().Add(-24 * time.Hour)); len(used) > 0 {
		fmt.Printf("In the last day the record shows agents here using: %s. If those credentials may have been misused, revoke them where they were issued.\n", strings.Join(used, ", "))
	}
	for _, a := range agents {
		if err := revokeAgent(cub(), []string{a}); err != nil {
			return err
		}
	}
	fmt.Printf("To let them run again, run: cub agent resume (or rm %s)\n", haltFile())
	return nil
}

// resumeAgents clears the local halt marker created by `cub agent halt`.
func resumeAgents(args []string) error {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Println("usage: cub agent resume")
			fmt.Println()
			fmt.Println("Clears the local halt marker (~/.confighub/halt) so ConfigHub-hooked agent sessions can run again.")
			return nil
		}
		return fmt.Errorf("usage: cub agent resume")
	}
	path := haltFile()
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			fmt.Println("● ConfigHub ON — no active halt marker found.")
			return nil
		}
		return err
	}
	fmt.Printf("● ConfigHub ON — cleared halt marker (%s). Agent sessions can run again.\n", path)
	return nil
}

func revokeAgent(cub string, args []string) error {
	journal.CountFlow("U2")
	name, dryRun := "", false
	for _, a := range args {
		switch {
		case a == "--dry-run":
			dryRun = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %s: cub mini revoke-agent NAME [--dry-run]", a)
		case name == "":
			name = a
		default:
			return fmt.Errorf("name one agent: cub mini revoke-agent NAME [--dry-run]")
		}
	}
	if name == "" {
		return fmt.Errorf("name the agent: cub mini revoke-agent NAME [--dry-run]")
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
	sa, err := c.Object("ServiceAccount", "serviceaccount", "get", name)
	if err != nil {
		return err
	}
	userID := cubclient.String(sa, "UserID")
	if userID == "" {
		return fmt.Errorf("service account %s has no user ID", name)
	}
	held, err := agentGrants(c, userID)
	if err != nil {
		return err
	}
	if len(held) > 0 {
		fmt.Println(revokingSaid(name, dryRun))
	}
	var kept []string
	for _, g := range held {
		cmd := g.update()
		for _, a := range g.actions {
			cmd = append(cmd, "--permission=-"+a+":serviceaccount:"+name)
		}
		fmt.Printf("  %s %s: %s\n", g.label, g.name(), strings.Join(g.actions, ", "))
		if dryRun {
			continue
		}
		if _, err := c.Run(cmd...); err != nil {
			kept = append(kept, fmt.Sprintf("%s %s (%s)", g.label, g.name(), firstLine(err)))
		}
	}
	if len(kept) > 0 {
		fmt.Printf("Could not take away: %s\n", strings.Join(kept, "; "))
	}
	if dryRun {
		fmt.Printf("Would take away %s's rights above, then delete its service account. Nothing has been changed.\n", name)
		return nil
	}
	if _, err := c.Run("serviceaccount", "delete", name); err != nil {
		return err
	}
	fmt.Println(revokedSaid(name))
	// What its key reaches now, asked of the hub with it, where it is on this
	// machine: a right that came another way, such as by a group, shows here.
	if own := filepath.Clean(c.Config) + "-agent-" + name; exists(own) {
		changes, reads := reachOf(cubclient.Client{Cub: cub, Config: own, Context: name})
		if len(changes) == 0 && len(reads) == 0 {
			fmt.Println(checkedNothing)
		} else {
			fmt.Printf("Checked with its key: ConfigHub still gives it:\n")
			printReach(changes, reads)
		}
	}
	return nil
}

func stringsOfSetting(value any) []string {
	if values, ok := value.([]string); ok {
		return values
	}
	var result []string
	if values, ok := value.([]any); ok {
		for _, v := range values {
			if s, ok := v.(string); ok {
				result = append(result, s)
			}
		}
	}
	return result
}
