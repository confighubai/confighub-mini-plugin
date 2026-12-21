package promote

import (
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Every command that hands the person an approval or a refusal names cub as
// they run it in a terminal of their own, the launcher cub mini keeps in
// their configuration (personCub, journal.PersonCub), so that it runs as
// printed in a new terminal with no cub on its PATH. A plain "cub mini
// approve NAME" did not, and a person was handed both forms in one session.
//
// The places that print one, which a new place joins by using the same
// helper; and the plain forms that stay, each with why.
var approveCommandPlaces = []string{
	"internal/hub/agent.go",               // require-approval --agent: the command left for the agent's sessions
	"internal/hub/file_sync.go",           // an edit for production's own file, waiting
	"internal/hub/jobs.go",                // /confighub:staging's line for removing what it downloaded
	"internal/hub/jobs_hub.go",            // the approve line /confighub:start-from ends with
	"internal/journal/telling.go",         // the end-of-turn line of a change that waits
	"internal/promote/adopt.go",           // adopt's one approval, and connect's
	"internal/promote/approval.go",        // the approval commands for a copy behind approval
	"internal/promote/approve.go",         // a change already there, to close
	"internal/promote/approve_group.go",   // the orders left to name after one answer for several apps
	"internal/promote/attach.go",          // attach
	"internal/promote/deliver.go",         // a change waiting while production is delivered, and the command that finishes a delivery
	"internal/promote/fromslack.go",       // an approval from Slack that cannot be given there
	"internal/promote/heroku.go",          // the command that sends to a Heroku app once it is named
	"internal/promote/heroku_staging.go",  // the yes to sending staging to a Heroku staging app
	"internal/promote/unikraft.go",        // the command that sends to a Unikraft Cloud service once it is named
	"internal/promote/needgate.go",        // a change a need waits on
	"internal/promote/own_proposals.go",   // production's own value, proposed by set
	"internal/promote/promote.go",         // promote to a copy behind approval
	"internal/promote/propose.go",         // upload and set
	"internal/promote/refusal.go",         // actionable approval refusal with owner command
	"internal/promote/requests.go",        // a change naming a request the hub cannot check
	"internal/promote/reuse.go",           // the production orders a starter's version or a shared setting left waiting
	"internal/promote/rollback.go",        // an upload that cannot be undone in one step
	"internal/promote/secret.go",          // a secret for production, which only the person sets
	"internal/promote/setup_report.go",    // starting values not approved
	"internal/promote/setup_starter.go",   // a starter's note for production
	"internal/promote/standing.go",        // a standing order
	"internal/promote/starter_propose.go", // a starter's next version, proposed
	"internal/promote/starting.go",        // starting values
	"internal/promote/waiting.go",         // cub mini waiting
	"internal/promote/waiting_card.go",    // cub mini waiting --card
}

var plainAllowed = map[string]string{
	"cmd/confighub-slack/main.go": "handed in Slack to the approver, whose own cub the add-on cannot know",
	"internal/hub/hub.go":         "the help's usage lines",
	"internal/promote/waiting.go": "waiting --commands writes a script that defines cub as the person's first",
}

var plainCommand = regexp.MustCompile(`\bcub mini (approve|refuse) (%|[A-Z]|\[)`)

func TestEveryApproveCommandIsThePersonsCub(t *testing.T) {
	root := filepath.Join("..", "..")
	users := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		_ = filepath.Walk(filepath.Join(root, dir), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			text := string(b)
			if strings.Contains(text, "personCub()") || strings.Contains(text, "PersonCub(") {
				users[rel] = true
			}
			for i, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") || !plainCommand.MatchString(line) {
					continue
				}
				if _, ok := plainAllowed[rel]; ok && (rel != "internal/promote/waiting.go" || strings.Contains(line, `$NOTE`)) {
					continue
				}
				t.Errorf("%s:%d hands the person a plain cub command; use personCub(): %s", rel, i+1, strings.TrimSpace(line))
			}
			return nil
		})
	}
	delete(users, "internal/journal/sessionenv.go") // where PersonCub is
	var got []string
	for f := range users {
		got = append(got, f)
	}
	sort.Strings(got)
	want := append([]string(nil), approveCommandPlaces...)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the places that hand the person a command changed; list them here.\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The script waiting --commands writes defines cub as the person's, where it
// is not plain cub, before its first approval.
func TestTheApprovalScriptRunsThePersonsCub(t *testing.T) {
	personCubOf = journal.PersonCub
	defer func() { personCubOf = func(string) string { return "cub" } }()
	home := t.TempDir()
	t.Setenv("HOME", home)
	config := filepath.Join(home, ".confighub")
	if err := os.MkdirAll(filepath.Join(config, "mini"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "mini", "cub"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", config)
	var b strings.Builder
	writeCommands(&b, nil)
	if !strings.Contains(b.String(), "cub() { ~/.confighub/mini/cub \"$@\"; }") {
		t.Errorf("the script does not define cub as the person's:\n%s", b.String())
	}
}

func TestMain(m *testing.M) {
	// The unikraft of unikraft_test.go, and the daytona of daytona_test.go,
	// before the watcher below: a preview test's environment reaches the
	// daytona stand-in too.
	if os.Getenv(fakeUnikraftState) != "" {
		os.Exit(fakeUnikraft(os.Args[1:]))
	}
	if os.Getenv(fakeDaytonaState) != "" {
		os.Exit(fakeDaytona(os.Args[1:]))
	}
	// So is the watcher of an app the preview tests run.
	if os.Getenv(superviseInTest) == "1" {
		if err := SuperviseApp(os.Args[1:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// The fake flyctl of deliver_test.go is this test binary.
	if os.Getenv(fakeFlyState) != "" {
		os.Exit(fakeFly(os.Args[1:]))
	}
	// So is the vercel of hoststart_test.go.
	if os.Getenv(fakeVercelState) != "" {
		os.Exit(fakeVercelStart(os.Args[1:]))
	}
	// And the heroku of heroku_test.go.
	if os.Getenv(fakeHerokuState) != "" {
		os.Exit(fakeHeroku(os.Args[1:]))
	}
	personCubOf = func(string) string { return "cub" }
	os.Exit(m.Run())
}
