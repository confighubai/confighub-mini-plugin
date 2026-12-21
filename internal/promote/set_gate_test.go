package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGatedSetHub is a cub that answers for an env app, billing, whose
// production copy takes changes only once approved, and logs every call.
// live is what production holds; the base holds SSM_MAX_RETRIES=5.
func fakeGatedSetHub(t *testing.T, live string) (cub, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	cub = filepath.Join(dir, "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'billing-base'"*) echo '[{"Space":{"SpaceID":"b","ComponentID":"k","Slug":"billing-base"}}]' ;;
  *"space list --where ComponentID = 'k'"*) echo '[{"Space":{"SpaceID":"b","Slug":"billing-base"}},{"Space":{"SpaceID":"l","Slug":"billing-live","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"b"}}},{"Space":{"SpaceID":"s","Slug":"billing-staging","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"b"}}}]' ;;
  *"unit list --space"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"space get billing-"*) echo '{"Space":{"ComponentID":"k"}}' ;;
  *"component get"*) echo '{"Component":{"Slug":"billing","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"billing-live-approval","Stages":[{"Name":"live","Prerequisites":["approval"]}]}}' ;;
  *"changeworkflow get"*) echo "not found" >&2; exit 1 ;;
  *"unit get --space"*) echo '{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}' ;;
  *"unit data app --space billing-live"*) printf '` + live + `\n' ;;
  *"unit data app --space"*) printf 'SSM_MAX_RETRIES=5\n' ;;
  *"--dry-run -o mutations"*) printf 'Resource: NoSchema app\n  ~ [Update] SSM_MAX_RETRIES\n      5 → 2\n' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

// setWrites lists the calls that change something, leaving out reads and dry runs.
func setWrites(t *testing.T, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimPrefix(l, "--context hub ")
		if strings.HasPrefix(l, "function set") && !strings.Contains(l, "--dry-run") || strings.HasPrefix(l, "changeorder create") || strings.HasPrefix(l, "unit update") || strings.HasPrefix(l, "unit create") {
			out = append(out, l)
		}
	}
	return out
}

// A copy behind an approval workflow is never written by cub mini set, on
// any sign-in: an agent session on the person's own sign-in wrote production
// with no approval this way. With no way set up to propose production's own
// value, nothing is written and the route through the shared settings is named.
func TestSettingProductionWritesNothingThere(t *testing.T) {
	cub, log := fakeGatedSetHub(t, "SSM_MAX_RETRIES=5")
	var err error
	said := capture(t, func() {
		err = Set(cub, []string{"billing", "SSM_MAX_RETRIES=2", "--variant", "live", "--change-desc", "Fail fast"})
	})
	for _, w := range setWrites(t, log) {
		if strings.Contains(w, "billing-live") {
			t.Errorf("production was written: %s\n%s", w, said)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), "cub mini set billing SSM_MAX_RETRIES=2 --variant base") {
		t.Errorf("the refusal does not name the route through the shared settings: %v\n%s", err, said)
	}
}

// A change to the shared settings that production follows ends with a
// change order waiting for the person, as an upload's does: an agent's set
// of the base asked for nothing, and cub mini upload then found nothing to
// propose, so production stayed as it was with nothing waiting.
func TestSettingTheBaseProposesItForProduction(t *testing.T) {
	cub, log := fakeGatedSetHub(t, "SSM_MAX_RETRIES=5")
	var err error
	said := capture(t, func() {
		err = Set(cub, []string{"billing", "SSM_MAX_RETRIES=2", "--variant", "base", "--change-desc", "Fail fast"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	w := strings.Join(setWrites(t, log), "\n")
	all, _ := os.ReadFile(log)
	if !strings.Contains(w, "function set --space billing-base") {
		t.Errorf("the base was not set:\n%s", w)
	}
	if strings.Contains(w, "--space billing-live") && strings.Contains(w, "function set") && strings.Contains(w, "billing-live --toolchain") {
		t.Errorf("production was written:\n%s", w)
	}
	if !strings.Contains(w, "changeorder create --space billing-base") || !strings.Contains(w, "--in-scope-space billing-live") || !strings.Contains(string(all), "Proposes:\napp: SSM_MAX_RETRIES=5 → SSM_MAX_RETRIES=2") {
		t.Errorf("no change order asks for production, with what it changes:\n%s", w)
	}
	if !strings.Contains(said, "mini approve billing-base/upload-") {
		t.Errorf("the person is not handed the approve line:\n%s", said)
	}
}

// Production's own value, which a change to the shared settings does not
// reach, is said, and nothing is asked for it.
func TestSettingTheBaseSaysProductionKeepsItsOwn(t *testing.T) {
	cub, log := fakeGatedSetHub(t, "SSM_MAX_RETRIES=9")
	var err error
	said := capture(t, func() {
		err = Set(cub, []string{"billing", "SSM_MAX_RETRIES=2", "--variant", "base", "--change-desc", "Fail fast"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	if w := strings.Join(setWrites(t, log), "\n"); strings.Contains(w, "changeorder create") {
		t.Errorf("a change order was made for a value production keeps as its own:\n%s", w)
	}
	if !strings.Contains(said, "Production keeps its own SSM_MAX_RETRIES=9") {
		t.Errorf("what it says:\n%s", said)
	}
}

// A secret for a copy behind an approval cannot wait in a change order,
// which would show its value, so it is written only by the person in a
// terminal of their own. An agent's shell, with no terminal, is refused,
// and nothing is written.
func TestASecretForProductionNeedsThePersonsTerminal(t *testing.T) {
	cub, log := fakeGatedSetHub(t, "SSM_MAX_RETRIES=5")
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	stdin, stderr := os.Stdin, os.Stderr
	os.Stdin, os.Stderr = null, null
	said := capture(t, func() {
		err = Secret(cub, []string{"set", "billing", "API_TOKEN=s3cret", "--variant", "live", "--change-desc", "Rotated"})
	})
	os.Stdin, os.Stderr = stdin, stderr
	for _, w := range setWrites(t, log) {
		t.Errorf("a secret for production was written from a shell with no terminal: %s", w)
	}
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "space create") {
		t.Errorf("a Space was made for it:\n%s", b)
	}
	if err == nil || !strings.Contains(err.Error(), "Run it yourself, in your own terminal") || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("the refusal does not say the person runs it: %v\n%s", err, said)
	}
}

// A Kubernetes function set in the base, such as replicas, is proposed for
// production too: the change order names no values of its own, and cub mini
// waiting shows what the hub's preview of it would change.
func TestSettingTheBaseWithAKubernetesFunctionProposesIt(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'api-base'"*) echo '[{"Space":{"SpaceID":"b","ComponentID":"k","Slug":"api-base"}}]' ;;
  *"space list --where ComponentID = 'k'"*) echo '[{"Space":{"SpaceID":"b","Slug":"api-base"}},{"Space":{"SpaceID":"l","Slug":"api-live","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"b"}}}]' ;;
  *"unit list --space"*) echo '[{"Unit":{"Slug":"api","ToolchainType":"Kubernetes/YAML"}}]' ;;
  *"space get api-"*) echo '{"Space":{"ComponentID":"k"}}' ;;
  *"component get"*) echo '{"Component":{"Slug":"api","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"api-live-approval","Stages":[{"Name":"live","Prerequisites":["approval"]}]}}' ;;
  *"--dry-run -o mutations"*) printf 'Resource: apps/v1/Deployment api\n  ~ [Update] spec.replicas\n      2 → 4\n' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "hub")
	var err error
	said := capture(t, func() {
		err = Set(cub, []string{"api", "replicas", "4", "--variant", "base", "--change-desc", "Four for the launch"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	w := strings.Join(setWrites(t, log), "\n")
	if !strings.Contains(w, "function set --space api-base") || strings.Contains(w, "function set --space api-live") {
		t.Errorf("the base was not set, or production was:\n%s", w)
	}
	if !strings.Contains(w, "changeorder create --space api-base") || !strings.Contains(w, "--in-scope-space api-live --change-workflow workflows/api-live-approval") {
		t.Errorf("no change order asks for production:\n%s", w)
	}
	if !strings.Contains(said, "mini approve api-base/upload-") {
		t.Errorf("the person is not handed the approve line:\n%s", said)
	}
}
