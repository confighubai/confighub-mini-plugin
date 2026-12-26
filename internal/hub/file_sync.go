package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

type syncEvent struct {
	Event   string `json:"hook_event_name"`
	Session string `json:"session_id"`
	Cwd     string `json:"cwd"`
	Prompt  string `json:"prompt"`
}

func proposerIdentity(c cubclient.Client) error {
	// The server's /me answer, not the editable name of a local context, decides
	// which identity the hook would use. Never run file changes on the owner key.
	raw, err := c.Run("api", "GET", "me")
	var me map[string]any
	if err == nil {
		err = json.Unmarshal(raw, &me)
	}
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strMap(me, "ExternalID"), "confighub:serviceaccount:") || !strings.HasSuffix(strMap(me, "Username"), "@serviceaccount.confighub.dev") {
		return fmt.Errorf("a fresh restricted agent session is required; the file hook never uses an owner sign-in")
	}
	return nil
}

func strMap(m map[string]any, key string) string { s, _ := m[key].(string); return s }

// agentHook keeps recording first, then optionally sends adopted file edits to
// the native hub. Starting a first hub from a direct Codex request and automatic
// arrival are separate from file sync.
// What it says of a hub change goes to the person and to the agent in the
// same words, so that neither is told something the other was not.
func agentHook(pkg string, input io.Reader, output io.Writer, codex bool) {
	raw, err := io.ReadAll(input)
	if err != nil {
		return
	}
	var event syncEvent
	_ = json.Unmarshal(raw, &event)
	// Refresh cached Cloud Hub field locks once on SessionStart when CONFIGHUB_SPACE
	// + Hub auth are configured (1.2s bounded, strictly fail-open) so fresh Coder /
	// Daytona containers inherit team locks automatically while PreToolUse stays <7 ms offline.
	if event.Event == "SessionStart" {
		syncHubLocksBestEffort(event.Cwd)
	}
	// The next agent is told of a value a person refused, read from the hub
	// with the agent's own key where the owner set that key up for this
	// folder's hooks; the plugin reads what cub mini refuse left on this
	// machine as well.
	journal.HubRefusals = func(app string) []journal.Refusal {
		c, err := hookClient(os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT"))
		if err != nil {
			return nil
		}
		found, err := promote.Refusals(c, app)
		if err != nil {
			return nil
		}
		return found
	}
	journal.ReadProposalWait = func(order, id string) (journal.WaitUpdate, error) {
		cfg, role := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
		c, err := hookClient(cfg, role)
		if err != nil {
			return journal.WaitUpdate{}, err
		}
		// Startup must stay responsive even when this hub is offline.
		ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
		defer cancel()
		c.RequestContext = ctx
		return promote.ReadWait(c, order, id)
	}
	var recorded bytes.Buffer
	if codex {
		journal.CodexHook(bytes.NewReader(raw), &recorded)
	} else {
		journal.Hook(bytes.NewReader(raw), &recorded)
	}
	notice, told := "", ""
	var arrivalOutput bytes.Buffer
	var arrived string
	arrivalErr := captureStdout(&arrivalOutput, func() error {
		if codex && arrivalEnabled() {
			return fmt.Errorf("arrival currently requires the prepared Claude native profile; no hub was started")
		}
		if codex {
			arrived = startRequestedCodexHub(event)
			return nil
		}
		noteSessionStart(event)
		return attempt(func() {
			check(prepareAfterYes(pkg, event))
			var e error
			arrived, e = arrive(pkg, event)
			check(e)
		})
	})
	if arrivalErr != nil {
		notice = "ConfigHub: arrival did not complete: " + arrivalErr.Error()
	} else {
		notice = arrived
	}
	if event.Event == "PostToolUse" || (codex && event.Event == "UserPromptSubmit") {
		told = arrived
	}
	if codex && told == "" {
		told = codexReuseContext(event)
	}
	if fileSyncOn(event) && (event.Event == "PostToolUse" || event.Event == "Stop") {
		if line := syncAdoptedFiles(pkg, event); line != (syncLine{}) {
			if notice != "" {
				notice += "\n"
			}
			notice += line.person
			if event.Event == "PostToolUse" {
				if told != "" {
					told += "\n"
				}
				told += line.agent
			}
		}
	}
	context := fileSyncContext(pkg, event)
	if context == "" {
		context = told
	}
	if notice == "" && context == "" {
		_, _ = output.Write(recorded.Bytes())
		return
	}
	reply := map[string]any{}
	if recorded.Len() > 0 && json.Unmarshal(recorded.Bytes(), &reply) != nil {
		_, _ = output.Write(recorded.Bytes())
		return
	}
	if context != "" {
		specific, _ := reply["hookSpecificOutput"].(map[string]any)
		if specific == nil {
			specific = map[string]any{"hookEventName": event.Event}
		}
		if old, _ := specific["additionalContext"].(string); old != "" {
			context = old + "\n" + context
		}
		specific["additionalContext"] = context
		reply["hookSpecificOutput"] = specific
	}
	if notice != "" {
		old, _ := reply["systemMessage"].(string)
		if old != "" {
			notice = old + "\n" + notice
		}
		reply["systemMessage"] = notice
	}
	_ = json.NewEncoder(output).Encode(reply)
}

// fileSyncOn says whether this folder's file edits go to its hub: the setting
// is on, and the person has not said no to a hub for this project. A
// remembered decline stops the sending as it stops arrival.
func fileSyncOn(event syncEvent) bool {
	if os.Getenv("CUB_MINI_FILE_SYNC") != "1" {
		return false
	}
	project := journal.Project(event.Cwd)
	resolved, err := filepath.EvalSymlinks(project)
	declined := journal.HubSuggestionsDeclined(project) || (err == nil && journal.HubSuggestionsDeclined(resolved))
	return !declined
}

// fileSyncContext is what the agent is told, once in a session, of a folder
// whose files a hub also keeps: that it is so, and where to read it. It gives
// no order and foretells nothing: told beforehand what a save would do,
// agents stopped to ask before ordinary edits. What an edit did is said
// when it has happened, to the person and the agent alike.
// Where the sending was turned off for the folder, it is told that instead:
// a person who had it turned off asked the next session to confirm it, and
// with nothing to read the agent could not, and stopped.
func fileSyncContext(pkg string, event syncEvent) string {
	if event.Event != "UserPromptSubmit" || event.Session == "" || filepath.Base(event.Session) != event.Session {
		return ""
	}
	project := journal.Project(event.Cwd)
	app := journal.AdoptedName(project)
	if app == "" {
		return ""
	}
	on := fileSyncOn(event)
	// Off is said only where a hub was arriving or taking edits: a profile
	// that names the person's configuration is such a folder's.
	if !on && os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG") == "" {
		return ""
	}
	if on {
		c, err := hookClient(os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT"))
		if err != nil || proposerIdentity(c) != nil {
			return ""
		}
	}
	stateDir := filepath.Join(journal.Dir(), "file-sync")
	told := filepath.Join(stateDir, cubclient.SHA([]byte(project+"\x00"+event.Session))+".told")
	if exists(told) {
		return ""
	}
	if os.MkdirAll(stateDir, 0700) == nil {
		_ = os.WriteFile(told, nil, 0600)
	}
	if !on {
		return fileSyncOffTold
	}
	return fileSyncTold(app)
}

// fileSyncOffTold is what a session is told of a folder the sending was
// turned off for, so that "is it still off?" has an answer.
const fileSyncOffTold = "ConfigHub: sending this folder's settings files to the hub is off, as was asked for this folder: an edit here stays in its file. The plugin still keeps its own record on this machine of what agents change; that record is not the hub."

func fileSyncTold(app string) string {
	return "ConfigHub: this folder's settings files are also kept in a hub on this machine, as the app " + app + ", each change with the request behind it. The hub is a record: it deploys nothing and changes no file. To read what it holds and what waits for the person's approval: cub mini waiting. To turn this off for the folder: cub mini changes --arrival off."
}

// syncLine is what one file edit did in the hub, said to the person and to
// the agent. The agent's copy holds the person's line word for word, so that
// an agent which repeats it to her repeats what she was shown. Where her
// line says "your", the agent's copy is led by shownLead.
type syncLine struct{ person, agent string }

// shownLead goes before the person's line in the agent's copy when the line
// says "your": it says whose "your" is, in place of a second wording of the
// line. With two wordings, an agent quoted its own to a person who had been
// shown the other.
const shownLead = `ConfigHub showed the person this line, word for word; "your" in it is the person's: `

func bothSay(text string) syncLine { return syncLine{text, text} }

func syncAdoptedFiles(pkg string, event syncEvent) syncLine {
	project := journal.Project(event.Cwd)
	app := journal.AdoptedName(project)
	if app == "" || event.Session == "" || filepath.Base(event.Session) != event.Session {
		return syncLine{}
	}
	evidence := journal.SessionView(project, event.Session)
	if evidence.EnvEdits == 0 {
		return syncLine{}
	}
	// This is only a deduplication marker. Native key rights and approval gates
	// decide every write; changing the marker cannot grant any right.
	stateDir := filepath.Join(journal.Dir(), "file-sync")
	stamp := filepath.Join(stateDir, cubclient.SHA([]byte(project+"\x00"+event.Session))+".json")
	var done struct {
		Edits int `json:"edits"`
	}
	if b, err := os.ReadFile(stamp); err == nil {
		_ = json.Unmarshal(b, &done)
	}
	if done.Edits >= evidence.EnvEdits {
		return syncLine{}
	}
	mark := func() {
		if os.MkdirAll(stateDir, 0700) == nil {
			b, _ := json.Marshal(map[string]int{"edits": evidence.EnvEdits})
			_ = os.WriteFile(stamp, b, 0600)
		}
	}
	cfg, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	c, err := hookClient(cfg, context)
	if err != nil {
		mark()
		return bothSay("ConfigHub: the file is saved; the hub did not take the edit, as this session is not the one set up to send it.")
	}
	if err := proposerIdentity(c); err != nil {
		mark()
		return bothSay("ConfigHub: the file is saved; the hub did not take the edit, as a hook never sends one with the owner's sign-in. A fresh session sends it.")
	}
	// The request is the reason, as its opening sentences: the hub keeps why
	// a value was asked for, not everything the agent was told.
	why := journal.FirstSentence(evidence.Prompt, 200)
	if strings.TrimSpace(why) == "" {
		why = "Agent edited the adopted app's environment settings"
	}
	var changed bytes.Buffer
	var outcome promote.FileOutcome
	// Upload's display is captured; the person gets one action notice, never a
	// second JSON document or a transcript of implementation commands.
	// Journal recording stays in the session's config. Only the native write
	// uses the owner-pinned proposer config; it contains no owner identity.
	os.Setenv("CUB_CONFIG", c.Config)
	os.Setenv("CUB_CONTEXT", c.Context)
	err = captureStdout(&changed, func() error {
		return attempt(func() {
			var e error
			outcome, e = promote.UploadOutcome(c.Cub, []string{project, "--component", app, "--change-desc", why})
			check(e)
		})
	})
	os.Setenv("CUB_CONFIG", cfg)
	os.Setenv("CUB_CONTEXT", context)
	mark()
	if err != nil {
		return bothSay("ConfigHub: the file is saved; the hub did not take the edit. cub mini waiting says what the hub holds.")
	}
	for _, order := range outcome.Orders {
		if err := journal.NoteWait(project, event.Session, order, time.Now()); err != nil {
			break
		}
	}
	return syncSaid(outcome)
}

// syncSaid is the one line for what an edit did: which copy has which value
// now, and which value waits for the person. It says "copy" and "in the
// hub" each time: the file on disk already holds the new value, and
// "production keeps 120" read as a promise about what runs.
func syncSaid(o promote.FileOutcome) syncLine {
	if o.OwnerSetup {
		return bothSay("ConfigHub: the file is saved; the hub did not take the production value, as production's own values are not set up to take proposals from files. Production is unchanged.")
	}
	values := func(changes []promote.FileChange, copy string, was bool) string {
		var parts []string
		for _, ch := range changes {
			if ch.Copy != copy {
				continue
			}
			part := ch.Key + "=" + ch.To
			if was && ch.From != "" {
				part += " (was " + ch.From + ")"
			}
			parts = append(parts, part)
		}
		return strings.Join(parts, ", ")
	}
	keeps := func() string {
		var parts []string
		for _, ch := range o.Proposed {
			if ch.Copy == "live" && ch.From != "" {
				parts = append(parts, ch.Key+"="+ch.From)
			}
		}
		if len(parts) == 0 {
			return "the hub's production copy is unchanged until then"
		}
		return "the hub's production copy keeps " + strings.Join(parts, ", ") + " until then"
	}
	staging, production := values(o.Stored, "staging", true), values(o.Proposed, "live", false)
	say := func() string {
		var parts []string
		if staging != "" {
			text := "staging's copy in the hub now has " + staging + ", with the request as its reason"
			if production == "" {
				text += ". The production copy is unchanged."
			} else {
				text += "."
			}
			parts = append(parts, text)
		}
		if production != "" {
			parts = append(parts, production+" for production waits in the hub for your approval; "+keeps()+". To see or approve it, in a terminal: "+journal.PersonCub(os.Getenv("CUB_CONFIG"))+" mini waiting")
		}
		if len(parts) == 0 {
			return ""
		}
		return "ConfigHub: " + strings.Join(parts, " ")
	}
	person := say()
	if person == "" || production == "" {
		return bothSay(person)
	}
	return syncLine{person: person, agent: shownLead + person}
}

// Hooks run in a dedicated process; no other goroutine writes product output.
func captureStdout(dst io.Writer, work func() error) error {
	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { _, _ = io.Copy(dst, reader); _ = reader.Close(); close(done) }()
	os.Stdout = writer
	defer func() { os.Stdout = original; _ = writer.Close(); <-done }()
	return work()
}

// Only the owner setup writes this binding. Hooks must never execute a program
// selected by PATH or a proposer-writable plugin registration outside the
// client's sandbox.
func saveHookPackage(owner, role, own, pkg string, hookConfigs ...string) error {
	path := filepath.Join(owner, "agent-hook-packages", role+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	binding := map[string]string{"config": own, "package": pkg}
	if cubBin := findCubBinary(owner); cubBin != "" {
		if absCub, err := filepath.Abs(cubBin); err == nil {
			binding["cub"] = absCub
		}
	}
	if len(hookConfigs) > 0 {
		binding["hook_config"] = hookConfigs[0]
	} else if old, err := os.ReadFile(path); err == nil {
		var previous map[string]string
		if json.Unmarshal(old, &previous) == nil && previous["config"] == own {
			binding["hook_config"] = previous["hook_config"]
			if binding["cub"] == "" && previous["cub"] != "" {
				binding["cub"] = previous["cub"]
			}
		}
	}
	body, _ := json.Marshal(binding)
	return os.WriteFile(path, body, 0600)
}

func hookClient(cfg, role string) (cubclient.Client, error) {
	suffix := "-agent-" + role
	if role == "" || !strings.HasSuffix(cfg, suffix) || filepath.Base(role) != role {
		return cubclient.Client{}, fmt.Errorf("the assigned proposer profile is required")
	}
	owner := strings.TrimSuffix(cfg, suffix)
	var binding struct {
		Config     string `json:"config"`
		Package    string `json:"package"`
		Cub        string `json:"cub"`
		HookConfig string `json:"hook_config"`
	}
	body, err := os.ReadFile(filepath.Join(owner, "agent-hook-packages", role+".json"))
	if err != nil || json.Unmarshal(body, &binding) != nil || binding.Config != cfg {
		return cubclient.Client{}, fmt.Errorf("owner setup must refresh the hook binding")
	}
	cubBin := ""
	switch {
	case wholePackage(binding.Package):
		cubBin = filepath.Join(binding.Package, "bin", "cub")
	case filepath.IsAbs(binding.Cub) && runnable(binding.Cub):
		cubBin = binding.Cub
	default:
		return cubclient.Client{}, fmt.Errorf("owner setup must refresh the hook binding")
	}
	expected := filepath.Join(owner, "agent-hook-profiles", "proposer-agent-"+role)
	if binding.HookConfig != expected {
		return cubclient.Client{}, fmt.Errorf("owner setup must refresh the protected proposer configuration")
	}
	return cubclient.Client{Cub: cubBin, Config: expected, Context: role}, nil
}
