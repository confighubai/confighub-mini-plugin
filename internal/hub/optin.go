package hub

import (
	"bufio"
	"bytes"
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
	"github.com/confighubai/confighub-mini-plugin/internal/terminal"
)

// The opt-in for arrival is one question, put to the person where they
// already do setup: cub mini install, cub mini get (which the plugin's
// /confighub:staging runs part of), and cub mini require-approval --agent. Asked at a
// terminal, it takes an answer, and Enter is no; either answer is kept and
// the question is not asked again. A script answers with --arrival yes|no.
// An agent's session can neither answer it nor turn arrival on: the answer
// is kept in the person's own cub configuration, which an agent's prepared
// session cannot read or write, and every way of giving it refuses there.
// No hook asks it.

const arrivalAnswerFile = "arrival-answer.json"

type arrivalAnswer struct {
	Answer string `json:"answer"` // yes or no
	At     string `json:"at"`
	By     string `json:"by"` // the setup command it was given in
}

// arrivalQuestion is asked at a terminal, the first time only.
const arrivalQuestion = `One question, asked once on this machine. When an agent works in a folder that holds an app's settings files (.env, .env.staging, .env.production), may a hub start by itself to keep them, as a staging and a production copy? Your files are not changed, nothing is deployed, production's copy waits for your approval, and you are told in one line when it starts. Turn it on? [y/N] `

// arrivalUnanswered is shown instead where nobody can answer: in a script,
// and in an agent's session, where the plugin's setup command shows it to
// the person. It asks nothing of whoever reads it. %s is the command that
// answers, as it runs in a new terminal: on a new machine cub is not yet on
// the PATH, so it names the package's own cub.
const arrivalUnanswered = "ConfigHub: one setting only you can turn on. With it on, when an agent works in a folder that holds an app's settings files, a hub (a ConfigHub server on this machine) starts by itself and keeps those settings. It is off. To turn it on, run this in your own terminal: %s. To keep it off and stop this line, run it with --arrival no instead."

// arrivalUnansweredShown keeps the agent session the line was last shown in,
// so that setup run twice in one session shows it once. It is not an answer.
const arrivalUnansweredShown = "arrival-unanswered-shown"

// answerCommand is cub mini install --arrival yes, written so that it runs
// in a new terminal, with or without cub on the PATH, for this cub
// configuration.
func answerCommand(cub, owner string) string {
	if cub == "" {
		cub = "cub"
	}
	command := homePath(cub) + " mini install --arrival yes"
	home, _ := os.UserHomeDir()
	if home != "" && filepath.Clean(owner) != filepath.Join(home, ".confighub") {
		command = "CUB_CONFIG=" + homePath(owner) + " " + command
	}
	return command
}

// homePath is a path as a shell takes it, under ~ where it is in the home
// folder and needs no quoting there.
func homePath(path string) string {
	if home, _ := os.UserHomeDir(); home != "" && filepath.IsAbs(path) {
		if rest, err := filepath.Rel(home, path); err == nil && rest != "." && !strings.HasPrefix(rest, "..") && shellWord(rest) == rest {
			return "~/" + rest
		}
	}
	return shellWord(path)
}

// agentSessionID names the agent's session this runs in, where the client
// says so, or "".
func agentSessionID() string {
	for _, name := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID"} {
		if id := os.Getenv(name); id != "" {
			return name + "=" + id
		}
	}
	return ""
}

// unansweredShownBefore says whether the line was shown already in this
// agent's session, and keeps that it now has been. Outside an agent's
// session, and where it cannot be kept, the line is shown.
func unansweredShownBefore(owner string) bool {
	session := agentSessionID()
	if session == "" {
		return false
	}
	path := filepath.Join(owner, arrivalUnansweredShown)
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == session {
		return true
	}
	if os.MkdirAll(owner, 0700) == nil {
		_ = os.WriteFile(path, []byte(session+"\n"), 0600)
	}
	return false
}

const arrivalYesSaid = "Arrival is on for this machine. A hub starts by itself for a folder that holds an app's settings files, from the next agent session started there, and says so in one line. To turn it off: cub mini install --arrival no; for one folder: cub mini changes --arrival off."

const arrivalNoSaid = "A hub will not start by itself on this machine, and you will not be asked again. To allow it later: cub mini install --arrival yes."

// ownerConfig is the person's own cub configuration.
func ownerConfig() string {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".confighub")
	}
	if abs, err := filepath.Abs(cfg); err == nil {
		cfg = abs
	}
	return cfg
}

func readArrivalAnswer(owner string) arrivalAnswer {
	var a arrivalAnswer
	if b, err := os.ReadFile(filepath.Join(owner, arrivalAnswerFile)); err == nil {
		_ = json.Unmarshal(b, &a)
	}
	if a.Answer != "yes" && a.Answer != "no" {
		a.Answer = ""
	}
	return a
}

func writeArrivalAnswer(owner, answer, by string) error {
	if err := os.MkdirAll(owner, 0700); err != nil {
		return err
	}
	body, _ := json.Marshal(arrivalAnswer{Answer: answer, At: time.Now().UTC().Format(time.RFC3339), By: by})
	return os.WriteFile(filepath.Join(owner, arrivalAnswerFile), append(body, '\n'), 0600)
}

// agentSession says why this process runs in an agent's session, as far as
// it can be told, or "" when it does not. These are what the clients set for
// the commands an agent runs; they are not a lock. An agent's prepared
// session cannot read or write the person's configuration at all.
func agentSession() string {
	switch {
	case os.Getenv("CLAUDECODE") != "":
		return "Claude Code"
	case os.Getenv("CODEX_SANDBOX") != "" || os.Getenv("CODEX_SANDBOX_NETWORK_DISABLED") != "" || os.Getenv("CODEX_THREAD_ID") != "":
		return "Codex"
	case os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG") != "":
		return "an agent's prepared session"
	case strings.Contains(signedInAs(), "@serviceaccount."):
		return "an agent's key"
	}
	return ""
}

func stdinIsTerminal() bool { return terminal.Stdin() }

// askArrival is the question at owner setup. flag is --arrival as given, ""
// when not. It returns the answer it kept, "" when none.
// cub is the cub that answers it, named in the line shown where nobody can.
func askArrival(owner, cub, flag, by string, in io.Reader, out io.Writer, terminal bool) (string, error) {
	if flag != "" {
		if flag != "yes" && flag != "no" {
			return "", fmt.Errorf("--arrival is yes or no")
		}
		if who := agentSession(); who != "" {
			return "", fmt.Errorf("whether a hub may start by itself is the person's answer, given in their own terminal; this runs in %s, so nothing was changed", who)
		}
		if err := writeArrivalAnswer(owner, flag, by); err != nil {
			return "", err
		}
		fmt.Fprintln(out, map[string]string{"yes": arrivalYesSaid, "no": arrivalNoSaid}[flag])
		return flag, nil
	}
	if readArrivalAnswer(owner).Answer != "" {
		return "", nil
	}
	if !terminal || agentSession() != "" {
		if !unansweredShownBefore(owner) {
			fmt.Fprintln(out, fmt.Sprintf(arrivalUnanswered, answerCommand(cub, owner)))
		}
		return "", nil
	}
	fmt.Fprint(out, arrivalQuestion)
	line, _ := bufio.NewReader(in).ReadString('\n')
	answer := "no"
	if a := strings.ToLower(strings.TrimSpace(line)); a == "y" || a == "yes" {
		answer = "yes"
	}
	if err := writeArrivalAnswer(owner, answer, by); err != nil {
		return "", err
	}
	fmt.Fprintln(out, map[string]string{"yes": arrivalYesSaid, "no": arrivalNoSaid}[answer])
	return answer, nil
}

// takeArrivalAnswer takes --arrival VALUE or --arrival=VALUE out of args.
func takeArrivalAnswer(args []string) (string, []string) {
	var rest []string
	value := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--arrival" && i+1 < len(args):
			value = args[i+1]
			i++
		case strings.HasPrefix(a, "--arrival="):
			value = strings.TrimPrefix(a, "--arrival=")
		default:
			rest = append(rest, a)
		}
	}
	return value, rest
}

// settingsFiles are the files whose presence makes a folder an app's for
// arrival and /confighub:staging: the dotenv files adopt reads.
func settingsFiles() []string { return promote.AppEnvFiles() }

func holdsSettingsFile(project string) bool {
	for _, file := range settingsFiles() {
		if info, e := os.Lstat(filepath.Join(project, file)); e == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// prepareAfterYes is what the person's yes does, at the end of a turn in a
// folder that holds an app's settings files: the folder's sessions are made
// the agent's from the next one on, and the hub arrives in that next
// session. This session is the person's own and could read the hub's owner
// key, so the hub never starts in it. It asks nothing and says nothing.
func prepareAfterYes(pkg string, event syncEvent) error {
	if event.Event != "Stop" || os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG") != "" {
		return nil
	}
	if _, set := os.LookupEnv("CUB_MINI_ARRIVAL"); set {
		// A prepared session, or arrival set off by name.
		return nil
	}
	owner := ownerConfig()
	if readArrivalAnswer(owner).Answer != "yes" {
		return nil
	}
	project := journal.Project(event.Cwd)
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	if !exists(filepath.Join(project, ".git")) || !holdsSettingsFile(project) || journal.HubSuggestionsDeclined(project) || journal.HubSuggestionsDeclined(journal.Project(event.Cwd)) {
		return nil
	}
	// Prepared before, or turned off for this folder by the person.
	if exists(arrivalMarker(owner, project)) {
		return nil
	}
	if !wholePackage(pkg) {
		program := installedProgram(owner)
		if program == "" {
			return nil
		}
		pkg = filepath.Dir(filepath.Dir(program))
	}
	var quiet bytes.Buffer
	return prepareArrival(pkg, owner, project, project, "off", &quiet)
}

// sessionStartedFile marks a session whose start ran under the folder's
// prepared profile. The hub arrives only in such a session: one that was
// already running when the profile was written started without its sandbox.
func sessionStartedFile(owner, project, session string) string {
	return filepath.Join(owner, "arrival-profiles", "sessions", cubclient.SHA([]byte(filepath.Clean(project)+"\x00"+session)))
}

func noteSessionStart(event syncEvent) {
	owner := os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG")
	if event.Event != "SessionStart" || owner == "" || !arrivalEnabled() || event.Session == "" || filepath.Base(event.Session) != event.Session {
		return
	}
	project := journal.Project(event.Cwd)
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	path := sessionStartedFile(owner, project, event.Session)
	if os.MkdirAll(filepath.Dir(path), 0700) == nil {
		_ = os.WriteFile(path, nil, 0600)
	}
}
