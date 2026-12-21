package promote

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// kustomizeApp is a Kustomize repository as adopt reads it: the folder the
// overlays build on, rendered, and what each overlay changes in it, field by
// field, as that copy's own values. The person's files stay as they are; the
// hub holds what they render.
type kustomizeApp struct {
	base       string                // the folder the overlays build on, relative to the repository
	rendered   []byte                // the base as kustomize renders it, Secrets left out
	resources  []string              // what the base holds, as Kind/name
	own        map[string]overlayOwn // by copy: staging and live
	others     []string              // overlays adopt makes no copy for
	secrets    []string              // Secrets left out, as Kind/name
	notCarried []string              // what an overlay does that its copy cannot hold, as an upload names it
	unheld     []unheld              // the same, with the kustomization field and file that do it, as adopt refuses it
	kinds      map[string]int        // how many resources of each kind the base holds, for the short names
	generators map[string]bool       // the configMapGenerator names this checkout declares
	renames    map[string]renaming   // by copy: the namePrefix and nameSuffix its overlay adds
	// renders is what the base and each copy have to hold: the folder as
	// kustomize renders it, Secrets left out.
	renders map[string][]map[string]any
	// unchanged is, by copy, each field its overlay renders as the base does,
	// by fieldKey: a value the overlay stopped setting is among them.
	unchanged map[string]map[string]bool
}

type overlayOwn struct {
	Dir    string
	Fields []ownField
}

// ownField is one field an overlay sets differently from the base: the
// resource, the path as cub's path functions take it, and the value. A
// namespace the whole overlay sets is one field, with no resource.
type ownField struct {
	Type, Kind, Name, Path string
	Value                  any
	// Retyped says the value is of another type than the base's there,
	// which a typed path function refuses to write.
	Retyped bool
}

const namespaceField = "namespace"

// readKustomize reads a folder as a Kustomize repository: nil when it holds
// no kustomization, an error when it does and cannot be adopted. A folder
// with a settings file and a lone kustomization is the settings file's app.
func readKustomize(dir string, hasSettings bool) (*kustomizeApp, error) {
	overlays := journal.KustomizeOverlays(dir)
	if len(overlays) == 0 {
		return nil, nil
	}
	base, built, others := kustomizeBase(overlays)
	if len(built) == 0 && hasSettings {
		return nil, nil
	}
	// Several kustomizations, none built on anything: there is no one app
	// here to take, and taking the first would leave the others out.
	var dirs []string
	apart := len(overlays) > 1
	for _, o := range overlays {
		dirs = append(dirs, o.Dir)
		if len(o.Bases) > 0 {
			apart = false
		}
	}
	if apart {
		return nil, fmt.Errorf("%s holds %d kustomizations and none builds on another: %s. One app is a base with the overlays built on it, or one kustomization; name the folder of one of them, such as %s", dir, len(dirs), strings.Join(dirs, ", "), filepath.Join(dir, dirs[0]))
	}
	// Validate every folder adopt will render before allowing a renderer to
	// fetch anything. A nested app may use local bases elsewhere in its Git
	// checkout, but never outside it, a remote base or an executable plugin.
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if top, e := gitTop(dir); e == nil {
		root = top
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	mapped := map[string]string{}
	for _, overlay := range overlays {
		if !contains(overlay.Bases, base) {
			// An overlay named for a copy and built on something else is not
			// a copy of this base. Left out without a word, the copy adopt
			// makes under its name would be the base alone.
			if copy := copyFor(filepath.Base(overlay.Dir)); copy != "" && overlay.Dir != base && len(built) > 0 {
				if err := localKustomize(root, filepath.Join(dir, overlay.Dir), map[string]bool{}); err != nil {
					return nil, err
				}
				_, file := kustomizationIn(dir, overlay.Dir)
				return nil, fmt.Errorf("%s is named for %s and does not build on %s, the folder the other overlays build on, so a copy of %s in the hub would hold nothing of it. Build it on %s, in the resources of %s, or name the folder of one app alone", overlay.Dir, copy, base, base, base, file)
			}
			continue
		}
		copy := copyFor(filepath.Base(overlay.Dir))
		if copy == "" && overlay.ByArgo {
			copy = "live"
		}
		if copy == "" {
			continue
		}
		if previous := mapped[copy]; previous != "" {
			return nil, fmt.Errorf("%s and %s both map to %s; select one overlay per copy before adopting", previous, overlay.Dir, copy)
		}
		mapped[copy] = overlay.Dir
	}
	k := &kustomizeApp{base: base, own: map[string]overlayOwn{}, kinds: map[string]int{}, generators: localGeneratorNames(dir),
		renders: map[string][]map[string]any{}, unchanged: map[string]map[string]bool{}, renames: map[string]renaming{}}
	selected := []string{base}
	for _, copy := range []string{"staging", "live"} {
		if o, ok := built[copy]; ok {
			selected = append(selected, o)
		}
	}
	for _, folder := range selected {
		if err := localKustomize(root, filepath.Join(dir, folder), map[string]bool{}); err != nil {
			return nil, err
		}
	}
	rendered, why := journal.RenderKustomize(filepath.Join(dir, base))
	if why != "" {
		return nil, fmt.Errorf("%s could not be rendered: %s", filepath.Join(dir, base), why)
	}
	baseDocs, err := documents(rendered)
	if err != nil {
		return nil, fmt.Errorf("%s renders to something that is not YAML: %v", filepath.Join(dir, base), err)
	}
	var kept []map[string]any
	for _, d := range baseDocs {
		kind, name := kindName(d)
		if kind == "Secret" {
			// A secret's value never goes into the hub as settings.
			k.secrets = append(k.secrets, kind+"/"+name)
			continue
		}
		kept = append(kept, d)
		k.resources = append(k.resources, kind+"/"+name)
		k.kinds[kind]++
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("%s renders to nothing adopt can hold: no resource but Secrets", filepath.Join(dir, base))
	}
	k.rendered = rendered
	if len(kept) < len(baseDocs) {
		k.rendered = marshalDocs(kept)
	}
	k.renders["base"] = kept
	for _, copy := range []string{"staging", "live"} {
		o, ok := built[copy]
		if !ok {
			continue
		}
		data, why := journal.RenderKustomize(filepath.Join(dir, o))
		if why != "" {
			return nil, fmt.Errorf("%s could not be rendered: %s", filepath.Join(dir, o), why)
		}
		docs, err := documents(data)
		if err != nil {
			return nil, fmt.Errorf("%s renders to something that is not YAML: %v", filepath.Join(dir, o), err)
		}
		ren := overlayRenaming(dir, o, base)
		fields, same, not := overlayDifferences(kept, docs, k.generators, ren)
		k.renames[copy] = ren
		for _, u := range placed(dir, o, base, not) {
			k.unheld = append(k.unheld, u)
			k.notCarried = append(k.notCarried, u.line())
		}
		k.own[copy] = overlayOwn{Dir: o, Fields: fields}
		k.renders[copy], k.unchanged[copy] = docs, same
	}
	k.others = others
	return k, nil
}

// kustomizeBase is the folder the overlays build on, and the overlay for each
// copy adopt makes: the overlay named staging, and the one named prod,
// production or live, or else the one an Argo CD Application deploys. An
// overlay for neither is left as it is, and named.
func kustomizeBase(overlays []journal.KustomizeOverlay) (base string, built map[string]string, others []string) {
	count := map[string]int{}
	for _, o := range overlays {
		for _, b := range o.Bases {
			count[b]++
		}
	}
	for b, n := range count {
		switch {
		case base == "", n > count[base]:
			base = b
		case n == count[base] && (filepath.Base(b) == "base" || (filepath.Base(base) != "base" && b < base)):
			base = b
		}
	}
	if base == "" {
		// One kustomization, with nothing built on it: the app as it is.
		return overlays[0].Dir, map[string]string{}, nil
	}
	built = map[string]string{}
	var byArgo []string
	for _, o := range overlays {
		if !contains(o.Bases, base) {
			continue
		}
		copy := copyFor(filepath.Base(o.Dir))
		switch {
		case copy == "" && o.ByArgo:
			byArgo = append(byArgo, o.Dir)
		case copy == "":
			others = append(others, o.Dir)
		default:
			if _, taken := built[copy]; taken {
				others = append(others, o.Dir)
			} else {
				built[copy] = o.Dir
			}
		}
	}
	for _, o := range byArgo {
		// What Argo CD deploys is production, when no name says so.
		if _, taken := built["live"]; !taken {
			built["live"] = o
		} else {
			others = append(others, o)
		}
	}
	sort.Strings(others)
	return base, built, others
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// kindName is a resource's kind and name, without its namespace, which an
// overlay changes.
func kindName(doc map[string]any) (string, string) {
	kind, _ := doc["kind"].(string)
	meta, _ := doc["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	return kind, name
}

// overlayOwnFields is what an overlay sets differently from the base, field
// by field, in the resources both hold; and what it changes that a value
// cannot carry: a resource it adds or leaves out, or a field it takes out.
// A namespace set on every namespaced resource is one field.
func overlayOwnFields(base, overlay []map[string]any) ([]ownField, []string) {
	return overlayOwnGeneratedFields(base, overlay, nil)
}

// Only generator names explicitly declared in this checkout can associate two
// hash-suffixed ConfigMaps. Similar-looking ordinary resources are never guessed.
func localGeneratorNames(root string) map[string]bool {
	names := map[string]bool{}
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "kustomization.yaml" && d.Name() != "kustomization.yml" && d.Name() != "Kustomization" {
			return nil
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		var k map[string]any
		if yaml.Unmarshal(b, &k) == nil {
			for _, g := range list(k, "configMapGenerator") {
				if n := str(g, "name"); n != "" {
					names[n] = true
				}
			}
		}
		return nil
	})
	return names
}

var generatedSuffix = regexp.MustCompile(`^[a-z0-9]{10}$`)

// overlayOwnGeneratedFields is overlayDifferences, with what the copy cannot
// hold as an upload says it.
func overlayOwnGeneratedFields(base, overlay []map[string]any, generators map[string]bool) ([]ownField, []string) {
	fields, _, not := overlayDifferences(base, overlay, generators, renaming{})
	var notCarried []string
	for _, u := range not {
		notCarried = append(notCarried, u.What+", "+u.Stays)
	}
	sort.Strings(notCarried)
	return fields, notCarried
}

// unescapePath writes a path as a person reads it, with the dots in keys back.
func unescapePath(p string) string {
	return strings.ReplaceAll(strings.ReplaceAll(p, "~1", "."), "~0", "~")
}

// fieldLabel is a field as the person knows it: a ConfigMap's key as KEY=VALUE,
// replicas=N, image=..., namespace=..., and any other as Kind/name path=value.
// The resource is named when the base holds more than one of its kind.
func (k *kustomizeApp) fieldLabel(f ownField) string {
	if isAdded(f) {
		return addedLabel(f)
	}
	value := fmt.Sprint(f.Value)
	if _, list := f.Value.([]any); list {
		value = jsonText(f.Value)
	}
	if f.Path == namespaceField {
		return "namespace=" + value
	}
	prefix := ""
	if k.kinds[f.Kind] > 1 {
		prefix = f.Kind + "/" + f.Name + " "
	}
	switch {
	case f.Kind == "ConfigMap" && strings.HasPrefix(f.Path, "data.") && !strings.Contains(f.Path[5:], "."):
		return prefix + unescapePath(f.Path[5:]) + "=" + value
	case f.Path == "spec.replicas":
		return prefix + "replicas=" + value
	case strings.HasPrefix(f.Path, "spec.template.spec.containers.") && strings.HasSuffix(f.Path, ".image"):
		return prefix + "image=" + value
	}
	return f.Kind + "/" + f.Name + " " + unescapePath(f.Path) + "=" + value
}

func (k *kustomizeApp) labels(fields []ownField) string {
	if len(fields) == 0 {
		return "(none: it is the base as it is)"
	}
	var out []string
	for _, f := range fields {
		out = append(out, k.fieldLabel(f))
	}
	return strings.Join(out, ", ")
}

// fieldArgs is the cub function and its arguments that set one field, and
// the resource it is set on: set-int-path for a number, set-bool-path for
// true or false, set-string-path for text, and set-namespace for the
// namespace an overlay sets on everything.
func fieldArgs(f ownField) (resource string, args []string) {
	if f.Path == namespaceField {
		return "", []string{"set-namespace", fmt.Sprint(f.Value)}
	}
	if isAdded(f) {
		return "", addedArgs(f)
	}
	resource = f.Kind + "/" + f.Name
	if byDocument(f) {
		return resource, []string{"set-path", f.Path, jsonText(f.Value)}
	}
	switch v := f.Value.(type) {
	case bool:
		return resource, []string{"set-bool-path", f.Type, f.Path, strconv.FormatBool(v)}
	case int, int64, int32, uint64:
		return resource, []string{"set-int-path", f.Type, f.Path, fmt.Sprint(v)}
	case float64:
		if v == float64(int64(v)) {
			return resource, []string{"set-int-path", f.Type, f.Path, strconv.FormatInt(int64(v), 10)}
		}
	}
	return resource, []string{"set-string-path", f.Type, f.Path, fmt.Sprint(f.Value)}
}

// byDocument says a value is set with set-path, as the YAML document it is,
// in place of a typed path function. The typed functions leave an element of
// a list of plain values as it was, such as one of a container's args; store
// a fraction as text; and refuse a value of another type than the one there.
// A list the base does not have is set whole. set-path writes each as it is
// rendered, and the read-back checks it.
func byDocument(f ownField) bool {
	if v, ok := f.Value.(float64); ok && v != float64(int64(v)) {
		return true
	}
	if _, list := f.Value.([]any); list {
		return true
	}
	last := f.Path[strings.LastIndex(f.Path, ".")+1:]
	_, err := strconv.Atoi(last)
	return f.Retyped || err == nil
}

// keepFields sets an overlay's fields in a copy as its own, so that a later
// version of the base does not replace them.
func keepFields(c cubclient.Client, space string, fields []ownField, why string) error {
	// Once a resource's name is set, the copy holds it under the new one,
	// and the fields that follow are set on it by that name.
	names := map[string]string{}
	for _, f := range fields {
		key := f.Kind + "/" + f.Name
		if own, ok := names[key]; ok {
			f.Name = own
		}
		if f.Path == "metadata.name" {
			names[key] = fmt.Sprint(f.Value)
		}
		resource, fn := fieldArgs(f)
		args := []string{"function", "set", "--space", space, "--toolchain", "Kubernetes/YAML", "--protect", "--change-desc", why}
		// --resource finds the unit by the resource; a unit named with it is refused.
		if resource != "" {
			args = append(args, "--resource", resource)
		} else {
			args = append(args, "--unit", "app")
		}
		args = append(append(args, "--"), fn...)
		if _, err := c.Run(args...); err != nil {
			return fmt.Errorf("could not keep %s as %s's own: %v", unescapePath(f.Path), space, hubError(err))
		}
	}
	return nil
}

func marshalDocs(docs []map[string]any) []byte {
	var b bytes.Buffer
	for i, d := range docs {
		if i > 0 {
			b.WriteString("---\n")
		}
		out, _ := yaml.Marshal(d)
		b.Write(out)
	}
	return b.Bytes()
}

// adoptKustomize makes a Kustomize repository an app: its base, rendered, as
// the base; a staging copy with the staging overlay's differences as its own;
// and a live copy with the production overlay's as its own, which takes a
// change to the base only once the person approves. Every step is an
// ordinary cub command, and the person's files are not changed.
func kustomizeNotePath(dir, noteDir string) (string, error) {
	if root, err := gitTop(dir); err == nil {
		dir = root
	}
	return journal.PrivateNotePath(dir, noteDir)
}

func adoptKustomize(cub, name, dir string, k *kustomizeApp, dry bool, reason, notePath string, noteOutside, finishWithAgent, coldStarter bool) error {
	var read []string
	read = append(read, k.base)
	for _, copy := range []string{"staging", "live"} {
		if o, ok := k.own[copy]; ok {
			read = append(read, o.Dir+" for "+copy)
		}
	}
	var overlays []string
	if o, ok := k.own["staging"]; ok {
		overlays = append(overlays, o.Dir+" for staging")
	}
	if o, ok := k.own["live"]; ok {
		overlays = append(overlays, o.Dir+" for production")
	}
	from := "as kustomize renders it from " + k.base
	if len(overlays) > 0 {
		from += ", with " + listWords(overlays)
	}
	given := reason != ""
	if !given {
		reason = fmt.Sprintf("%s's configuration, %s", name, from)
	}
	ownReason := func(copy string) string {
		if given {
			return reason
		}
		return fmt.Sprintf("%s's %s, from %s", name, copy, k.own[copy].Dir)
	}
	ownLine := func(copy string) string {
		o, ok := k.own[copy]
		if !ok {
			return ""
		}
		return fmt.Sprintf(", with its own values from %s: %s", o.Dir, k.labels(o.Fields))
	}
	// An overlay that does what its copy cannot hold is refused before
	// anything is written, and a dry run refuses it the same.
	if err := notHeld(name, k); err != nil {
		return err
	}
	c, err := adoptClient(cub, name)
	if err != nil {
		return err
	}
	if dry {
		fmt.Printf("Nothing was changed. Without --dry-run, ConfigHub would keep %s's configuration, %s:\n", name, from)
		fmt.Printf("  It would keep three copies of it: %s-base, the base's manifests that staging and production start from (%s); %s-staging; and %s-live, for production.\n", name, strings.Join(k.resources, ", "), name, name)
		fmt.Printf("  Staging would have the base's manifests%s.\n", ownLine("staging"))
		fmt.Printf("  Production would hold everything %s renders%s, so nothing would wait for your approval.\n", k.liveFolder(), ownLine("live"))
		if len(k.others) > 0 {
			fmt.Printf("  It would not take %s: adopt makes a staging and a production copy only.\n", strings.Join(k.others, ", "))
		}
		if len(k.secrets) > 0 {
			fmt.Printf("  It would leave out %s: a secret's value does not go into ConfigHub, and cub mini deploy-from-hub will not move delivery while the repository renders one.\n", strings.Join(k.secrets, ", "))
		}
		fmt.Printf("  Then it would read each copy back and compare it with what its folder renders. If one differs, it removes what it made and adopts nothing.\n")
		return nil
	}
	tmp, err := os.CreateTemp("", name+"-base-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(k.rendered); err != nil {
		return err
	}
	tmp.Close()
	steps := [][]string{
		// How the app is kept, so that cub mini copies writes each copy as manifests.
		{"component", "create", name, "--annotation", formatAnnotation + "=kustomize"},
		{"space", "create", name + "-base", "--component", name, "--variant", "base"},
		{"unit", "create", "--space", name + "-base", "app", tmp.Name(), "--toolchain", "Kubernetes/YAML", "--change-desc", reason},
	}
	// From here the hub is written to. An adoption that does not finish, or
	// whose copies are not what the repository renders, takes out what it made.
	made := beforeAdopt(c, name)
	undone := func(err error) error {
		return fmt.Errorf("nothing was adopted: %v. %s; your files are unchanged", err, made.remove())
	}
	for _, s := range steps {
		if _, err := c.Run(s...); err != nil {
			return undone(fmt.Errorf("could not adopt %s: %s: %v", name, strings.Join(s[:2], " "), hubError(err)))
		}
	}
	makeCopy := func(copy string) error {
		if _, err := c.Run("variant", "create", copy, name+"-base"); err != nil {
			return fmt.Errorf("could not make %s for %s: %v", copy, name, hubError(err))
		}
		return keepFields(c, name+"-"+copy, k.own[copy].Fields, ownReason(copy))
	}
	// Only a new owner is signed in on the cold path. The two copies use
	// independent Units. Join them before enabling the gate or exposing any
	// agent credentials, and before undoing a failed adoption.
	var staging chan error
	if coldStarter {
		staging = make(chan error, 1)
		go func() { staging <- makeCopy("staging") }()
	}
	// The live overlay holds what production already runs.
	err = makeCopy("live")
	if staging != nil {
		err = errors.Join(err, <-staging)
	}
	if err != nil {
		return undone(err)
	}
	// The gate changes the workflow and Space metadata. The render check
	// reads the already-written Unit data. Both must pass before wiring.
	var rendered chan error
	if coldStarter {
		rendered = make(chan error, 1)
		go func() { rendered <- adoptedAsRendered(c, name, k, true) }()
	}
	approval := []string{name, "--variant", "live"}
	if finishWithAgent {
		// Cold GitOps setup checks and prepares the staging workflow once,
		// alongside attachment, before granting the agent any rights.
		err = requireApproval(cub, approval, approvalSetup{agentNamed: true, deferCopyWorkflows: coldStarter, releaseApproval: true})
	} else {
		_, err = c.Run(append([]string{"mini", "require-approval"}, approval...)...)
	}
	var renderErr error
	if rendered != nil {
		renderErr = <-rendered
	}
	if err != nil {
		return undone(fmt.Errorf("could not adopt %s: mini require-approval: %v", name, hubError(err)))
	}
	if finishWithAgent {
		fmt.Printf("Approval: %[1]s-live takes a change only by a change order under workflows/%[1]s-live-approval, which waits for: approval.\n", name)
	}
	if !coldStarter {
		if err := makeCopy("staging"); err != nil {
			return undone(err)
		}
		renderErr = adoptedAsRendered(c, name, k, false)
	}
	// The check that holds whatever an overlay does: the base and each copy
	// are read back, and each has to be what its folder renders.
	if renderErr != nil {
		return undone(fmt.Errorf("%v. Set that in %s, where every copy has it, or take it out of the overlay, and adopt again", renderErr, k.base))
	}
	// A note in the folder that the hub holds it now, so the plugin offers adopt
	// for it no more, with what the repository renders, field by field, so
	// that cub mini upload from any clone proposes only what that clone changed.
	docs, _ := documents(k.rendered)
	last := map[string]map[string]string{"base": fieldText(manifestFields(docs))}
	for copy, o := range k.own {
		last[copy] = fieldText(overlayFields(o.Fields))
	}
	note := journal.AdoptedNote{Name: name, Last: last}
	if notePath != "" {
		if err := journal.WritePrivateAdoptedNote(notePath, note); err != nil {
			return undone(fmt.Errorf("could not write the private Kustomize tracking note: %w", err))
		}
		fmt.Printf("  The note of what the repository rendered is kept in %s, outside the checkout.\n", notePath)
	} else if noteOutside {
		if err := journal.WriteAdoptedNoteOutside(dir, note); err != nil {
			return fmt.Errorf("could not keep the Kustomize tracking note: %w", err)
		}
	} else {
		_ = journal.WriteAdoptedNote(dir, note)
	}
	fmt.Printf("ConfigHub now keeps %s's configuration, %s. Your files are unchanged.\n", name, from)
	fmt.Printf("  It keeps three copies of it: %s-base, the base's manifests that staging and production start from (%s); %s-staging; and %s-live, for production.\n", name, strings.Join(k.resources, ", "), name, name)
	if len(k.secrets) > 0 {
		// Said here, so that it is not first learned when delivery is moved.
		fmt.Printf("  ConfigHub did not keep %s: a secret's value does not go into ConfigHub. While the repository renders a Secret, cub mini deploy-from-hub will not move this app's delivery to ConfigHub, as the copy would deploy without it.\n", strings.Join(k.secrets, ", "))
	}
	if len(k.others) > 0 {
		fmt.Printf("  ConfigHub did not take %s: adopt makes a staging and a production copy only. To make another copy: cub variant create NAME %s-base\n", strings.Join(k.others, ", "), name)
	}
	fmt.Printf("  Staging has the base's manifests now%s.\n", ownLine("staging"))
	fmt.Print(kustomizeLiveLine(name, ownLine("live"), k.liveFolder()))
	fmt.Printf("  To write each copy's manifests out as ConfigHub holds them: cub mini copies %s --to DIR\n", name)
	if !finishWithAgent {
		noteSeen(c, name, nil)
		reportSetupAfterAction(os.Stdout, c, name)
	}
	return nil
}

// kustomizeLiveLine is what adopt says of the live copy of a Kustomize app.
// Adopt makes no change order for one: each copy is read back and has to be
// what its folder renders, so live holds all of it from the start.
func kustomizeLiveLine(name, own, overlay string) string {
	return fmt.Sprintf("  Production has everything %s renders%s, so nothing waits for your approval now. A later change to the base will reach production only after you approve it.\n", overlay, own)
}

// liveFolder is the folder live's copy is rendered from: its overlay, or the
// base where no overlay is live's.
func (k *kustomizeApp) liveFolder() string {
	if o, ok := k.own["live"]; ok {
		return o.Dir
	}
	return k.base
}
