package promote

import (
	"bytes"
	"strings"
	"testing"
)

// A change order that does not pin the copy is refused, as before, and the
// refusal now says what is wrong with the order and prints the commands that
// work. An agent that made an order of its own in the base and gave it to
// deploy-from-hub was told only "does not pin the verified head", found no
// next step, and left delivery on Git.
func TestDeployFromHubGivenAnOrderThatDoesNotPinTheCopySaysWhatWorks(t *testing.T) {
	behind := map[string]string{
		"space get web-acme":                             jsonString(t, map[string]any{"Space": map[string]any{"Slug": "web-acme", "ComponentID": "comp-1", "Labels": map[string]any{"Variant": "acme"}}}),
		"component get comp-1":                           jsonString(t, map[string]any{"Component": map[string]any{"Slug": "web", "AllowedChangeWorkflowIDs": []any{"wf-1"}}}),
		"changeworkflow get --space workflows wf-1":      jsonString(t, map[string]any{"ChangeWorkflow": map[string]any{"Slug": "web-acme-approval", "Stages": []any{map[string]any{"Name": "acme", "Prerequisites": []any{"approval"}}}}}),
		"unit list --space web-acme":                     `[{"Unit":{"Slug":"web","HeadRevisionNum":7}}]`,
		"changeorder get handover --space web-base":      jsonString(t, map[string]any{"ChangeOrder": map[string]any{"Slug": "handover", "ReleaseTagID": "tag-1"}}),
		"revision list web --space web-acme --tag tag-1": `[]`,
	}
	open := map[string]string{}
	for k, v := range behind {
		open[k] = v
	}
	open["component get comp-1"] = jsonString(t, map[string]any{"Component": map[string]any{"Slug": "web"}})
	older := map[string]string{}
	for k, v := range behind {
		older[k] = v
	}
	older["revision list web --space web-acme --tag tag-1"] = `[{"Revision":{"RevisionNum":6}}]`
	again := map[string]string{}
	for k, v := range behind {
		again[k] = v
	}
	again["changeorder get switch-to-hub --space web-acme"] = jsonString(t, map[string]any{"ChangeOrder": map[string]any{"Slug": "switch-to-hub", "ReleaseTagID": "tag-1"}})

	for name, c := range map[string]struct {
		hub   map[string]string
		order string
		dry   bool
		want  []string
		not   []string
	}{
		"behind an approval, as the agent ran it": {behind, "web-base/handover", true, []string{
			"web-base/handover does not pin web-acme as it is now: web-acme/web is at revision 7, and the order holds no revision of it",
			"Nothing was changed",
			"  cub changeorder create switch-to-hub --space web-acme --in-scope-space web-acme --change-workflow workflows/web-acme-approval",
			"  cub variant approve web-acme --change-order web-acme/switch-to-hub --note",
			"  cub mini deploy-from-hub web --variant acme --kube-context kind-dh --change-order web-acme/switch-to-hub",
		}, nil},
		"behind an approval, for real": {behind, "web-base/handover", false, []string{
			"does not pin web-acme as it is now",
			"  cub changeorder create switch-to-hub --space web-acme",
		}, nil},
		"an order that pins an older revision": {older, "web-base/handover", true, []string{
			"web-acme/web is at revision 7, and the order pins revision 6",
			"  cub changeorder create switch-to-hub --space web-acme",
		}, nil},
		"the order the steps name, made before the copy last changed": {again, "web-acme/switch-to-hub", true, []string{
			"web-acme/switch-to-hub does not pin web-acme as it is now",
			"  cub changeorder create switch-to-hub-2 --space web-acme",
			"--change-order web-acme/switch-to-hub-2",
		}, []string{"cub changeorder create switch-to-hub --space"}},
		"a copy behind no approval": {open, "web-base/handover", true, []string{
			"does not pin web-acme as it is now",
			"web-acme is behind no approval, so it needs no change order",
			"  cub mini deploy-from-hub web --variant acme --kube-context kind-dh\n",
		}, []string{"cub changeorder create", "cub variant approve"}},
	} {
		t.Run(name, func(t *testing.T) {
			cub, cubLog, kubectl, kubeLog := setUp(t, []map[string]any{gitApp("web-from-git", webResources...)}, "", webYAML, c.hub)
			args := []string{"web", "--variant", "acme", "--kube-context", "kind-dh", "--change-order", c.order}
			if c.dry {
				args = append(args, "--dry-run")
			}
			var out bytes.Buffer
			err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, args)
			if err == nil {
				t.Fatalf("an order that does not pin the copy was accepted:\n%s", out.String())
			}
			said := err.Error() + "\n"
			t.Logf("$ cub mini deploy-from-hub %s\ncub mini: %s", strings.Join(args, " "), said)
			for _, want := range c.want {
				if !strings.Contains(said, want) {
					t.Errorf("the refusal lacks %q:\n%s", want, said)
				}
			}
			for _, not := range c.not {
				if strings.Contains(said, not) {
					t.Errorf("the refusal has %q:\n%s", not, said)
				}
			}
			if l := logOf(t, kubeLog); strings.Contains(l, "patch") || strings.Contains(l, "apply") {
				t.Errorf("the cluster was changed:\n%s", l)
			}
			if l := logOf(t, cubLog); strings.Contains(l, "update") || strings.Contains(l, "publish") || strings.Contains(l, "changeorder create") || strings.Contains(l, "approve") {
				t.Errorf("the hub was changed:\n%s", l)
			}
		})
	}
}
