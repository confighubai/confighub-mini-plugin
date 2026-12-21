package promote

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// adoptRecord is a folder and the plugin's record of it, written by the
// plugin's own hook as Claude Code calls it, signed as it writes.
type adoptRecord struct {
	t            *testing.T
	cfg, project string
}

func newAdoptRecord(t *testing.T) adoptRecord {
	t.Helper()
	r := adoptRecord{t: t, cfg: t.TempDir(), project: t.TempDir()}
	if resolved, err := filepath.EvalSymlinks(r.project); err == nil {
		r.project = resolved
	}
	if out, err := exec.Command("git", "-C", r.project, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	t.Setenv("CUB_CONFIG", r.cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", r.project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_SIGN", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_TELL", "0")
	return r
}

func (r adoptRecord) hook(session string, ev map[string]any) {
	ev["session_id"], ev["cwd"] = session, r.project
	b, _ := json.Marshal(ev)
	var out bytes.Buffer
	journal.Hook(bytes.NewReader(b), &out)
}

// agentWrites is one agent turn that writes file, in dir under the project.
func (r adoptRecord) agentWrites(session, file, content string) {
	r.t.Helper()
	path := filepath.Join(r.project, file)
	r.hook(session, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Write " + file})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.hook(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": path, "content": content}})
	r.hook(session, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Wrote " + file + "."})
}

// wrote is the rule as cub mini adopt applies it to the app in dir, run
// with the cub configuration config.
func (r adoptRecord) wrote(dir, config string) (string, bool) {
	resolved, records := recordFolders(dir)
	return agentWroteStartIn(records, resolved, recordConfigs(config), false)
}

// cub mini adopt marks production's copy by arrival's rule: where the record
// shows an agent wrote a file production's values are made from. Files the
// person kept, a staging file, and no record at all leave it unmarked. The
// record is found whoever runs adopt: the person, the agent on the person's
// sign-in, or the agent on its own key, whose record is kept beside the
// person's configuration; and for an app in a folder of the repository.
func TestAdoptReadsWhoWroteProductionsFilesByArrivalsRule(t *testing.T) {
	r := newAdoptRecord(t)
	if err := os.WriteFile(filepath.Join(r.project, ".env"), []byte("PORT=3000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, wrote := r.wrote(r.project, r.cfg); wrote {
		t.Fatal("a file the person kept, with no record of an agent writing it, was taken as an agent's")
	}
	r.agentWrites("staging-only", ".env.staging", "PORT=3001\n")
	if _, wrote := r.wrote(r.project, r.cfg); wrote {
		t.Fatal("a staging file an agent wrote marked production")
	}
	r.agentWrites("1a2b3c4d5e6f", ".env.production", "PORT=3000\nGREETING=hello from production\n")
	who, wrote := r.wrote(r.project, r.cfg)
	if !wrote || !strings.Contains(who, "an agent") || !strings.Contains(who, "in .env.production") || !strings.Contains(who, "session 1a2b3c4d") {
		t.Fatalf("the agent's .env.production was not seen, or not named: %q %v", who, wrote)
	}
	// Adopt run on the agent's own key reads the person's record too.
	agent := r.cfg + "-agent-greet-agent"
	if who2, wrote := r.wrote(r.project, agent); !wrote || who2 != who {
		t.Fatalf("adopt on the agent's key did not read the person's record: %q", who2)
	}
	// And adopt on the person's sign-in reads the agent's record.
	r2 := newAdoptRecord(t)
	t.Setenv("CUB_CONFIG", r2.cfg+"-agent-web-agent")
	r2.agentWrites("agentkey1", ".env", "PORT=3000\n")
	if _, wrote := r2.wrote(r2.project, r2.cfg); !wrote {
		t.Fatal("adopt on the person's sign-in did not read the record kept in the agent's configuration")
	}
	// An app in a folder of the repository, whose session's record is kept
	// for the repository.
	r3 := newAdoptRecord(t)
	r3.agentWrites("subfolder1", filepath.Join("greeter", ".env.production"), "PORT=3000\n")
	if _, wrote := r3.wrote(filepath.Join(r3.project, "greeter"), r3.cfg); !wrote {
		t.Fatal("an app in a folder of the repository was not seen as written by an agent")
	}
	if _, wrote := r3.wrote(r3.project, r3.cfg); wrote {
		t.Fatal("a file in another folder of the repository marked the app at its root")
	}
}

// An agent that runs on the person's sign-in can change the record. A record
// that was altered cannot say an agent did not write the files, so they are
// taken as an agent's, by name: the entry removed, the entry altered to name
// another file, or the session removed whole.
func TestARecordAlteredIsTakenAsAnAgentsWrite(t *testing.T) {
	alterations := map[string]func(r adoptRecord, entries string){
		"the agent's entry for the file removed": func(r adoptRecord, entries string) {
			b, _ := os.ReadFile(entries)
			var kept []string
			for _, l := range strings.Split(string(b), "\n") {
				if !strings.Contains(l, ".env.production") {
					kept = append(kept, l)
				}
			}
			os.WriteFile(entries, []byte(strings.Join(kept, "\n")), 0o600)
		},
		"the entry altered to name another file": func(r adoptRecord, entries string) {
			b, _ := os.ReadFile(entries)
			os.WriteFile(entries, bytes.ReplaceAll(b, []byte(".env.production"), []byte("README.txt.....")), 0o600)
		},
		"the session removed whole": func(r adoptRecord, entries string) {
			os.RemoveAll(filepath.Dir(entries))
		},
	}
	for name, alter := range alterations {
		t.Run(name, func(t *testing.T) {
			r := newAdoptRecord(t)
			r.agentWrites("tamper01", ".env.production", "PORT=3000\n")
			matches, _ := filepath.Glob(filepath.Join(r.cfg, "agent-changes", "*", "tamper01", "entries.jsonl"))
			if len(matches) != 1 {
				t.Fatalf("no record to alter: %v", matches)
			}
			alter(r, matches[0])
			if _, wrote := journal.AgentWrote(r.project, []string{".env.production"}); wrote && name != "the entry altered to name another file" {
				t.Logf("the record still shows the write after %s", name)
			}
			who, wrote := r.wrote(r.project, r.cfg)
			if !wrote || !strings.Contains(who, "altered") {
				t.Fatalf("after %s, production was taken as the person's own: %q %v", name, who, wrote)
			}
		})
	}
}

// The agent wrote the file, and the person then edited it by hand: as in
// arrival, the values are still starting values an agent wrote. The person's
// later edit does not make them the person's own; the person approves them.
func TestAFileAnAgentWroteAndThePersonEditedStaysMarked(t *testing.T) {
	r := newAdoptRecord(t)
	r.agentWrites("agentfirst", ".env.production", "PORT=3000\n")
	// The person's edit, outside any agent session, as the record keeps it.
	os.WriteFile(filepath.Join(r.project, ".env.production"), []byte("PORT=4000\n"), 0o600)
	r.hook("later", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "I changed the port myself"})
	r.hook("later", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Noted."})
	if who, wrote := r.wrote(r.project, r.cfg); !wrote || !strings.Contains(who, "session agentfir") {
		t.Fatalf("a file an agent wrote first, then the person edited, was taken as the person's: %q %v", who, wrote)
	}
}

// startingHub is a hub's answers for one marked copy, greet-live, which the
// change order greet-base/adopt shows. attestation create records the
// approval as the hub would, so that it counts afterwards.
type startingHub struct {
	t   *testing.T
	dir string
	c   cubclient.Client
}

func newStartingHub(t *testing.T, mark StartingValues, head int, user, orderState string) startingHub {
	t.Helper()
	h := startingHub{t: t, dir: t.TempDir()}
	body, _ := json.Marshal(mark)
	space, _ := json.Marshal(map[string]any{"Space": map[string]any{"Slug": "greet-live", "Annotations": map[string]any{startingKey: string(body)}}})
	files := map[string]string{
		"space.json":        string(space),
		"revisions.json":    `[{"Revision":{"RevisionNum":` + itoa(mark.Revision) + `,"Attestations":{}}}]`,
		"attestations.json": "[]",
		"units.json":        `[{"Unit":{"Slug":"app","HeadRevisionNum":` + itoa(head) + `}}]`,
		"context.json":      `{"coordinate":{"user":"` + user + `"}}`,
		"order.json":        `{"ChangeOrder":{"Slug":"adopt","State":"` + orderState + `"}}`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(h.dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
echo "$*" >> "$HUB/log"
case "$3 $4" in
  "space get") cat "$HUB/space.json" ;;
  "revision list") cat "$HUB/revisions.json" ;;
  "attestation list") cat "$HUB/attestations.json" ;;
  "unit list") cat "$HUB/units.json" ;;
  "context get") cat "$HUB/context.json" ;;
  "serviceaccount list") echo '[]' ;;
  "changeorder get") cat "$HUB/order.json" ;;
  "attestation create")
    rev=""; prev=""
    for a in "$@"; do [ "$prev" = "--revision" ] && rev="$a"; prev="$a"; done
    user=$(sed 's/.*"user":"\([^"]*\)".*/\1/' "$HUB/context.json")
    echo '[{"Attestation":{"AttestationID":"a1","Type":"Approval","Result":"Pass","UserID":"'"$user"'","CreatedAt":"2026-11-11T10:20:00Z"}}]' > "$HUB/attestations.json"
    echo '[{"Revision":{"RevisionNum":'"$rev"',"Attestations":{"a1":""}}}]' > "$HUB/revisions.json"
    echo '{}' ;;
  *) echo "unexpected request: $*" >&2; exit 1 ;;
esac
`
	cub := filepath.Join(t.TempDir(), "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUB", h.dir)
	h.c = cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	return h
}


func (h startingHub) attested() string {
	b, _ := os.ReadFile(filepath.Join(h.dir, "log"))
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "attestation create") {
			return l
		}
	}
	return ""
}

func stdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, _ := os.Pipe()
	saved := os.Stdout
	os.Stdout = w
	err := fn()
	w.Close()
	os.Stdout = saved
	b, _ := io.ReadAll(r)
	return string(b), err
}

func adoptOrderShowing(head int) waitingOrder {
	return waitingOrder{base: "greet-base", name: "adopt", scope: []string{"greet-live"},
		heads:   []string{"greet-live:app@" + itoa(head)},
		changes: [][]string{{"app: GREETING=\"hello from production\" stays, kept as this copy's own"}}}
}

func adoptMark() StartingValues {
	return StartingValues{Unit: "app", Revision: 4, WrittenBy: "an agent in session 1a2b3c4d, 2026-11-11 10:02 UTC, in .env.production", Approvers: []string{person}, Order: "greet-base/adopt"}
}

// The approval the journey already asks for, cub mini approve
// greet-base/adopt, also approves production's starting values when it
// showed that exact revision: one command, no more. It records ConfigHub's
// own approval of that revision, with what was read, and afterwards the
// copy may be delivered.
func TestApprovingTheAdoptOrderApprovesTheStartingValuesItShowed(t *testing.T) {
	h := newStartingHub(t, adoptMark(), 4, person, "InProgress")
	out, err := stdout(t, func() error { return coverStarting(h.c, adoptOrderShowing(4), "Read and approved") })
	if err != nil {
		t.Fatal(err)
	}
	line := h.attested()
	if !strings.Contains(line, "--revision 4") || !strings.Contains(line, "--space greet-live") || !strings.Contains(line, "hello from production") {
		t.Fatalf("the starting values' approval was not recorded against revision 4 with what was read: %q", line)
	}
	if !strings.Contains(out, "Approved revision 4 of greet-live/app too, its starting values") {
		t.Fatalf("the person is not told: %q", out)
	}
	if err := MayDeliver(h.c, "greet-live", "not pulled"); err != nil {
		t.Fatalf("after the approval, delivery still refuses: %v", err)
	}
}

// What the approval showed, and what production holds when it is given, must
// be the marked revision. Where production changed between waiting and
// approve, the approval does not cover the new values, and says so.
func TestAnApprovalThatShowedAnotherRevisionDoesNotCoverTheStartingValues(t *testing.T) {
	for name, c := range map[string]struct{ shown, now int }{
		"changed before approve read it": {5, 5},
		"changed while the person read":  {4, 5},
	} {
		t.Run(name, func(t *testing.T) {
			h := newStartingHub(t, adoptMark(), c.now, person, "InProgress")
			out, err := stdout(t, func() error { return coverStarting(h.c, adoptOrderShowing(c.shown), "Read") })
			if err != nil {
				t.Fatal(err)
			}
			if line := h.attested(); line != "" {
				t.Fatalf("an approval of what was not shown was recorded: %q", line)
			}
			if !strings.Contains(out, "This approval does not cover greet-live's starting values") || !strings.Contains(out, "cub mini approve greet-live") {
				t.Fatalf("the person is not told: %q", out)
			}
			if err := MayDeliver(h.c, "greet-live", "not pulled"); err == nil {
				t.Fatal("the copy may be delivered")
			}
		})
	}
}

// An agent's key can never give this approval.
func TestAnAgentsKeyCannotApproveStartingValuesThroughTheOrder(t *testing.T) {
	h := newStartingHub(t, adoptMark(), 4, "confighub:serviceaccount:"+agentKey, "InProgress")
	if _, err := stdout(t, func() error { return coverStarting(h.c, adoptOrderShowing(4), "Read") }); err == nil {
		t.Fatal("the agent's key was not refused")
	}
	if line := h.attested(); line != "" {
		t.Fatalf("the agent's key recorded an approval: %q", line)
	}
	if err := MayDeliver(h.c, "greet-live", "not pulled"); err == nil {
		t.Fatal("the copy may be delivered")
	}
}

// Each delivery path's refusal, and cub mini waiting, name the one command
// that approves: the order adopt left, while it waits, and the copy once it
// does not.
func TestTheRefusalNamesTheOneCommandThatApproves(t *testing.T) {
	h := newStartingHub(t, adoptMark(), 4, person, "InProgress")
	err := MayDeliver(h.c, "greet-live", "not pulled, and nothing was written")
	if err == nil || !strings.Contains(err.Error(), "greet-live holds starting values, not approved (revision 4 of app") || !strings.HasSuffix(err.Error(), "cub mini approve greet-base/adopt") {
		t.Fatalf("the refusal: %v", err)
	}
	waiting, _ := stdout(t, func() error { printStartingWaiting(os.Stdout, startingWaiting(h.c)); return nil })
	_ = waiting // startingWaiting lists Spaces; its line is checked below from the copy read here.
	st, _ := ReadStarting(h.c, "greet-live")
	var b bytes.Buffer
	printStartingWaiting(&b, []Starting{*st})
	if !strings.Contains(b.String(), "greet-live holds starting values, not approved: revision 4 of app") || !strings.Contains(b.String(), "  cub mini approve greet-base/adopt\n") {
		t.Fatalf("cub mini waiting says: %q", b.String())
	}
	h2 := newStartingHub(t, adoptMark(), 4, person, "Completed")
	if err := MayDeliver(h2.c, "greet-live", "not pulled"); err == nil || !strings.HasSuffix(err.Error(), "cub mini approve greet-live") {
		t.Fatalf("with the order closed, the refusal: %v", err)
	}
}

// An agent that closes the order adopt left and makes another from the same
// base, as one did in the cohort, names that order to the person: approving
// it, when it showed the marked revision, approves the starting values too.
// An order from another app's base does not.
func TestAnotherOrderFromTheSameBaseApprovesThemToo(t *testing.T) {
	h := newStartingHub(t, adoptMark(), 4, person, "Aborted")
	other := adoptOrderShowing(4)
	other.name = "initial-live"
	if _, err := stdout(t, func() error { return coverStarting(h.c, other, "Read") }); err != nil {
		t.Fatal(err)
	}
	if line := h.attested(); !strings.Contains(line, "--revision 4") {
		t.Fatalf("approving greet-base/initial-live did not approve the starting values it showed: %q", line)
	}
	h2 := newStartingHub(t, adoptMark(), 4, person, "Aborted")
	foreign := adoptOrderShowing(4)
	foreign.base = "other-base"
	if _, err := stdout(t, func() error { return coverStarting(h2.c, foreign, "Read") }); err != nil {
		t.Fatal(err)
	}
	if line := h2.attested(); line != "" {
		t.Fatalf("an order from another app's base approved them: %q", line)
	}
}
