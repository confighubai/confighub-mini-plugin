package promote

import (
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

type need struct {
	Unit, Path, Attribute string
	Required              map[string]string
}

type provider struct{ Space, Unit string }

// made is a Space made from a Component's base.
type made struct{ Slug, Variant, Target string }

var plain = regexp.MustCompile(`\.(ya?ml|json|env|properties|toml|ini)$`)

func sortedSet(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// held is a value as a Space holds it, and the Unit it is in.
type held struct{ unit, value string }

// heldValues is what a Space holds: each value by its path, the Unit that
// holds each resource by Kind/name/, and the one settings file, when the
// Space has exactly one, which a new key goes into.
type heldValues struct {
	values    map[string]held
	resources map[string]string
	settings  string
}

// heldIn reads a Space's values as its Units hold them, each read in the
// form its toolchain writes: an env file as KEY=VALUE lines, the rest as
// YAML, JSON or the settings file's own form.
func heldIn(c cubclient.Client, space string) (heldValues, error) {
	h := heldValues{values: map[string]held{}, resources: map[string]string{}}
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return h, err
	}
	settingsFiles := 0
	for _, r := range units {
		u := object(r, "Unit")
		slug, toolchain := cubclient.String(u, "Slug"), cubclient.String(u, "ToolchainType")
		data, err := c.Run("unit", "data", slug, "--space", space)
		if err != nil {
			return h, hubError(err)
		}
		var values map[string]string
		if strings.HasPrefix(toolchain, "AppConfig/") {
			settingsFiles++
			h.settings = slug
			values = settingsValues(toolchain, slug, data)
		} else {
			values, _ = journal.Flat(slug+".yaml", data)
		}
		for p, v := range values {
			h.values[p] = held{slug, v}
			if res := resourceOf(p); res != "" {
				h.resources[res] = slug
			}
		}
	}
	if settingsFiles != 1 {
		h.settings = ""
	}
	return h, nil
}

// settingsValues reads a settings file's Unit as its toolchain writes it.
func settingsValues(toolchain, slug string, data []byte) map[string]string {
	if toolchain == "AppConfig/Env" {
		return envValues(string(data))
	}
	ext := strings.ToLower(strings.TrimPrefix(toolchain, "AppConfig/"))
	if ext == "" {
		ext = "yaml"
	}
	values, _ := journal.Flat(slug+"."+ext, data)
	return values
}

// resourceOf is the Kind/name/ a value's path starts with, or "" for a file
// that names no resources, such as an env file.
func resourceOf(path string) string {
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 3 || parts[0] == "" || parts[0][0] < 'A' || parts[0][0] > 'Z' {
		return ""
	}
	return parts[0] + "/" + parts[1] + "/"
}

// filesIn lists the files named, and those in the folders named.
func filesIn(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		err := filepath.WalkDir(p, func(f string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && strings.HasPrefix(d.Name(), ".") && f != p {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				out = append(out, f)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fileHasResource says whether one of the files still holds the resource.
func fileHasResource(files []string, res string) bool {
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if values, ok := journal.Flat(f, data); ok {
			for p := range values {
				if strings.HasPrefix(p, res) {
					return true
				}
			}
		}
	}
	return false
}

// adoptedComponent resolves the Component name recorded for an adopted folder
// (or a file inside one) via .confighub-app or its remembered private note.
func adoptedComponent(path string) string {
	dir := noteDirOf([]string{path})
	if dir == "" {
		return ""
	}
	if name := journal.AdoptedName(dir); name != "" {
		return name
	}
	return journal.PrivateNoteName(dir)
}

// applyReasonAlias lets --reason and --change-desc work interchangeably while
// rejecting conflicting non-empty values for both on one invocation.
func applyReasonAlias(primary, alias *string, primaryFlag, aliasFlag string) error {
	a := strings.TrimSpace(*alias)
	if a == "" {
		return nil
	}
	p := strings.TrimSpace(*primary)
	if p == "" {
		*primary = *alias
		return nil
	}
	if p != a {
		return fmt.Errorf("pass only one of %s or %s", primaryFlag, aliasFlag)
	}
	return nil
}

// Upload is "cub mini upload". It is "cub variant upload" with the rest of the
// request filled in: the configuration is loaded as a Component's base, and
//
//   - the first time, when the hub has one cluster, a variant is made for it,
//     whatever the configuration leaves for the platform to fill is tied to
//     the Unit on that cluster that provides it, and it is published;
//   - a later time, the Spaces made from the base are shown what they would
//     take and what they would keep, and take it once the person agrees.
//
// Every step is an ordinary cub command: "cub variant upload", "cub variant
// create --target", "cub link create", "cub variant promote" and "cub release
// publish". What it adds is finding the Unit to link to, and the defaults.
func Upload(cub string, args []string) error {
	flags := words.NewFlags("upload")
	component := flags.String("component", "", "name of the Component; default the name of the folder or file")
	target := flags.String("target", "", "the cluster's target, as <space>/<target>; default the hub's only target; none to deliver it to no cluster")
	variant := flags.String("variant", "", "name of the variant made for the cluster; default the target's Space")
	namespace := flags.String("namespace", "", "namespace for resources that name none")
	reason := flags.String("change-desc", "", "change description recorded on what is written")
	reasonAlias := flags.String("reason", "", "")
	yes := flags.Bool("yes", false, "take a later version onto what is running without asking")
	dry := flags.Bool("dry-run", false, "report what would be uploaded, and write nothing")
	recordSource := flags.Bool("record-source", false, "record the proposer-reported Git commit and working-tree state with this proposal")
	snapshotID := flags.String("snapshot-id", "", "proposer-reported snapshot: daytona:ID, tar-sha256:HEX or image-sha256:HEX")
	noteDir := flags.String("note-dir", "", "read and update a Kustomize tracking note in an existing private directory outside the checkout")
	roll := flags.Bool("roll-on-configmap", false, "keep the annotation cub variant upload adds to each pod template that uses a ConfigMap, so that its pods restart when the ConfigMap changes")
	askedBy := flags.String("asked-by", "", "the ID of the request another agent made for this change, with cub mini ask; it is checked against the hub before anything is set")
	var paths []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		paths = append(paths, rest[0])
		rest = rest[1:]
	}
	if err := applyReasonAlias(reason, reasonAlias, "--change-desc", "--reason"); err != nil {
		return err
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	switch {
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	case len(paths) == 0:
		return fmt.Errorf("name the files, the folder or the oci:// reference to upload")
	}
	source, err := proposalSourceForUpload(paths, *recordSource, *snapshotID)
	if err != nil {
		return fmt.Errorf("invalid proposal source: %w", err)
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	if *component == "" {
		if !strings.Contains(paths[0], "://") {
			*component = adoptedComponent(paths[0])
		}
		if *component == "" {
			// A Component is called what its folder or file is called.
			name := filepath.Base(filepath.Clean(paths[0]))
			if abs, err := filepath.Abs(paths[0]); err == nil && !strings.Contains(paths[0], "://") {
				name = filepath.Base(abs)
			}
			*component = strings.ToLower(plain.ReplaceAllString(name, ""))
		}
	}
	if !slug.MatchString(*component) {
		return fmt.Errorf("%q cannot be a Component's name; give one with --component NAME", *component)
	}
	if *reason == "" {
		*reason = "Uploaded with cub mini upload"
	}
	base := *component + "-base"
	exists, variants, err := componentSpaces(c, *component)
	if err != nil {
		return err
	}
	if exists && !strings.Contains(paths[0], "://") && settingsFormat(c, *component) == "kustomize" {
		// What a Kustomize repository renders, not its files, is what the
		// hub holds of it, so it is compared as adopt took it.
		journal.CountFlow("M3")
		notePath := ""
		if *noteDir != "" {
			if len(paths) != 1 {
				return fmt.Errorf("--note-dir needs one Kustomize checkout")
			}
			notePath, err = kustomizeNotePath(paths[0], *noteDir)
			if err != nil {
				return err
			}
		}
		if *askedBy != "" {
			return fmt.Errorf("nothing was changed: --asked-by is for an app adopted from settings files; a Kustomize app's proposal cannot name a request yet")
		}
		return proposeKustomize(cub, c, *component, paths[0], slugs(variants), *reason, *dry, notePath)
	}
	if *noteDir != "" {
		return fmt.Errorf("--note-dir is for an adopted Kustomize checkout")
	}
	// A Component whose copy takes changes only once approved takes no new
	// version as a whole: its files' changed values are set in the base, with
	// the reason, and the copy is asked for, so they wait for the person. A
	// dry run goes the same way, since cub's own dry run of the files as a
	// whole cannot stand for it: a settings file such as .env names no Unit,
	// so "cub variant upload --dry-run" refuses it, while the real upload
	// sets each value in the Unit that holds it.
	if exists && !strings.Contains(paths[0], "://") {
		var gated []string
		for _, v := range slugs(variants) {
			if wf, err := approvalWorkflow(c, v); err == nil && wf != "" {
				gated = append(gated, v)
			}
		}
		if len(gated) > 0 {
			uploadAskedID = *askedBy
			defer func() { uploadAskedID, uploadAsked = "", nil }()
			return proposeFilesWithSource(cub, c, *component, paths, slugs(variants), *reason, *dry, source)
		}
	}
	if *askedBy != "" {
		return fmt.Errorf("nothing was changed: --asked-by names the request a proposal was asked by, and %s has no copy that waits for an approval, so nothing would be proposed", *component)
	}
	upload := append([]string{"variant", "upload"}, paths...)
	upload = append(upload, "--component", *component, "--variant", "base", "--space", base, "--change-desc", *reason)
	if *namespace != "" {
		upload = append(upload, "--namespace", *namespace)
	}
	if *dry {
		upload = append(upload, "--dry-run")
	} else if len(variants) > 0 || *yes {
		// cub asks before a Unit is emptied, because its resources would leave
		// the cluster at the next Release. With variants made from the base,
		// nothing running takes this upload until the take below, which shows
		// what would be removed and asks there.
		upload = append(upload, "--yes")
	} else if exists {
		// cub's question cannot reach the person through this command, so it
		// is asked here, from a preview.
		preview, err := c.Run(append(upload, "--dry-run")...)
		if err != nil {
			return hubError(err)
		}
		var emptied []string
		for _, line := range strings.Split(string(preview), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "Empty" {
				emptied = append(emptied, f[1])
			}
		}
		if len(emptied) > 0 {
			fmt.Printf("This version no longer has %s, which would be emptied: %s\n", words.Count(len(emptied), "Unit"), strings.Join(emptied, ", "))
			if !confirm("Go ahead?") {
				return fmt.Errorf("nothing was changed; to go ahead: cub mini upload %s --component %s --yes", strings.Join(paths, " "), *component)
			}
			upload = append(upload, "--yes")
		}
	}
	out, err := c.Run(upload...)
	if err != nil {
		return hubError(err)
	}
	for _, line := range uploadAccount(string(out)) {
		fmt.Println(line)
	}
	if !*dry && !strings.Contains(paths[0], "://") {
		// What the hub holds of the person's files is what they hold, so
		// that an app taken over as it runs restarts nothing.
		files, err := filesIn(paths)
		if err != nil {
			return err
		}
		if *roll {
			rolled, err := rollOnConfigMap(c, base, *reason)
			if err != nil {
				return err
			}
			if len(rolled) > 0 {
				fmt.Printf("Pod templates given ConfigHub's ConfigMap hash annotation again (%s): a change to a ConfigMap they use restarts their pods, and they restart once when this reaches a cluster.\n", strings.Join(rolled, ", "))
			}
		} else {
			kept, err := KeepPodTemplates(c, base, files, "")
			if err != nil {
				return err
			}
			if len(kept) > 0 {
				fmt.Println(keptLine(kept))
			}
		}
	}
	if *dry {
		switch {
		case len(variants) > 0:
			fmt.Printf("\nThen %s would be shown what to take and keep. Nothing has been changed.\n", strings.Join(slugs(variants), ", "))
		case !exists && *target == "none":
			fmt.Println("\nThen it would be kept here, delivered to no cluster. Nothing has been changed.")
		case !exists:
			fmt.Println("\nThen, if this hub has one cluster, it would be run there. Nothing has been changed.")
		default:
			fmt.Println("\nNothing has been changed.")
		}
		return nil
	}
	if len(variants) > 0 {
		// Already in use: what is made from the base takes the change by
		// promotion, shown first. A copy that takes changes only once approved
		// is asked for with a change order, which waits for the person; so an
		// agent's new version of the files is a proposal, and the files, once
		// it is approved, are what that copy runs.
		journal.CountFlow("M3")
		var open []string
		for _, v := range slugs(variants) {
			wf, err := approvalWorkflow(c, v)
			if err != nil || wf == "" {
				open = append(open, v)
				continue
			}
			if _, err := proposeUpload(c, *component, v, wf, *reason, nil, "", nil); err != nil {
				return err
			}
		}
		if len(open) == 0 {
			return nil
		}
		return takeLater(cub, open, "Take the later version of "+*component, *yes, true)
	}
	if *target == "none" {
		// A copy for a cluster that deploys it from Git today: delivering it
		// as well would give that cluster two controllers for the same
		// objects, so the move is deploy-from-hub's, which repoints the one.
		if *variant == "" {
			return fmt.Errorf("name the copy: --variant V, with --target none")
		}
		space := *component + "-" + *variant
		if _, err := c.Run("variant", "create", *variant, base, "--space-pattern", "template:"+space, "--change-desc", *reason); err != nil {
			return hubError(err)
		}
		fmt.Printf("%-24s kept here, delivered to no cluster\n", space)
		fmt.Printf("Changes to it are made in this hub. For the cluster that deploys it from Git to deploy it from here instead:\n  cub mini deploy-from-hub %s --variant %s --kube-context KUBE_CONTEXT\n", *component, *variant)
		return nil
	}
	if *target == "" {
		targets, err := onlyTarget(c)
		switch {
		case err != nil:
			return err
		case len(targets) != 1 && *variant != "":
			// A copy of one's own with no cluster named: it is kept in this hub
			// and written out for the Git or registry it runs from.
			space := *component + "-" + *variant
			if _, err := c.Run("variant", "create", *variant, base, "--space-pattern", "template:"+space, "--change-desc", *reason); err != nil {
				return hubError(err)
			}
			if len(targets) == 0 {
				fmt.Printf("%-24s not running anywhere: this hub has no cluster\n", space)
			} else {
				fmt.Printf("%-24s not running anywhere: this hub has several clusters (%s); to deliver it to one, upload with --target\n", space, strings.Join(targets, ", "))
			}
			fmt.Printf("Changes to it are made in this hub. It comes out as plain files, for the Git or registry it runs from, with a list of what was changed here and why:\n  cub mini copy %s --variant %s --to-dir DIRECTORY\n", *component, *variant)
			return nil
		case len(targets) == 0:
			fmt.Printf("\n%s is in the hub. It is not running anywhere: this hub has no cluster.\n", *component)
			return nil
		case len(targets) > 1:
			fmt.Printf("\n%s is in the hub. It is not running anywhere: this hub has several clusters (%s). Say which with --target.\n", *component, strings.Join(targets, ", "))
			return nil
		}
		*target = targets[0]
	}
	if strings.Count(*target, "/") != 1 {
		return fmt.Errorf("say which cluster: --target SPACE/TARGET, as \"cub cluster up\" printed it")
	}
	targetSpace, targetSlug, _ := strings.Cut(*target, "/")
	t, err := c.Object("Target", "target", "get", targetSlug, "--space", targetSpace)
	if err != nil {
		return fmt.Errorf("there is no target %s: %w", *target, hubError(err))
	}
	if *variant == "" {
		*variant = targetSpace
	}
	space := *component + "-" + *variant
	if _, err := c.Run("variant", "create", *variant, base, "--space-pattern", "template:"+space, "--target", *target, "--change-desc", *reason); err != nil {
		return hubError(err)
	}
	fmt.Printf("%-24s for %s\n", space, *target)
	open, err := tie(c, space, cubclient.String(t, "TargetID"), *target)
	if err != nil {
		return err
	}
	if open > 0 {
		fmt.Printf("\nUploaded, and not published: %s left for the platform %s unfilled. When %s filled:\n  cub release publish %s\n", words.Count(open, "value"), words.Agree(open, "is", "are"), words.Agree(open, "it is", "they are"), space)
		return nil
	}
	fmt.Println(deliverSpace(c, space, *target))
	fmt.Printf("From now on, changes to it are made in this hub. It comes out again as plain files, with a list of what was changed here and why:\n  cub mini copy %s --to-dir DIRECTORY\n", *component)
	return nil
}

func slugs(in []made) []string {
	var out []string
	for _, m := range in {
		out = append(out, m.Slug)
	}
	return out
}

// componentSpaces says whether a Component's base is in the hub, and lists the
// Spaces made from it.
// ownSpaces lists a Component's own Spaces, and its base's ID, empty when it
// has none. Only these are listed: an organization's hub may have thousands of
// Spaces, and one it cannot read should not stop this.
func ownSpaces(c cubclient.Client, component string) ([]map[string]any, string, error) {
	bases, err := rows(c, "space", "list", "--where", "Slug = '"+component+"-base'")
	if err != nil {
		return nil, "", err
	}
	baseID, componentID := "", ""
	for _, r := range bases {
		sp := object(r, "Space")
		baseID, componentID = cubclient.String(sp, "SpaceID"), cubclient.String(sp, "ComponentID")
	}
	switch {
	case baseID == "":
		return nil, "", nil
	case componentID == "":
		listed, err := rows(c, "space", "list")
		return listed, baseID, err
	}
	listed, err := rows(c, "space", "list", "--where", "ComponentID = '"+componentID+"'")
	return listed, baseID, err
}

func componentSpaces(c cubclient.Client, component string) (bool, []made, error) {
	listed, baseID, err := ownSpaces(c, component)
	if err != nil || baseID == "" {
		return false, nil, err
	}
	var out []made
	for _, r := range listed {
		sp := object(r, "Space")
		if cubclient.String(object(sp, "Annotations"), "UpstreamSpaceID") == baseID {
			target := cubclient.String(sp, "ReleaseTargetID")
			if strings.Trim(target, "0-") == "" {
				target = ""
			}
			out = append(out, made{cubclient.String(sp, "Slug"), cubclient.String(object(sp, "Labels"), "Variant"), target})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return true, out, nil
}

// tie links whatever a Space's Units leave unfilled to the one Unit on the same
// target that provides it. It returns how many values are still unfilled.
func tie(c cubclient.Client, space, targetID, target string) (int, error) {
	needs, err := unfilled(c, space)
	if err != nil || len(needs) == 0 {
		return 0, err
	}
	provided, err := providersOn(c, targetID, space)
	if err != nil {
		return 0, err
	}
	open := 0
	linked := map[string]bool{}
	for _, n := range needs {
		var found []provider
		for p, offers := range provided {
			for _, o := range offers {
				if o.Attribute == n.Attribute && covers(o.Required, n.Required) {
					found = append(found, p)
					break
				}
			}
		}
		what := n.Path
		if kind := n.Required["ResourceType"]; kind != "" {
			what += " (" + kind[strings.LastIndex(kind, "/")+1:] + ")"
		}
		switch len(found) {
		case 0:
			open++
			fmt.Printf("  %s: nothing delivered to %s provides %s\n", n.Unit, target, what)
		case 1:
			p := found[0]
			if key := n.Unit + ">" + p.Space + "/" + p.Unit; !linked[key] {
				linked[key] = true
				if _, err := c.Run("link", "create", "--space", space, n.Unit+"-to-"+p.Unit, n.Unit, p.Unit, p.Space); err != nil {
					return open, fmt.Errorf("%s could not be tied to %s/%s: %w", n.Unit, p.Space, p.Unit, hubError(err))
				}
			}
			fmt.Printf("  %s: %s supplied by %s in %s\n", n.Unit, what, p.Unit, p.Space)
		default:
			open++
			var names []string
			for _, p := range found {
				names = append(names, p.Space+"/"+p.Unit)
			}
			sort.Strings(names)
			fmt.Printf("  %s: %s could come from %s. Choose one:\n    cub link create --space %s LINK-NAME %s UNIT ITS-SPACE\n", n.Unit, what, strings.Join(names, " or "), space, n.Unit)
		}
	}
	if left, err := unfilled(c, space); err != nil {
		return open, err
	} else if open == 0 && len(left) > 0 {
		open = len(left)
		fmt.Printf("  %s %s still unfilled after linking\n", words.Count(open, "value"), words.Agree(open, "is", "are"))
	}
	return open, nil
}

// unfilled lists what a Space's Units still need from somewhere else.
func unfilled(c cubclient.Client, space string) ([]need, error) {
	listed, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	var out []need
	for _, r := range listed {
		u := object(r, "Unit")
		paths, _ := u["NeededPaths"].([]any)
		for _, e := range paths {
			p, _ := e.(map[string]any)
			d := object(p, "Details")
			if bound := cubclient.String(d, "BoundLinkID"); strings.Trim(bound, "0-") != "" {
				continue
			}
			out = append(out, need{Unit: cubclient.String(u, "Slug"), Path: cubclient.String(p, "Path"), Attribute: cubclient.String(p, "AttributeName"), Required: strings2(object(d, "NeededRequired"))})
		}
	}
	return out, nil
}

// providersOn lists what each Unit delivered to a target offers to others,
// leaving out the Space that is asking.
func providersOn(c cubclient.Client, targetID, asking string) (map[provider][]need, error) {
	listed, err := rows(c, "unit", "list", "--space", "*")
	if err != nil {
		return nil, err
	}
	out := map[provider][]need{}
	for _, r := range listed {
		u := object(r, "Unit")
		space := cubclient.String(object(r, "Space"), "Slug")
		if cubclient.String(u, "TargetID") != targetID || space == asking || space == "" {
			continue
		}
		paths, _ := u["ProvidedPaths"].([]any)
		for _, e := range paths {
			p, _ := e.(map[string]any)
			d := object(p, "Details")
			if ok, _ := d["IsProvided"].(bool); !ok {
				continue
			}
			key := provider{space, cubclient.String(u, "Slug")}
			out[key] = append(out[key], need{Attribute: cubclient.String(p, "AttributeName"), Required: strings2(object(d, "ProvidedProperties"))})
		}
	}
	return out, nil
}

// covers says whether what a Unit provides has every property a need requires.
func covers(provided, required map[string]string) bool {
	for k, v := range required {
		if provided[k] != v {
			return false
		}
	}
	return true
}

// uploadAccount is what is shown of cub's output: what the upload does to each
// Unit, and its note of the Secrets it left out, since those have to be applied
// some other way and nothing else would say so.
func uploadAccount(out string) []string {
	var lines []string
	inNote := false
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "Note: ") && strings.Contains(t, "Secret(s) were NOT uploaded") {
			inNote = true
			lines = append(lines, line)
			continue
		}
		if inNote {
			if t != "" && line != t {
				lines = append(lines, line)
				continue
			}
			inNote = false
		}
		for _, word := range []string{"Space ", "Create ", "Update ", "Unchanged ", "Empty ", "Revive ", "Adopt "} {
			if strings.HasPrefix(t, word) {
				lines = append(lines, line)
			}
		}
	}
	return lines
}
