package promote

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func needsRenderer(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("kubectl"); err != nil {
		if _, err := exec.LookPath("kustomize"); err != nil {
			t.Skip("needs kubectl or kustomize")
		}
	}
}

// hubStandIn is a cub that keeps what it is asked, answers a read of each
// copy with the file named for it, and says an app is there once its base is
// made. It is the hub for a test of what adopt asks for and in what order.
func hubStandIn(t *testing.T, app string, copies map[string]string) (cub, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "cub.log")
	made := filepath.Join(dir, "made")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\ncase \"$*\" in\n", log)
	script += fmt.Sprintf("  *\"space get %s-base\"*) [ -f %q ] || exit 1 ;;\n", app, made)
	script += "  *\"space get workflows\"*) exit 1 ;;\n"
	script += fmt.Sprintf("  *\"unit create\"*) touch %q ;;\n", made)
	script += "  *\"unit list --space\"*) echo '[{\"Unit\":{\"Slug\":\"app\",\"ToolchainType\":\"Kubernetes/YAML\"}}]' ;;\n"
	for copy, text := range copies {
		f := filepath.Join(dir, copy+".yaml")
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		script += fmt.Sprintf("  *\"unit data --space %s-%s app\"*) cat %q ;;\n", app, copy, f)
	}
	script += "  *) : ;;\nesac\n"
	cub = filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

// hubWrites are the calls in a cub log that change the hub.
func hubWrites(t *testing.T, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out []string
	for _, call := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		args := strings.TrimPrefix(call, "--context hub ")
		for _, verb := range []string{" create", " update", " delete", "function set", "mini require-approval"} {
			if strings.Contains(" "+args, verb) {
				out = append(out, args)
				break
			}
		}
	}
	return out
}

func rendered(t *testing.T, folder string) string {
	t.Helper()
	b, why := journal.RenderKustomize(folder)
	if why != "" {
		t.Fatalf("%s does not render: %s", folder, why)
	}
	return string(b)
}

// Every input that has to be refused is refused for its own reason, before
// the hub is asked to change anything.
func TestAdoptRefusesEachInputItsCopyCouldNotHoldBeforeItWrites(t *testing.T) {
	needsRenderer(t)
	for _, in := range kustomizeInputs() {
		if in.Want != "refused" || in.OnlyOnHub {
			continue
		}
		t.Run(in.Name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "api")
			writeInput(t, dir, in)
			cub, log := hubStandIn(t, "api", nil)
			var err error
			said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
			if err == nil {
				t.Fatalf("%s, in %s, was adopted, and adopt said:\n%s", in.Field, in.Where, said)
			}
			if !strings.Contains(err.Error(), in.Refusal) {
				t.Errorf("refused for another reason than %q:\n%v", in.Refusal, err)
			}
			if w := hubWrites(t, log); len(w) > 0 {
				t.Errorf("refused after the hub was changed: %q", w)
			}
		})
	}
}

// The check that holds whatever an overlay does: adopt reads the base and
// each copy back and compares each with what its folder renders. Here the
// hub's live copy has two replicas where the prod overlay renders three, as
// it would if a value were set and did not take. Adopt says which copy and
// which field, takes out everything it made, and leaves no note.
func TestAdoptReadsEachCopyBackAndRemovesWhatItMadeWhenOneDiffers(t *testing.T) {
	needsRenderer(t)
	dir := filepath.Join(t.TempDir(), "orders")
	for path, text := range kustomizeFixture {
		p := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prod := rendered(t, filepath.Join(dir, "overlays/prod"))
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")),
		"live": strings.Replace(prod, "replicas: 3", "replicas: 2", 1)}
	if copies["live"] == prod {
		t.Fatal("the fixture's prod overlay no longer renders three replicas")
	}
	cub, log := hubStandIn(t, "orders", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "orders"}) })
	if err == nil {
		t.Fatalf("adopt said it adopted an app whose live copy is not what overlays/prod renders:\n%s", said)
	}
	for _, want := range []string{"nothing was adopted", "orders-live did not come to hold what overlays/prod renders", "deployment orders/orders: spec.replicas is rendered as 3, and the copy has 2", "What it had made in the hub was removed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q:\n%v", want, err)
		}
	}
	calls := strings.Join(hubWrites(t, log), "\n")
	for _, want := range []string{"space delete --recursive --detach orders-staging", "space delete --recursive --detach orders-live", "space delete --recursive --detach orders-base", "component delete orders", "changeworkflow delete --space workflows orders-live-approval"} {
		if !strings.Contains(calls, want) {
			t.Errorf("what adopt made was not removed: no %q in\n%s", want, calls)
		}
	}
	if strings.Index(calls, "component delete orders") > strings.Index(calls, "changeworkflow delete") {
		t.Errorf("the workflow was deleted while the Component still allowed it:\n%s", calls)
	}
	if _, e := os.Stat(filepath.Join(dir, journal.AdoptedFile)); e == nil {
		t.Error("an adoption that was undone left its note in the folder")
	}

	// With each copy what its folder renders, the same adoption goes through.
	copies["live"] = prod
	cub, _ = hubStandIn(t, "orders", copies)
	said = capture(t, func() { err = Adopt(cub, []string{dir, "--name", "orders"}) })
	if err != nil || !strings.Contains(said, "ConfigHub now keeps orders's configuration, as kustomize renders it from ") {
		t.Fatalf("copies that are what the repository renders were refused: %v\n%s", err, said)
	}
	if _, e := os.Stat(filepath.Join(dir, journal.AdoptedFile)); e != nil {
		t.Error("the adoption left no note in the folder")
	}
}

// uploadFixture is the orders repository as adopt took it, the hub holding
// what it rendered then, and the note of it in the folder; then the files
// changed as change says. It returns the folder and a hub that answers reads.
func uploadFixture(t *testing.T, adopted map[string]string, change func(files map[string]string)) (dir, cub string) {
	t.Helper()
	was := writeKustomizeFixture(t, adopted)
	k, err := readKustomize(was, false)
	if err != nil {
		t.Fatal(err)
	}
	docs, _ := documents(k.rendered)
	last := map[string]map[string]string{"base": fieldText(manifestFields(docs))}
	for copy, o := range k.own {
		last[copy] = fieldText(overlayFields(o.Fields))
	}
	files := map[string]string{}
	for p, text := range adopted {
		files[p] = text
	}
	change(files)
	dir = writeKustomizeFixture(t, files)
	if err := journal.WriteAdoptedNote(dir, journal.AdoptedNote{Name: "orders", Last: last}); err != nil {
		t.Fatal(err)
	}
	copies := map[string]string{"base": rendered(t, filepath.Join(was, "base")), "staging": rendered(t, filepath.Join(was, "overlays/staging")), "live": rendered(t, filepath.Join(was, "overlays/prod"))}
	work := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in\n"
	for copy, text := range copies {
		f := filepath.Join(work, copy+".yaml")
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		script += "  *\"unit data app --space orders-" + copy + "\"*) cat " + f + " ;;\n"
	}
	script += `  *"unit list --space orders-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"Kubernetes/YAML"}}]' ;;
  *"space get orders-live"*) echo '{"Space":{"Slug":"orders-live","ComponentID":"c1"}}' ;;
  *"space get orders-staging"*) echo '{"Space":{"Slug":"orders-staging","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"orders","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"orders-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	cub = filepath.Join(work, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, cub
}

// The other limit of the same kind: a value taken back out of an overlay.
// Upload said there was nothing to propose and left the copy with the value
// the overlay no longer sets. It now sets the copy back to what the base
// renders, where it takes changes at once; names the command for a copy that
// waits for approval; and where the base has no value to go back to, says
// that the copy keeps the field, and does not say the hub matches.
func TestAKustomizeUploadDoesNotKeepAValueItsOverlayNoLongerSets(t *testing.T) {
	needsRenderer(t)
	adopted := map[string]string{}
	for p, text := range kustomizeFixture {
		adopted[p] = text
	}
	// Staging also sets a key the base does not have.
	adopted["overlays/staging/configmap.yaml"] += "  TRACE_SAMPLING: \"0.1\"\n"
	dir, cub := uploadFixture(t, adopted, func(files map[string]string) {
		// Staging's overlay stops setting the log level and the key of its
		// own; prod's stops setting the replicas.
		files["overlays/staging/configmap.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: orders-config\ndata:\n  FEATURE_NEW_CHECKOUT: \"true\"\n"
		files["overlays/prod/kustomization.yaml"] = "namespace: orders\nresources:\n  - ../../base\npatches:\n  - path: configmap.yaml\n"
	})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeKustomize(cub, c, "orders", dir, []string{"orders-live", "orders-staging"}, "Quieter staging", true, "")
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"orders-staging would have LOG_LEVEL=info again, as base renders it: overlays/staging no longer sets it.",
		"Not carried: overlays/staging no longer sets TRACE_SAMPLING, and base has no value for it to go back to, so orders-staging keeps TRACE_SAMPLING = 0.1 until a person takes it out there.",
		"For what its overlay now says, replicas=1, live changes only by a change you approve, which this proposes:\n  cub mini set orders set-int-path apps/v1/Deployment spec.replicas 1 --variant live --resource Deployment/orders",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "the repository renders what orders has.") && !strings.Contains(out, "but for what is named above") {
		t.Errorf("upload said the hub matches the repository while a copy keeps what its overlay stopped setting:\n%s", out)
	}
}

// Overlays built on a base and named for neither copy are still one app: the
// base is taken, and they are left as they are, by name. Only kustomizations
// that build on nothing are refused as no one app.
func TestOverlaysNamedForNeitherCopyAreStillOneApp(t *testing.T) {
	needsRenderer(t)
	files := plainKustomizeApp()
	for from, to := range map[string]string{"overlays/staging/kustomization.yaml": "overlays/dev/kustomization.yaml", "overlays/prod/kustomization.yaml": "overlays/eu/kustomization.yaml"} {
		files[to] = files[from]
		delete(files, from)
	}
	dir := filepath.Join(t.TempDir(), "api")
	writeInput(t, dir, kustomizeInput{Files: files})
	k, err := readKustomize(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if k.base != "base" || len(k.own) != 0 || strings.Join(k.others, ",") != "overlays/dev,overlays/eu" {
		t.Errorf("base %s, own %v, left as they are %v", k.base, k.own, k.others)
	}
}

// An upload does not say the hub holds what the repository renders where it
// does not. Here the repository is as adopt took it, and someone has since
// changed a value in the hub's base by hand. Nothing changed in the
// repository, so nothing is proposed, and the upload says where the base is
// not what the repository renders.
func TestAKustomizeUploadDoesNotSayTheHubMatchesWhereItDoesNot(t *testing.T) {
	needsRenderer(t)
	dir, cub := uploadFixture(t, kustomizeFixture, func(files map[string]string) {})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeKustomize(cub, c, "orders", dir, []string{"orders-live", "orders-staging"}, "Nothing new", true, "")
	})
	if err != nil || !strings.Contains(out, "Nothing to propose: the repository renders what orders has.") {
		t.Fatalf("a hub that holds what the repository renders: %v\n%s", err, out)
	}
	// The same, with the hub's base changed by hand since.
	b, _ := os.ReadFile(cub)
	held := regexp.MustCompile(`unit data app --space orders-base"\*\) cat (\S+) ;;`).FindSubmatch(b)
	if held == nil {
		t.Fatal("the stand-in hub has no base to change")
	}
	text, _ := os.ReadFile(string(held[1]))
	changed := strings.Replace(string(text), "replicas: 1", "replicas: 2", 1)
	if changed == string(text) {
		t.Fatal("the base no longer has one replica")
	}
	if err := os.WriteFile(string(held[1]), []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	out = capture(t, func() {
		err = proposeKustomize(cub, c, "orders", dir, []string{"orders-live", "orders-staging"}, "Nothing new", true, "")
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "the repository renders what orders has") {
		t.Errorf("upload said the hub holds what the repository renders, and the base has two replicas where it renders one:\n%s", out)
	}
	for _, want := range []string{"Nothing to propose: the repository changed nothing an upload sets.", "orders-base is not what base renders: deployment orders: spec.replicas is rendered as 1, and the copy has 2."} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}
