package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// inputsHub is a hub of its own for one test, made from the test package and
// removed with the test: its cub, the folder it works in, and whether a read
// finds something.
func inputsHub(t *testing.T, pkg, name string) (cub, w string, has func(args ...string) bool) {
	t.Helper()
	home, _ := os.UserHomeDir()
	w, err := os.MkdirTemp(home, ".confighub-prd-"+name+"-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(w, "cfg"))
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cub = filepath.Join(pkg, "bin/cub")
	if b, err := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", os.Getenv("CUB_CONFIG")).CombinedOutput(); err != nil {
		t.Fatalf("plugin: %v %s", err, b)
	}
	t.Cleanup(func() {
		if b, err := exec.Command(cub, "mini", "uninstall", "--name", name, "--delete-data").CombinedOutput(); err != nil {
			t.Errorf("cleanup: %v %s; retained %s", err, b, w)
			return
		}
		os.RemoveAll(w)
	})
	if b, err := exec.Command(cub, "mini", "install", "--name", name).CombinedOutput(); err != nil {
		t.Fatalf("hub: %v %s", err, b)
	}
	context, err := os.ReadFile(filepath.Join(w, "cfg/servers/"+name+"/owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", strings.TrimSpace(string(context)))
	has = func(args ...string) bool { return exec.Command(cub, args...).Run() == nil }
	if !has("space", "get", "default") {
		t.Fatal("the hub must answer a read before any refusal is counted")
	}
	return cub, w, has
}

// leftBehind is what a refused adoption left: a Space, the Component, the
// approval workflow, or the note in the folder.
func leftBehind(has func(args ...string) bool, app, dir string) []string {
	var left []string
	for _, s := range []string{"base", "staging", "live"} {
		if has("space", "get", app+"-"+s) {
			left = append(left, "the Space "+app+"-"+s)
		}
	}
	if has("component", "get", app) {
		left = append(left, "the Component "+app)
	}
	if has("changeworkflow", "get", "--space", "workflows", app+"-live-approval") {
		left = append(left, "the workflow "+app+"-live-approval")
	}
	if _, err := os.Stat(filepath.Join(dir, journal.AdoptedFile)); err == nil {
		left = append(left, "the note in the folder")
	}
	return left
}

// takeOut removes an input's app, whatever adopt did: the hub holds a limited
// number of Spaces.
func takeOut(cub string, has func(args ...string) bool, app string) {
	for _, s := range []string{"staging", "live", "base"} {
		if has("space", "get", app+"-"+s) {
			_ = exec.Command(cub, "space", "delete", "--recursive", "--detach", app+"-"+s).Run()
		}
	}
	_ = exec.Command(cub, "component", "delete", app).Run()
	_ = exec.Command(cub, "changeworkflow", "delete", "--space", "workflows", app+"-live-approval").Run()
}

// copiesAgainstRenders compares the base and each copy in the hub with what
// its folder renders, and returns the first difference, or nothing.
func copiesAgainstRenders(cub, app, dir, w string, copies [][2]string) string {
	for _, c := range copies {
		rendered, why := journal.RenderKustomize(filepath.Join(dir, c[1]))
		want, _ := documents(rendered)
		b, err := exec.Command(cub, "unit", "data", "app", "--space", app+"-"+c[0]).Output()
		got, _ := documents(b)
		difference := ""
		switch {
		case why != "":
			// Adopt made a copy for an overlay that renders nothing.
			difference = "the overlay does not render: " + strings.ReplaceAll(why, w, "$WORK")
		case err != nil:
			difference = app + "-" + c[0] + " holds no app"
		default:
			difference = strictDifference(want, got)
		}
		if difference != "" {
			return fmt.Sprintf("%s-%s against %s: %s", app, c[0], c[1], difference)
		}
	}
	return ""
}

var plainCopies = [][2]string{{"base", "base"}, {"staging", "overlays/staging"}, {"live", "overlays/prod"}}

// Every Kustomize input, against a hub: adopt either holds what kustomize
// renders, for the base and for each copy, or refuses by name and leaves
// nothing in the hub. An input adopt accepts while its copy is not what the
// overlay renders fails the test. Then a value taken back out of an overlay:
// an upload has to return the copy to what the overlay renders, or say what
// it left. PRD_KUSTOMIZE_OBSERVE=1 records what the product does and fails
// nothing, which is how the table of what it did before was made.
func TestKustomizeInputsAreCarriedOrRefused(t *testing.T) {
	pkg, output := os.Getenv("PRD_LIVE_PACKAGE"), os.Getenv("PRD_KUSTOMIZE_INPUTS_RESULT")
	if pkg == "" || output == "" {
		t.Skip("set PRD_LIVE_PACKAGE and PRD_KUSTOMIZE_INPUTS_RESULT for the Kustomize inputs against a hub")
	}
	observe := os.Getenv("PRD_KUSTOMIZE_OBSERVE") != ""
	inputs := kustomizeInputs()
	if only := os.Getenv("PRD_KUSTOMIZE_INPUT"); only != "" {
		var one []kustomizeInput
		for _, in := range inputs {
			if in.Name == only {
				one = append(one, in)
			}
		}
		if inputs = one; len(inputs) != 1 {
			t.Fatalf("PRD_KUSTOMIZE_INPUT names %q, which is not one of the inputs", only)
		}
	}
	cub, w, has := inputsHub(t, pkg, "kustomize-inputs")
	var rows []map[string]any
	counts := map[string]int{}
	for i, in := range inputs {
		app := fmt.Sprintf("in%d", i+1)
		dir := filepath.Join(w, "inputs", in.Name)
		writeInput(t, dir, in)
		row := map[string]any{"input": in.Name, "field": in.Field, "where": in.Where, "want": in.Want}
		rows = append(rows, row)
		var adoptErr error
		said := capture(t, func() { adoptErr = Adopt(cub, []string{dir, "--name", app}) })
		row["said"] = strings.ReplaceAll(said, w, "$WORK")
		outcome := "carried"
		if adoptErr != nil {
			outcome = "refused"
			row["refusal"] = strings.ReplaceAll(adoptErr.Error(), w, "$WORK")
			// A refusal leaves nothing behind: no Space, Component or workflow.
			if left := leftBehind(has, app, dir); len(left) > 0 {
				outcome = "refused, and left behind"
				row["left_behind"] = left
			}
		} else {
			// Accepted: the base and each copy are what kustomize renders.
			copies := plainCopies
			if in.Copies != nil {
				copies = in.Copies
			}
			if difference := copiesAgainstRenders(cub, app, dir, w, copies); difference != "" {
				outcome = "accepted, and the copy is not what the overlay renders"
				row["difference"] = difference
			}
		}
		takeOut(cub, has, app)
		row["outcome"] = outcome
		pass := outcome == in.Want
		if pass && in.Want == "refused" && !strings.Contains(fmt.Sprint(row["refusal"]), in.Refusal) {
			pass = false
			row["wrong_refusal"] = "it has to say: " + in.Refusal
		}
		row["pass"] = pass
		counts[outcome]++
		if !pass && !observe {
			t.Errorf("%s (%s, in %s): want %s, got %s: %v%v%v", in.Name, in.Field, in.Where, in.Want, outcome, row["refusal"], row["difference"], row["wrong_refusal"])
		}
	}
	passed := 0
	for _, r := range rows {
		if r["pass"] == true {
			passed++
		}
	}
	record := map[string]any{"what": "each Kustomize input adopted on a hub: the copies compared with kustomize build, or the refusal and what it left behind; then a value taken back out of an overlay, uploaded",
		"observed_only": observe, "inputs": len(rows), "passed": passed, "outcomes": counts, "results": rows,
		"limits": []string{"One small synthetic app for each input, on a local hub; no cluster, no controller and no delivery.", "A Secret is left out of the comparison, as adopt leaves it out of the hub by name."}}
	if os.Getenv("PRD_KUSTOMIZE_INPUT") == "" {
		checks := takenBackOut(t, cub, w, observe)
		record["upload"] = checks
		ok := 0
		for _, c := range checks {
			if c["pass"] == true {
				ok++
			}
		}
		record["upload_checks"], record["upload_passed"] = len(checks), ok
	}
	b, _ := json.MarshalIndent(record, "", "  ")
	if err := os.WriteFile(output, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// takenBackOut adopts an app whose overlays set values, then takes values
// back out of the overlays and uploads, on the hub. Each check says what the
// copy has to hold or what the upload has to say.
func takenBackOut(t *testing.T, cub, w string, observe bool) []map[string]any {
	t.Helper()
	const app = "back"
	dir := filepath.Join(w, "inputs", "taken-back-out")
	files := plainKustomizeApp()
	files["overlays/staging/kustomization.yaml"] += "patches:\n- path: configmap.yaml\n"
	files["overlays/staging/configmap.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {LOG_LEVEL: debug, TRACE_SAMPLING: \"0.1\"}\n"
	files[prodKustomization] += "patches:\n- path: deployment.yaml\n"
	files["overlays/prod/deployment.yaml"] = "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 4\n"
	writeInput(t, dir, kustomizeInput{Files: files})
	write := func(path, text string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var checks []map[string]any
	check := func(name string, pass bool, detail string) {
		checks = append(checks, map[string]any{"check": name, "pass": pass, "detail": strings.ReplaceAll(detail, w, "$WORK")})
		if !pass && !observe {
			t.Errorf("%s: %s", name, detail)
		}
	}
	name := app
	upload := func(why string) (string, error) {
		var err error
		said := capture(t, func() { err = Upload(cub, []string{dir, "--component", name, "--change-desc", why}) })
		if err != nil {
			said += "\n" + err.Error()
		}
		return said, err
	}
	staging := [][2]string{{"staging", "overlays/staging"}}
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", app}) })
	if err != nil {
		check("the app whose overlays set values is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	check("the app whose overlays set values is adopted, and each copy is what its overlay renders", copiesAgainstRenders(cub, app, dir, w, plainCopies) == "", copiesAgainstRenders(cub, app, dir, w, plainCopies))

	// Staging's overlay stops setting the log level; the base renders info.
	write("overlays/staging/configmap.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {TRACE_SAMPLING: \"0.1\"}\n")
	said, err = upload("Staging logs as the base does")
	difference := copiesAgainstRenders(cub, app, dir, w, staging)
	check("a value taken back out of the staging overlay returns the staging copy to what the overlay renders", err == nil && difference == "", difference+"\n"+said)
	check("and the upload says so", strings.Contains(said, "back-staging has LOG_LEVEL=info again, as base renders it: overlays/staging no longer sets it."), said)

	// The base's value changes next: staging, which follows it again, takes it.
	write("base/configmap.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {LOG_LEVEL: warn}\n")
	said, err = upload("Quieter logs")
	difference = copiesAgainstRenders(cub, app, dir, w, staging)
	check("a later change to that value in the base reaches the staging copy", err == nil && difference == "", difference+"\n"+said)

	// Staging's overlay stops setting a key the base does not have: no value
	// takes a key out, so the upload has to say the copy keeps it, each time.
	write("overlays/staging/kustomization.yaml", "namespace: shop-staging\nresources: [../../base]\n")
	for _, n := range []string{"first", "second"} {
		said, err = upload("Staging samples no traces")
		named := strings.Contains(said, "Not carried: overlays/staging no longer sets TRACE_SAMPLING, and base has no value for it to go back to, so back-staging keeps TRACE_SAMPLING = 0.1 until a person takes it out there.")
		matches := strings.Contains(said, "the repository renders what back has.") && !strings.Contains(said, "but for what is named above as not carried")
		check("a key taken back out that the base does not have is named as kept, and the upload does not say the hub matches, the "+n+" time", err == nil && named && !matches, said)
	}

	// Prod's overlay stops setting the replicas. Live waits for approval, so
	// the upload names the command that sets it, with the person's say.
	write(prodKustomization, "namespace: shop\nresources: [../../base]\n")
	said, err = upload("Production runs what the base asks for")
	check("a value taken back out of the prod overlay names the command that sets live, with the person's say", err == nil && strings.Contains(said, "For what its overlay now says, replicas=2, live changes only by a change you approve, which this proposes:") &&
		strings.Contains(said, "cub mini set back set-int-path apps/v1/Deployment spec.replicas 2 --variant live --resource Deployment/api"), said)

	// The base changed, after adoption, in ways no value carries. An upload
	// sets one value at a time, so each is refused by name and changes
	// nothing, or, where it is not a value the upload sees change, the upload
	// says where the hub is not what the repository renders.
	name = "basechg"
	dir = filepath.Join(w, "inputs", "base-changed")
	files = plainKustomizeApp()
	writeInput(t, dir, kustomizeInput{Files: files})
	said = capture(t, func() { err = Adopt(cub, []string{dir, "--name", name}) })
	if err != nil {
		check("the plain app is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	heldBase := func() string {
		b, _ := exec.Command(cub, "unit", "data", "app", "--space", name+"-base").Output()
		return string(b)
	}
	asAdopted := heldBase()
	deployment, service := files["base/deployment.yaml"], files["base/service.yaml"]
	write("base/service.yaml", strings.Replace(service, "ports: [{port: 80, targetPort: 8080}]", "ports: [{port: 80, targetPort: 8080}, {port: 443, targetPort: 8443}]", 1))
	said, err = upload("A second port")
	check("a list the base makes longer is refused by name, and the hub is as it was", err != nil && strings.Contains(said, "nothing was proposed") &&
		strings.Contains(said, "base adds an element to the list spec.ports, and basechg-base holds fewer") && heldBase() == asAdopted, said)
	write("base/service.yaml", strings.Replace(service, "targetPort: 8080", "targetPort: \"8080\"", 1))
	said, err = upload("The port by name")
	check("a value whose type alone the base changes is not said to match: the upload names it", err == nil && !strings.Contains(said, "the repository renders what basechg has") &&
		strings.Contains(said, "basechg-base is not what base renders: service api: spec.ports.0.targetPort is rendered as \"8080\", and the copy has 8080."), said)
	write("base/service.yaml", service)
	write("base/deployment.yaml", deployment+"      securityContext: {}\n")
	said, err = upload("An empty security context")
	check("an empty map the base adds is not said to match: the upload names it", err == nil && !strings.Contains(said, "the repository renders what basechg has") &&
		strings.Contains(said, "basechg-base is not what base renders: deployment api: spec.template.spec.securityContext is rendered as {}, and the copy has none."), said)
	write("base/deployment.yaml", deployment)
	// A value changed in the hub by hand, which the repository did not change.
	if b, e := exec.Command(cub, "function", "set", "--space", name+"-base", "--toolchain", "Kubernetes/YAML", "--change-desc", "Three, by hand", "--resource", "Deployment/api", "--",
		"set-int-path", "apps/v1/Deployment", "spec.replicas", "3").CombinedOutput(); e != nil {
		check("a value is changed in the hub by hand", false, string(b))
		return checks
	}
	said, err = upload("Nothing new")
	check("a value changed in the hub by hand is not said to match: the upload names it", err == nil && !strings.Contains(said, "the repository renders what basechg has") &&
		strings.Contains(said, "basechg-base is not what base renders: deployment api: spec.replicas is rendered as 2, and the copy has 3."), said)
	// Last: a product that takes the fraction leaves it in the hub as text,
	// and the checks above would then meet it.
	asAdopted = heldBase()
	write("base/deployment.yaml", deployment+"        resources: {limits: {cpu: 0.5}}\n")
	said, err = upload("Half a CPU")
	check("a fraction the base sets is refused by name, and the hub is as it was", err != nil && strings.Contains(said, "nothing was proposed") &&
		strings.Contains(said, "base sets it to the fraction 0.5") && heldBase() == asAdopted, said)
	write("base/deployment.yaml", deployment)

	// A literal the staging overlay merged into a generated ConfigMap, taken
	// back out: staging's ConfigMap has the base's contents again, and so the
	// name Kustomize gives the base's.
	const gen = "genback"
	dir = filepath.Join(w, "inputs", "generated-taken-back-out")
	files = plainKustomizeApp()
	delete(files, "base/configmap.yaml")
	files["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml]\nconfigMapGenerator:\n- name: api-config\n  literals: [LOG_LEVEL=info]\n"
	files["overlays/staging/kustomization.yaml"] += "configMapGenerator:\n- name: api-config\n  behavior: merge\n  literals: [LOG_LEVEL=debug]\n"
	writeInput(t, dir, kustomizeInput{Files: files})
	said = capture(t, func() { err = Adopt(cub, []string{dir, "--name", gen}) })
	if err != nil {
		check("the app with a generated ConfigMap is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	write("overlays/staging/kustomization.yaml", "namespace: shop-staging\nresources: [../../base]\n")
	name = gen
	said, err = upload("Staging logs as the base does")
	difference = copiesAgainstRenders(cub, gen, dir, w, staging)
	check("a literal taken back out of a generated ConfigMap returns the staging copy to the base's contents and name", err == nil && difference == "", difference+"\n"+said)
	checks = append(checks, renamedChecks(t, cub, w, observe)...)
	checks = append(checks, valuesChecks(t, cub, w, observe)...)
	checks = append(checks, addedChecks(t, cub, w, observe)...)
	return append(checks, listChecks(t, cub, w, observe)...)
}

// listChecks adopts an app whose overlays each add a list the base does not
// have, a container's env, then changes the base and the staging list.
func listChecks(t *testing.T, cub, w string, observe bool) []map[string]any {
	t.Helper()
	const app = "lists"
	dir := filepath.Join(w, "inputs", "lists")
	files := plainKustomizeApp()
	env := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  template:\n    spec:\n      containers:\n      - name: api\n        env:\n        - {name: MODE, value: %s}\n"
	files["overlays/staging/kustomization.yaml"] += "patches:\n- path: patch.yaml\n"
	files["overlays/staging/patch.yaml"] = fmt.Sprintf(env, "staging")
	files[prodKustomization] += "patches:\n- path: patch.yaml\n"
	files["overlays/prod/patch.yaml"] = fmt.Sprintf(env, "production")
	writeInput(t, dir, kustomizeInput{Files: files})
	write := func(path, text string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var checks []map[string]any
	check := func(name string, pass bool, detail string) {
		checks = append(checks, map[string]any{"check": name, "pass": pass, "detail": strings.ReplaceAll(detail, w, "$WORK")})
		if !pass && !observe {
			t.Errorf("%s: %s", name, detail)
		}
	}
	upload := func(why string) (string, error) {
		var err error
		said := capture(t, func() { err = Upload(cub, []string{dir, "--component", app, "--change-desc", why}) })
		if err != nil {
			said += "\n" + err.Error()
		}
		return said, err
	}
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", app}) })
	if err != nil {
		check("the app whose overlays each add a list is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	difference := copiesAgainstRenders(cub, app, dir, w, plainCopies)
	check("the app whose overlays each add a list is adopted, and each copy is what its overlay renders", difference == "", difference+"\n"+said)

	write("base/deployment.yaml", strings.Replace(files["base/deployment.yaml"], "pause:3.9", "pause:3.10", 1))
	said, err = upload("A newer image")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"base", "base"}, {"staging", "overlays/staging"}})
	check("a change to the base's container reaches staging at once, and staging keeps the list its overlay adds", err == nil && difference == "", difference+"\n"+said)
	order := regexp.MustCompile(`cub mini approve (\S+)`).FindStringSubmatch(said)
	if order == nil {
		check("and waits for approval in live", false, said)
	} else {
		approved := capture(t, func() {
			err = Approve(cub, []string{order[1], "--yes", "--note", "Scripted owner approves the newer image"})
		})
		if err != nil {
			approved += "\n" + err.Error()
		}
		difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"live", "overlays/prod"}})
		check("approved, live takes the base's next version and keeps the list its overlay adds", err == nil && difference == "", difference+"\n"+approved)
	}
	write("overlays/staging/patch.yaml", fmt.Sprintf(env, "canary"))
	said, err = upload("Canary in staging")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"staging", "overlays/staging"}})
	check("a value changed in the list the staging overlay adds reaches the staging copy", err == nil && difference == "", difference+"\n"+said)
	said, err = upload("Nothing new")
	check("a second upload proposes nothing", err == nil && strings.Contains(said, "Nothing to propose: the repository renders what lists has."), said)
	return checks
}

// addedChecks adopts an app whose overlays each add a resource, then changes
// the base and what the staging overlay adds, and uploads.
func addedChecks(t *testing.T, cub, w string, observe bool) []map[string]any {
	t.Helper()
	const app = "added"
	dir := filepath.Join(w, "inputs", "added")
	files := plainKustomizeApp()
	files["overlays/staging/kustomization.yaml"] = "namespace: shop-staging\nresources: [../../base, extra.yaml]\n"
	files["overlays/staging/extra.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: staging-only}\ndata: {FEATURE: enabled}\n"
	files[prodKustomization] = "namespace: shop\nresources: [../../base, extra.yaml]\n"
	files["overlays/prod/extra.yaml"] = "apiVersion: v1\nkind: Namespace\nmetadata: {name: shop}\n---\napiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata: {name: api}\nspec:\n  minAvailable: 1\n  selector: {matchLabels: {app: api}}\n"
	writeInput(t, dir, kustomizeInput{Files: files})
	write := func(path, text string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var checks []map[string]any
	check := func(name string, pass bool, detail string) {
		checks = append(checks, map[string]any{"check": name, "pass": pass, "detail": strings.ReplaceAll(detail, w, "$WORK")})
		if !pass && !observe {
			t.Errorf("%s: %s", name, detail)
		}
	}
	upload := func(why string) (string, error) {
		var err error
		said := capture(t, func() { err = Upload(cub, []string{dir, "--component", app, "--change-desc", why}) })
		if err != nil {
			said += "\n" + err.Error()
		}
		return said, err
	}
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", app}) })
	if err != nil {
		check("the app whose overlays each add a resource is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	difference := copiesAgainstRenders(cub, app, dir, w, plainCopies)
	check("the app whose overlays each add a resource is adopted, and each copy is what its overlay renders", difference == "", difference+"\n"+said)

	write("base/deployment.yaml", strings.Replace(files["base/deployment.yaml"], "replicas: 2", "replicas: 3", 1))
	said, err = upload("Three replicas")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"base", "base"}, {"staging", "overlays/staging"}})
	check("a change to the base reaches staging at once, and staging keeps the resource its overlay adds", err == nil && difference == "", difference+"\n"+said)
	order := regexp.MustCompile(`cub mini approve (\S+)`).FindStringSubmatch(said)
	if order == nil {
		check("and waits for approval in live", false, said)
	} else {
		approved := capture(t, func() {
			err = Approve(cub, []string{order[1], "--yes", "--note", "Scripted owner approves three replicas"})
		})
		if err != nil {
			approved += "\n" + err.Error()
		}
		difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"live", "overlays/prod"}})
		check("approved, live takes the base's next version and keeps the resources its overlay adds", err == nil && difference == "", difference+"\n"+approved)
	}
	write("overlays/staging/extra.yaml", strings.Replace(files["overlays/staging/extra.yaml"], "enabled", "disabled", 1))
	said, err = upload("The feature off in staging")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"staging", "overlays/staging"}})
	check("a value changed in the resource the staging overlay adds reaches the staging copy", err == nil && difference == "", difference+"\n"+said)
	said, err = upload("Nothing new")
	check("a second upload proposes nothing", err == nil && strings.Contains(said, "Nothing to propose: the repository renders what added has."), said)
	return checks
}

// valuesChecks adopts an app whose overlays set what set-path writes, a
// fraction, a value of another type and an element of a list of plain
// values, then changes the base and the staging overlay and uploads.
func valuesChecks(t *testing.T, cub, w string, observe bool) []map[string]any {
	t.Helper()
	const app = "values"
	dir := filepath.Join(w, "inputs", "values")
	files := plainKustomizeApp()
	files["base/deployment.yaml"] += "        args: [\"-text=base\", --verbose]\n"
	patches := "patches:\n- path: patch.yaml\n- target: {kind: Deployment, name: api}\n  patch: |-\n    - {op: replace, path: /spec/template/spec/containers/0/args/0, value: \"-text=%s\"}\n"
	patch := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  template:\n    spec:\n      containers:\n      - name: api\n        resources: {limits: {cpu: %s}}\n---\napiVersion: v1\nkind: Service\nmetadata: {name: api}\nspec:\n  ports:\n  - port: 80\n    targetPort: \"8080\"\n"
	files["overlays/staging/kustomization.yaml"] += fmt.Sprintf(patches, "staging")
	files["overlays/staging/patch.yaml"] = fmt.Sprintf(patch, "0.25")
	files[prodKustomization] += fmt.Sprintf(patches, "production")
	files["overlays/prod/patch.yaml"] = fmt.Sprintf(patch, "0.5")
	writeInput(t, dir, kustomizeInput{Files: files})
	write := func(path, text string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var checks []map[string]any
	check := func(name string, pass bool, detail string) {
		checks = append(checks, map[string]any{"check": name, "pass": pass, "detail": strings.ReplaceAll(detail, w, "$WORK")})
		if !pass && !observe {
			t.Errorf("%s: %s", name, detail)
		}
	}
	upload := func(why string) (string, error) {
		var err error
		said := capture(t, func() { err = Upload(cub, []string{dir, "--component", app, "--change-desc", why}) })
		if err != nil {
			said += "\n" + err.Error()
		}
		return said, err
	}
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", app}) })
	if err != nil {
		check("the app whose overlays set a fraction, a value of another type and an element of a list of plain values is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	difference := copiesAgainstRenders(cub, app, dir, w, plainCopies)
	check("the app whose overlays set a fraction, a value of another type and an element of a list of plain values is adopted, and each copy is what its overlay renders", difference == "", difference+"\n"+said)

	write("base/deployment.yaml", strings.Replace(files["base/deployment.yaml"], "replicas: 2", "replicas: 3", 1))
	said, err = upload("Three replicas")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"base", "base"}, {"staging", "overlays/staging"}})
	check("a change to the base reaches staging at once, and staging keeps its fraction, its text port and its args", err == nil && difference == "", difference+"\n"+said)
	order := regexp.MustCompile(`cub mini approve (\S+)`).FindStringSubmatch(said)
	if order == nil {
		check("and waits for approval in live", false, said)
	} else {
		approved := capture(t, func() {
			err = Approve(cub, []string{order[1], "--yes", "--note", "Scripted owner approves three replicas"})
		})
		if err != nil {
			approved += "\n" + err.Error()
		}
		difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"live", "overlays/prod"}})
		check("approved, live takes the base's next version and keeps its fraction, its text port and its args", err == nil && difference == "", difference+"\n"+approved)
	}
	write("overlays/staging/patch.yaml", fmt.Sprintf(patch, "0.75"))
	write("overlays/staging/kustomization.yaml", "namespace: shop-staging\nresources: [../../base]\n"+fmt.Sprintf(patches, "staging-two"))
	said, err = upload("More CPU for staging")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"staging", "overlays/staging"}})
	check("a new fraction and new args in the staging overlay reach the staging copy as they are rendered", err == nil && difference == "", difference+"\n"+said)
	said, err = upload("Nothing new")
	check("a second upload proposes nothing", err == nil && strings.Contains(said, "Nothing to propose: the repository renders what values has."), said)
	return checks
}

// renamedChecks adopts an app whose overlays rename every resource, then
// changes the base and each overlay's prefix and uploads, on the hub: the
// copies keep their own names and take the base's changes on the resources
// as they name them, staging at once and live by the person's approval.
func renamedChecks(t *testing.T, cub, w string, observe bool) []map[string]any {
	t.Helper()
	const app = "renamed"
	dir := filepath.Join(w, "inputs", "renamed")
	files := plainKustomizeApp()
	files["overlays/staging/kustomization.yaml"] += "namePrefix: staging-\n"
	files[prodKustomization] += "namePrefix: production-\n"
	writeInput(t, dir, kustomizeInput{Files: files})
	write := func(path, text string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var checks []map[string]any
	check := func(name string, pass bool, detail string) {
		checks = append(checks, map[string]any{"check": name, "pass": pass, "detail": strings.ReplaceAll(detail, w, "$WORK")})
		if !pass && !observe {
			t.Errorf("%s: %s", name, detail)
		}
	}
	upload := func(why string) (string, error) {
		var err error
		said := capture(t, func() { err = Upload(cub, []string{dir, "--component", app, "--change-desc", why}) })
		if err != nil {
			said += "\n" + err.Error()
		}
		return said, err
	}
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", app}) })
	if err != nil {
		check("the app whose overlays rename every resource is adopted", false, err.Error()+"\n"+said)
		return checks
	}
	difference := copiesAgainstRenders(cub, app, dir, w, plainCopies)
	check("the app whose overlays rename every resource is adopted, and each copy is what its overlay renders", difference == "", difference+"\n"+said)

	write("base/deployment.yaml", strings.Replace(files["base/deployment.yaml"], "replicas: 2", "replicas: 3", 1))
	said, err = upload("Three replicas")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"base", "base"}, {"staging", "overlays/staging"}})
	check("a change to the base reaches the renamed staging copy at once, on its renamed resource", err == nil && difference == "", difference+"\n"+said)
	order := regexp.MustCompile(`cub mini approve (\S+)`).FindStringSubmatch(said)
	check("and waits for approval in live", order != nil, said)
	if order != nil {
		approved := capture(t, func() {
			err = Approve(cub, []string{order[1], "--yes", "--note", "Scripted owner approves three replicas"})
		})
		if err != nil {
			approved += "\n" + err.Error()
		}
		difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"live", "overlays/prod"}})
		check("approved, live takes the base's next version on its renamed resources and keeps its own names", err == nil && difference == "", difference+"\n"+approved)
	}
	said, err = upload("Nothing new")
	check("a second upload proposes nothing", err == nil && strings.Contains(said, "Nothing to propose: the repository renders what renamed has."), said)

	write("overlays/staging/kustomization.yaml", strings.Replace(files["overlays/staging/kustomization.yaml"], "staging-", "stg-", 1))
	said, err = upload("A shorter prefix")
	difference = copiesAgainstRenders(cub, app, dir, w, [][2]string{{"staging", "overlays/staging"}})
	check("a new prefix in the staging overlay renames the staging copy's resources again", err == nil && difference == "", difference+"\n"+said)
	return checks
}
