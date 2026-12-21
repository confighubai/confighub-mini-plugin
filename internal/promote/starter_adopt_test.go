package promote

import (
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestColdStarterDoesNotSignInAgentOrOpenOrderWhenAttachFails(t *testing.T) {
	cub, log := fake(t, "cub", map[string]string{
		"cluster attach trial":                          "!attachment failed",
		"space get app-staging":                         `{"Space":{"ComponentID":"app-id"}}`,
		"component get app-id":                          `{"Component":{"Slug":"app","AllowedChangeWorkflowIDs":["stage-id"]}}`,
		"changeworkflow get --space workflows stage-id": `{"ChangeWorkflow":{"Slug":"app-staging","Stages":[{"Name":"staging"}]}}`,
	})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	use := starterUse{plan: &starter.Plan{
		Starter:     &starter.Manifest{Wires: starter.Wires{Delivery: starter.Delivery{Controller: "argocd"}}},
		Annotations: true,
	}}
	attempted, signedIn := false, false
	err := use.completeGitOps(c, "app", "bot", ".", "trial", "kind-trial", true, func(_, _, _ string, beforeSignIn func() error) error {
		attempted = true
		if beforeSignIn != nil {
			if err := beforeSignIn(); err != nil {
				return err
			}
		}
		signedIn = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "attachment failed") || !attempted || signedIn {
		t.Fatalf("attachment failure: error=%v, agent preparation started=%t, signed in=%t", err, attempted, signedIn)
	}
	if strings.Contains(logOf(t, log), "changeorder create") {
		t.Fatal("opened an order after attachment failed")
	}
}

func TestStarterChecksTheNativeFirstReleaseGateBeforeAllowingItsWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name, stage string
		allowed     bool
	}{
		{"promotion only", `{"Name":"live","Prerequisites":["approval"]}`, false},
		{"promotion and release", `{"Name":"live","Prerequisites":["approval"],"ReleasePrerequisites":["approval"]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cub, log := fake(t, "cub", map[string]string{
				"space get app-base":                      `{}`,
				"space get app-live":                      `{}`,
				"space get workflows":                     `{}`,
				"space update --patch app-live":           `{}`,
				"user list":                               `[{"User":{"UserID":"owner-id","Username":"owner"}}]`,
				"context get":                             `{"coordinate":{"user":"owner"}}`,
				"component get app":                       `{"Component":{"Slug":"app"}}`,
				"component update --patch app":            `{}`,
				"serviceaccount list":                     `[]`,
				"link list":                               `[]`,
				"changeworkflow create --space workflows": `{}`,
				"changeworkflow get --space workflows app-live-approval": `{"ChangeWorkflow":{"Stages":[` + tc.stage + `]}}`,
			})
			t.Setenv("CUB_CONFIG", t.TempDir())
			t.Setenv("CUB_CONTEXT", "owner")
			var err error
			capture(t, func() {
				err = requireApproval(cub, []string{"app", "--variant", "live"}, approvalSetup{
					agentNamed: true, deferCopyWorkflows: true, releaseApproval: true,
				})
			})
			commands := logOf(t, log)
			if !strings.Contains(commands, "--stage-release-prerequisites live=approval") {
				t.Fatal("workflow creation omitted the native release gate")
			}
			if (err == nil) != tc.allowed || strings.Contains(commands, "component update --patch app") != tc.allowed {
				t.Fatalf("allowed=%t, error=%v, commands:\n%s", tc.allowed, err, commands)
			}
			if !tc.allowed && !strings.Contains(err.Error(), "does not require approval to publish app-live") {
				t.Fatalf("missing release gate gave the wrong error: %v", err)
			}
		})
	}
}

// fakeCub is a cub that records each command it is given and answers as an
// empty hub does: no Space, no Unit, every write accepted.
func fakeCub(t *testing.T) (cub, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "commands.log")
	cub = filepath.Join(dir, "cub")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + log + `"
while [ "${1#--}" != "$1" ]; do shift 2; done
case "$1 $2" in
  "space get"|"unit data"|"unit get"|"component get") exit 1 ;;
  "unit list"|"changeorder list"|"trigger list"|"space list") echo '[]' ;;
esac
exit 0
`
	if err := os.WriteFile(cub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return cub, log
}

// adoptFolders are the kinds of folder the adopt tests use: settings in a
// .env with a production file, a Terraform folder, and a folder an agent
// wrote, each with the flags those tests give.
var adoptFolders = []struct {
	name  string
	files map[string]string
	args  []string
}{
	{"env", map[string]string{".env": "PORT=8080\nLIMIT=60\n", ".env.production": "PORT=8080\nLIMIT=120\n"}, nil},
	{"env-dry", map[string]string{".env": "PORT=8080\nLIMIT=60\nAPI_TOKEN=private\n"}, []string{"--dry-run"}},
	{"tfvars", map[string]string{"common.tfvars": "region = \"eu-west-1\"\n", "staging.tfvars": "replicas = 1\n", "prod.tfvars": "replicas = 3\n"}, nil},
	{"baseline-own", map[string]string{".env.staging": "LIMIT=60\n", ".env.production": "LIMIT=120\nAPI_TOKEN=secret://ssm/api/token\n"}, []string{"--existing-baseline", "--own-values"}},
	{"pattern", map[string]string{".env": "LIMIT=60\n"}, []string{"--pattern", "orders", "--dry-run"}},
}

// adoptTranscript runs adopt on a folder against the fake cub and returns
// what it printed, then each cub command it ran, with the folder's own
// path and temporary file names taken out.
func adoptTranscript(t *testing.T, files map[string]string, args []string) string {
	t.Helper()
	cub, log := fakeCub(t)
	dir := filepath.Join(t.TempDir(), "api")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	config := t.TempDir()
	t.Setenv("CUB_CONFIG", config)
	t.Setenv("CUB_CONTEXT", "fake")
	t.Setenv("CUB_MINI_TIPS", "0")
	// As a script runs it: with no terminal, adopt asks nothing.
	was := aTerminal
	aTerminal = func() bool { return false }
	defer func() { aTerminal = was }()
	var err error
	out := capture(t, func() { err = Adopt(cub, append([]string{dir, "--name", "api"}, args...)) })
	if err != nil {
		out += "error: " + err.Error() + "\n"
	}
	ran, _ := os.ReadFile(log)
	text := out + "--- cub\n" + string(ran)
	text = strings.ReplaceAll(text, dir, "DIR")
	text = strings.ReplaceAll(text, config, "CONFIG")
	text = tempName.ReplaceAllString(text, "TMP")
	// The one read that says whether the hub keeps starters, which is the
	// switch when the setting is empty, is not part of adopt's work.
	text = strings.ReplaceAll(text, "--context fake space get starters-approved\n", "")
	text = strings.ReplaceAll(text, "--context fake space get starters\n", "")
	return text
}

// TestAdoptWithStartersOffIsAdoptAsBefore runs adopt on each kind of
// folder the adopt tests use, with starters off, and compares what it
// prints and every cub command it runs with what adopt did before starters
// existed, kept in testdata/adopt-off. UPDATE_ADOPT_OFF=1 writes them, and
// was run once on the commit before starters were wired in.
func TestAdoptWithStartersOffIsAdoptAsBefore(t *testing.T) {
	t.Setenv("CUB_MINI_STARTERS", "")
	for _, f := range adoptFolders {
		t.Run(f.name, func(t *testing.T) {
			got := adoptTranscript(t, f.files, f.args)
			golden := filepath.Join("testdata", "adopt-off", f.name+".txt")
			if os.Getenv("UPDATE_ADOPT_OFF") != "" {
				os.MkdirAll(filepath.Dir(golden), 0o755)
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("adopt with starters off differs from adopt before starters.\n--- before\n%s\n--- now\n%s", want, got)
			}
		})
	}
}

// starterLines are the lines a starter adds to adopt's transcript: what it
// says, and the cub commands the web starter adds: one that keeps as the
// person's a value they set equal to the starter's default, and one that
// names the starter, and what it left alone, on the app's Component.
var starterLines = regexp.MustCompile(`(?m)^(Starter: .*|Keys [a-z0-9-]+ owns .*|  [A-Z][A-Z_]*(=|, no default, ).*|  (It fits|Sets|Leaves|Wires|Starter wired|Starter kept)[:, ].*|--context fake unit set-protection app --space api-(base|staging|live) --protect NoSchema:app:[A-Z_]+|--context fake component update --patch api --annotation confighub-mini.starter=web@1( --annotation "?confighub-mini.starter-(left|report)=.*)?)\n`)

// considered is the versioned condition report a dry run prints first.
var considered = regexp.MustCompile(`(?m)^(Starters considered: .*|  [a-z0-9-]+, version [0-9]+: .*)\n`)

// noMatch is the unversioned condition report when no starter matches.
var noMatch = regexp.MustCompile(`(?m)^Starter: none fits[^\n]*\n(?:  [a-z0-9-]+(?:: | fits this folder's files\. )[^\n]*\n)*`)

// hubStarterReads are the reads of the starters a hub keeps, which adopt
// makes first with starters on.
var hubStarterReads = regexp.MustCompile(`(?m)^--context fake (component list -o json|space get starters|changeworkflow get --space workflows starters-approval -o json|user list -o json|attestation list --space starters -o json|unit list --space starters -o json)\n`)

// TestAdoptWithStartersOnIsAdoptAsBeforePlusTheStarter turns starters on
// for the same folders. Before adopt starts, the starter reads its Unit of
// defaults, to see what someone in the hub has changed. The web starter, which is adopt's own starter
// pattern written as a manifest, fits the settings folders: adopt prints
// and runs what it did before, with the starter's lines added and the
// app's Component naming the starter.
func TestAdoptWithStartersOnIsAdoptAsBeforePlusTheStarter(t *testing.T) {
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	says := map[string]string{
		"env":          "Starter: web (version 1, web.yaml)",
		"env-dry":      "Starter: web (version 1, web.yaml)",
		"tfvars":       "Starter: none fits",
		"baseline-own": "Starter: none fits",
		"pattern":      "Starter: web fits, but is not used",
	}
	for _, f := range adoptFolders {
		t.Run(f.name, func(t *testing.T) {
			got := adoptTranscript(t, f.files, f.args)
			want, err := os.ReadFile(filepath.Join("testdata", "adopt-off", f.name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(considered.ReplaceAllString(got, ""), says[f.name]) {
				t.Errorf("does not start %q:\n%s", says[f.name], got)
			}
			if f.name == "env" && !strings.Contains(got, "component update --patch api --annotation confighub-mini.starter=web@1") {
				t.Errorf("the Component does not name the starter:\n%s", got)
			}
			rest := noMatch.ReplaceAllString(got, "")
			rest = starterLines.ReplaceAllString(considered.ReplaceAllString(rest, ""), "")
			// Starters the hub keeps are read first; this hub keeps none.
			rest = hubStarterReads.ReplaceAllString(rest, "")
			// The starter reads its Unit of defaults once, to see whether
			// someone in the hub has changed one.
			rest = strings.Replace(rest, "--- cub\n--context fake unit data --space pattern-web web-service\n", "--- cub\n", 1)
			// Then it asks whether a starter connected the app already.
			rest = strings.Replace(rest, "--- cub\n--context fake component get api -o json\n", "--- cub\n", 1)
			// Adopt protects each copy's own value by name as well, as the
			// starter does a person's value equal to its default; those lines
			// are the starter's pattern, so they are taken out of both.
			if rest != starterLines.ReplaceAllString(string(want), "") {
				t.Errorf("with the starter's lines taken out, adopt differs from before.\n--- before\n%s\n--- now\n%s", want, rest)
			}
		})
	}
}

// TestTheWebStarterIsAdoptsStarterPattern holds the web manifest to the
// pattern adopt makes: the same Unit, and the same defaults.
func TestTheWebStarterIsAdoptsStarterPattern(t *testing.T) {
	m, err := starter.Load(filepath.Join("..", "..", "starters", "web.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if starter.Upstream(m) != patternSpace+"/"+patternUnit {
		t.Errorf("the web starter is kept in %s, adopt's pattern in %s/%s", starter.Upstream(m), patternSpace, patternUnit)
	}
	values := map[string]string{}
	for _, d := range m.Defaults {
		values[d.Key] = d.Value
	}
	if pairs(values) != pairs(envValues(starterEnv)) {
		t.Errorf("web.yaml sets %s; adopt's pattern %s", pairs(values), pairs(envValues(starterEnv)))
	}
}

// vercelApp is an app linked to a Vercel project, whose settings the
// add-on's import wrote, with two of the starter's keys set by the person.
func vercelApp(t *testing.T) (files map[string]string, root string) {
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".vercel-contract-stand-in"), []byte("stand-in\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		".vercel/project.json": `{"projectId":"prj_fixture","orgId":"team_fixture"}`,
		".env.staging":         "LIMIT=60\nEDGE_CACHE_SECONDS=5\n",
		".env.production":      "LIMIT=120\nEDGE_REGION=fra1\nAPI_TOKEN=secret://vercel/api-token\n",
	}, root
}

func TestAdoptWithAStarterSaysWhatItSetsLeavesAndWires(t *testing.T) {
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	files, root := vercelApp(t)
	got := adoptTranscript(t, files, []string{"--provider-root", root})
	said, ran, _ := strings.Cut(got, "--- cub\n")
	for _, want := range []string{
		"Starter: vercel (version 1, vercel.yaml)",
		"Sets EDGE_MAX_DURATION=10, as a setting",
		"Sets EDGE_CACHE_SECONDS=60 (not in staging, which set it already), as a setting",
		"Leaves EDGE_CACHE_SECONDS alone in staging: it is set already, EDGE_CACHE_SECONDS=5, by you, in .env.staging.",
		"Leaves EDGE_REGION alone in live: it is set already, EDGE_REGION=fra1, by you, in .env.production.",
		"Wires: makes the reader key api-delivery",
		"Starter wired the order api-live/connect",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("adopt did not say %q:\n%s", want, said)
		}
	}
	for _, want := range []string{
		"unit create --space pattern-vercel vercel-service TMP --toolchain AppConfig/Env",
		"function set --space pattern-vercel --unit vercel-service --toolchain AppConfig/Env --change-desc Starter vercel, version 1: A function stops after ten seconds",
		"unit create --space api-base app --upstream-unit pattern-vercel/vercel-service",
		"function set --space api-live --toolchain AppConfig/Env --protect --unit app --change-desc api's live, from .env.production -- set-string-path * EDGE_REGION fra1",
		"function set --space api-staging --toolchain AppConfig/Env --protect --unit app --change-desc api's staging, from .env.staging -- set-string-path * EDGE_CACHE_SECONDS 5",
		"mini pull-key api-delivery api --variant live",
		"component update --patch api --annotation confighub-mini.starter=vercel@1",
		"changeorder create connect --space api-live --in-scope-space api-live --change-workflow workflows/api-live-approval",
	} {
		if !strings.Contains(ran, want) {
			t.Errorf("adopt did not run %q:\n%s", want, ran)
		}
	}
	if strings.Contains(ran, "pattern-own") {
		t.Errorf("a starter app was also made from pattern-own:\n%s", ran)
	}
}

func TestAdoptDryRunWithAStarterWritesNothing(t *testing.T) {
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	files, root := vercelApp(t)
	got := adoptTranscript(t, files, []string{"--provider-root", root, "--dry-run"})
	said, ran, _ := strings.Cut(got, "--- cub\n")
	if !strings.Contains(said, "Starter: vercel") || !strings.Contains(said, "Without --dry-run") {
		t.Fatalf("dry run did not say the plan:\n%s", said)
	}
	for _, l := range strings.Split(strings.TrimSpace(ran), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || !(f[3] == "get" || f[3] == "data" || f[3] == "list") {
			t.Errorf("dry run ran a write: %s", l)
		}
	}
}

func TestTheStarterFlagsAreRefusedWithStartersOff(t *testing.T) {
	t.Setenv("CUB_MINI_STARTERS", "")
	got := adoptTranscript(t, map[string]string{".env": "LIMIT=1\n"}, []string{"--provider-root", t.TempDir()})
	if !strings.Contains(got, "are for starters, which are off") || !strings.HasSuffix(got, "--- cub\n") {
		t.Fatalf("got:\n%s", got)
	}
}

// tempName is a temporary file adopt writes for cub to read.
var tempName = regexp.MustCompile(`\S*/[a-z-]+-[0-9]+\.(env|yaml)`)

var _ = exec.Command
