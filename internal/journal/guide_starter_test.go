package journal

import (
	"strings"
	"testing"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

// With starters on, an app Argo CD or Flux already deploys is connected by
// one line the person runs. The guide leads with that line, before the
// sections that install a hub and adopt by hand: when it came after them,
// Sonnet installed a hub first and adopted without the starter in 14 of 20
// sessions, and handed the person its own reads.
func TestTheGuideLeadsWithTheStartersOneLine(t *testing.T) {
	read := func(name string) string {
		b, err := pluginassets.App.ReadFile("skills/app-with-confighub/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	ref, skill := read("references/app-operations.md"), read("SKILL.md")
	zero, one := strings.Index(ref, "## 0. An app that Argo CD or Flux already deploys, with a starter\n"), strings.Index(ref, "## 1. Find a hub, or start one\n")
	if zero < 0 || one < 0 || zero > one {
		t.Fatalf("the starter's section is not first: at %d, section 1 at %d", zero, one)
	}
	section := ref[zero:one]
	for _, want := range []string{
		"When Argo CD or Flux already deploys the app from Git, one adopt line connects it and the\nperson approves with a second. When a hub already answers (`cub context get` names one and\n`cub space list` works), run the adopt line yourself, in the app's folder, and give the person\nonly the approval it prints. Run it without `--agent` and `--attach`: they make your own key and\nattach the cluster, which are the owner's steps, and adopt refuses them from your session. Use them\nonly in the line you hand the person when no hub answers; when the cluster is already attached\n(`cub cluster up` or `cub cluster attach` made it), leave `--attach` out for the person too. Give the person the adopt line too only when no hub answers. Starters are on when `CUB_MINI_STARTERS` names a folder\n(`echo $CUB_MINI_STARTERS` shows it). When it is empty, they are on for one command by naming the\npackage's own folder in front of it: the `starters` folder beside the package's `bin`, for\nexample `CUB_MINI_STARTERS=\"$(dirname \"$(dirname CUB))/starters\" cub repo adopt ...` with `CUB` the\nfull path of the package's `cub`. The approval line adopt prints is what moves the controller\nfrom Git to the hub: it changes the Application or Kustomization to take the hub's OCI release of\nthe approved revision. Until the person runs it, Argo CD or Flux still deploys from Git, so your\ntask is not finished at the adopt; end with the two lines the person runs. This section replaces\nsections 1 to 3 for such an app. Do not give the person `cub local start`,\n`require-approval` or `cub cluster attach` before it. Do not add `--note-dir`,\n`--note-outside` or `--own-values` to it: the line already leaves the app's files unchanged.\n",
		"```\ncub repo adopt APP-FOLDER --kube-context CONTEXT --source NAME --agent APP-agent --attach CLUSTER\n```\n",
		"- It starts a hub on this machine when there is none, so the person installs nothing first.\n",
		"- It makes the base, staging and production copies from the app's files, and puts\n  production behind the person's approval.\n",
		"- It attaches the cluster to the Argo CD or Flux that is there, and leaves Argo CD's admin\n  password out of what it prints.\n",
		"- It makes your key, which can change staging and ask for a change to production, and\n  cannot approve.\n",
		"Its last line is the person's approval, `cub repo deploy-from-hub ... --change-order\nAPP-live/connect` (confirming approval at the prompt). It shows the person what it would move and asks yes or no. On a\nyes it approves the order and moves delivery to the hub, with the same pods running. Give\nthe person these two lines and no other.",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the starter's section lacks:\n%s", want)
		}
	}
	if strings.Count(ref, "--agent APP-agent --attach CLUSTER") != 1 {
		t.Error("the starter's line is given in more than one place")
	}
	for _, want := range []string{
		"| Attach ConfigHub to an app that Argo CD or Flux already deploys (`kubectl get applications.argoproj.io -A` or `kustomizations.kustomize.toolkit.fluxcd.io -A` shows it), whether or not `CUB_MINI_STARTERS` is set | Use reference section 0: run the starter's adopt yourself when a hub answers, and the person's approval moves what the controller deploys from Git to the hub's OCI release. Hand over that approval command; without it the controller still deploys from Git and nothing has moved. Do not use sections 1–3 for it. |",
		"- Read with your own key. Listing Spaces, what waits, an app's status, a Unit's data and the\n  cluster's objects are reads you run yourself; hand the person only what approves or moves\n  production.\n",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md lacks:\n%s", want)
		}
	}
	// The table's rows are read in order: the starter's row comes before the
	// general one.
	if strings.Index(skill, "| Attach ConfigHub to an app that Argo CD") > strings.Index(skill, "| Build an app using ConfigHub, or attach ConfigHub |") {
		t.Error("the starter's row is not before the general setup row")
	}
}

// The person is handed lines whose program is the short cub the commands
// print, never a package's cub by its full path, which a scripted owner
// refused in three sessions.
func TestTheGuideHandsThePersonTheShortCub(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/references/app-operations.md")
	if err != nil {
		t.Fatal(err)
	}
	want := "The program in each line you hand the person is `cub` (copy the exact printed line as it is). Never write an internal cache path in a line for the person."
	if !strings.Contains(string(b), want) {
		t.Errorf("the guide does not say which cub the person is handed")
	}
}

// Persons were handed "change orders", "Components" and "Units"; approved two
// waiting changes in the wrong order; and were not told that a copy to a
// shared hub leaves its history and delivery behind. The skill says each.
func TestTheSkillSpeaksPlainlyAndSaysOrderAndWhatACopyLeaves(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{
		"not \"change order\", \"Component\", \"Unit\", \"Space\" or \"Variant\"",
		"in the order `cub changeorder list` names, the oldest first",
		"its history of changes and its delivery do not come with it",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("SKILL.md does not say %q", want)
		}
	}
}

// On the Parameter Store page without the walkthrough, sessions invented key
// names (FAIL_FAST, MAX_RETRIES) where the starter set SSM_MAX_RETRIES, and
// took their session for a restricted key, refusing work they may do. The
// skill names where the starter's keys are read, and what a session runs
// itself.
func TestTheSkillNamesTheStartersKeysAndWhatASessionRuns(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{
		"read the keys it set with `cub repo status APP`",
		"Never make up a key's name",
		"`cub context get -o jq=.coordinate.user`",
		"What you run yourself",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("SKILL.md does not say %q", want)
		}
	}
}
