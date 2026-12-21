package promote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/terminal"
)

type copyUnit struct {
	Slug        string            `json:"slug"`
	ID          string            `json:"id"`
	Reason      string            `json:"reason,omitempty"`
	Revision    int               `json:"revision"`
	File        string            `json:"file"`
	Data        []byte            `json:"-"`
	History     []copyRevision    `json:"-"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	// The format of the Unit's data, such as Kubernetes/YAML or AppConfig/Env.
	// Without it the other hub reads every Unit as Kubernetes.
	Toolchain string `json:"toolchain,omitempty"`
	// RESOURCE_TYPE:RESOURCE_NAME:PATH, as "cub unit set-protection" takes them
	Protect []string `json:"protect,omitempty"`
}

type copyLink struct {
	Slug string `json:"slug"`
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type"`
	// What the Link reads and writes, such as the paths and getters of a
	// TransformPaths Link, which cannot be made again from its type alone.
	Def map[string]any `json:"def,omitempty"`
}

// linkBookkeeping are the fields of a Link that say which one it is, where,
// and when, or that only the server sets; the rest define it. cub refuses a
// Link given a field only the server sets, and UpstreamLinkID and
// UpstreamSpaceID name Links and Spaces of the hub the copy came from.
var linkBookkeeping = map[string]bool{"LinkID": true, "OrganizationID": true, "SpaceID": true, "SpaceSlug": true, "FromUnitID": true, "ToUnitID": true,
	"ToSpaceID": true, "CreatedAt": true, "UpdatedAt": true, "Version": true, "Hash": true, "Permissions": true, "EntityType": true, "Slug": true,
	"DownstreamLastMergedRevisionNum": true, "UpstreamLastMergedRevisionNum": true,
	"Stale": true, "UpstreamLinkID": true, "UpstreamSpaceID": true, "BackingUnitID": true, "Bindings": true}

// linkDefinition is what defines a Link, without its bookkeeping. A file
// written by an earlier package can hold some of that, so it is taken out
// when the Link is made as well as when it is read.
func linkDefinition(l map[string]any) map[string]any {
	def := map[string]any{}
	for k, v := range l {
		if !linkBookkeeping[k] && v != nil {
			def[k] = v
		}
	}
	return def
}

type copySpace struct {
	Slug       string            `json:"slug"`
	ID         string            `json:"id"`
	Component  string            `json:"component,omitempty"`
	Upstream   string            `json:"madeFrom,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Units      []copyUnit        `json:"units"`
	Links      []copyLink        `json:"links,omitempty"`
	OtherLinks int               `json:"linksNotCopied,omitempty"`
	Triggers   []copyTrigger     `json:"triggers,omitempty"`
	// RulesFrom selects the Triggers of another Space, as a pattern's rules.
	RulesFrom string `json:"whereTrigger,omitempty"`
}

// A copyTrigger is a Trigger a function runs from, with the arguments it takes
// on the command line. One that runs on a channel, runs a stored invocation or
// is narrowed to some Units is left behind, and counted.
type copyTrigger struct {
	Slug      string   `json:"slug"`
	Event     string   `json:"event"`
	Toolchain string   `json:"toolchain"`
	Function  string   `json:"function"`
	Args      []string `json:"args,omitempty"`
	Warn      bool     `json:"warn,omitempty"`
	Disabled  bool     `json:"disabled,omitempty"`
}

type copyComponent struct {
	Slug        string            `json:"slug"`
	DisplayName string            `json:"displayName,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Workflows   bool              `json:"namesChangeWorkflows,omitempty"`
	ID          string            `json:"-"`
	// RequireWorkflow says the Component takes changes only by change order,
	// and Gates which of its copies take one only once approved. The copy
	// makes each of those wait for an approval where it is copied to.
	RequireWorkflow bool       `json:"requireChangeWorkflow,omitempty"`
	Gates           []copyGate `json:"approvalRequired,omitempty"`
	// GatesRead says RequireWorkflow and Gates were read. A copy file from
	// before they were carried, or a hub whose workflows could not be read,
	// leaves it false, and the copy then says which copies take changes with
	// no approval, and the command for each.
	GatesRead bool     `json:"approvalRead,omitempty"`
	allowed   []string `json:"-"`
}

// copyGate is a copy of a Component that takes a change only once approved:
// the variant, the workflow it waits under, whether it also waits for a
// check of a copy already running the change, and whether publishing it
// waits for the approval too.
type copyGate struct {
	Variant  string `json:"variant"`
	Workflow string `json:"workflow,omitempty"`
	Checked  bool   `json:"afterCheck,omitempty"`
	Release  bool   `json:"release,omitempty"`
}

type many []string

func (m *many) String() string { return strings.Join(*m, ",") }
func (m *many) Set(v string) error {
	*m = append(*m, strings.Split(v, ",")...)
	return nil
}

// copyBundle is what a copy carries: Components, their Spaces and Units, and
// where they came from. It is read from a hub or a file, and written to a hub or
// a file.
type copyBundle struct {
	Format       string          `json:"format"`
	Source       string          `json:"source"`
	Server       string          `json:"server"`
	Organization string          `json:"organization"`
	Components   []copyComponent `json:"components"`
	Spaces       []copySpace     `json:"spaces"`
}

const copyFormat = "cub-mini-copy/1"

// Copy is "cub mini copy". It copies Components between hubs: each one's base
// and the Spaces made from it. It keeps what makes them usable afterwards: the
// shape of each Space's Units, the link between a base and the Spaces made from
// it, their labels, and the values each Space protects. The other end can be a
// hub cub is signed in to, or a file, for when the two hubs cannot reach each
// other. It only reads what it copies from.
//
// Every step is an ordinary cub command. A base's Units are created as having
// come from a named source, and each Component records that source. Copying a
// later version from the same source merges it into the bases, keeping changes
// made here; the Spaces made from them take it by promotion.
func Copy(cub string, args []string) error {
	flags := words.NewFlags("copy")
	from := flags.String("from-context", "", "the cub context of the hub to copy from; it is only read")
	fromFile := flags.String("from-file", "", "a file written by --to-file, to copy from")
	toFile := flags.String("to-file", "", "write the copy to this file, from the hub cub is using or from --from-context")
	toOCI := flags.String("to-oci", "", "publish the copy at this OCI reference, such as ghcr.io/you/platform:v1, for anyone who can read it")
	fromOCI := flags.String("from-oci", "", "copy from what --to-oci published at this OCI reference")
	toDir := flags.String("to-dir", "", "write the Components out as plain files in this new directory, with a list of what was changed in the hub and why")
	where := flags.String("where-space", "", "for Spaces that belong to no Component: which to copy, as a where expression")
	name := flags.String("source-name", "", "the name later versions from that source are merged under")
	as := flags.String("name", "", "what to call the app here, when the copy holds one app: its Component and Spaces are made under this name")
	dry := flags.Bool("dry-run", false, "report what would be copied, and write nothing")
	target := flags.String("target", "", "also deliver the copied Spaces that are made from a base to this target, as <space>/<target>")
	yes := flags.Bool("yes", false, "take a later version onto what is running without asking")
	writeBack := flags.Bool("write-back", false, "write each Component kept from this folder's files back into its file, as the hub now has it")
	force := flags.Bool("force", false, "with --write-back: write into a file that has changes not committed to Git, or is not in Git")
	fromGit := flags.String("from-git", "", "a Git checkout the hub's copy was written to: take into the variant what was committed there since --since, each value with its commit as the reason")
	checkGit := flags.String("check-git", "", "a Git checkout the copy is written to: compare what its last commit has for each copy with the hub's, value by value")
	githubStatus := flags.Bool("github-status", false, "with --check-git: set the result as a status on that commit, with your own GitHub CLI sign-in")
	since := flags.String("since", "", "with --from-git: the commit the hub last wrote, or last took in; default the one recorded on each copy")
	var variants, components many
	flags.Var(&variants, "variant", "copy only this variant of each Component, and the Spaces it was made from (repeatable)")
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		components = append(components, strings.Split(rest[0], ",")...)
		rest = rest[1:]
	}
	if (*toOCI != "" || *fromOCI != "") && OCI == nil {
		return fmt.Errorf("%s", NoOCI)
	}
	if *fromGit != "" {
		if len(variants) != 1 {
			return fmt.Errorf("--from-git takes changes into one copy: name it with --variant")
		}
		return FromGit(cub, *fromGit, variants[0], *since, components, *dry)
	}
	if *writeBack {
		if *from != "" || *fromFile != "" || *fromOCI != "" || *toFile != "" || *toOCI != "" || *toDir != "" || *target != "" || len(variants) > 0 {
			return fmt.Errorf("--write-back writes this folder's files from the hub cub is using; it takes no other place to copy from or to")
		}
		return WriteBack(cub, components, *dry, *force)
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	ociRef := *fromOCI
	if ociRef != "" {
		if *from != "" || *fromFile != "" {
			return fmt.Errorf("copy from one place: a hub, a file or an OCI reference")
		}
		tmp, err := os.CreateTemp("", "confighub-mini-share-*.tar.gz")
		if err != nil {
			return err
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		digest, err := OCI.Pull(ociRef, tmp.Name())
		if err != nil {
			return err
		}
		fmt.Printf("Read %s (%s)\n", ociRef, digest)
		*fromFile = tmp.Name()
		// The reference's repository names the parent, so that a new tag is
		// taken as a later version of the same work.
		if *name == "" {
			*name = OCI.Source(ociRef)
		}
	}
	switch {
	case *toOCI != "" && *toFile+*toDir != "":
		return fmt.Errorf("publish to an OCI reference, or write to a file or a directory, not more than one")
	case *toOCI != "" && *fromFile != "":
		return fmt.Errorf("what was copied in is published from the hub it went into")
	case *from != "" && *fromFile != "":
		return fmt.Errorf("copy from a hub or from a file, not both")
	case *fromFile != "" && *toFile+*toDir != "":
		return fmt.Errorf("a file is copied into a hub; to see what it holds, open it")
	case *toFile != "" && *toDir != "":
		return fmt.Errorf("write to a file or to a directory, not both")
	case *target != "" && *toDir != "":
		return fmt.Errorf("--target delivers what is copied into a hub; a directory has no target")
	case *githubStatus && *checkGit == "":
		return fmt.Errorf("--github-status sets the result of --check-git; name the checkout with --check-git DIR")
	case *from == "" && *fromFile == "" && *toFile == "" && *toDir == "" && *toOCI == "" && *checkGit == "":
		return fmt.Errorf("say where to copy from: --from-context NAME, --from-file FILE or --from-oci REF; or --to-file FILE or --to-oci REF to share this hub's Components")
	case *where != "" && len(components)+len(variants) > 0:
		return fmt.Errorf("--where-space is for Spaces that belong to no Component; use it without Component names or --variant")
	case *target != "" && *toFile != "":
		return fmt.Errorf("--target delivers what is copied into a hub; a file has no target")
	case *where != "" && *fromFile != "":
		return fmt.Errorf("--where-space selects in a hub; a file is copied by naming its Components, or whole")
	case *as != "" && *toFile+*toOCI+*toDir+*checkGit != "":
		return fmt.Errorf("--name names the app the copy makes in this hub; what is written out keeps its name")
	case *as != "" && !appName.MatchString(*as):
		return fmt.Errorf("%q cannot name an app: use lowercase letters, digits and dashes, starting with a letter", *as)
	}
	started := time.Now()
	here := cubclient.Client{Cub: cub, Config: config, Context: context}
	var b copyBundle
	var err error
	label := filepath.Base(*fromFile)
	if ociRef != "" {
		label = ociRef
	}
	if *fromFile != "" {
		if b, err = readCopyFile(*fromFile); err != nil {
			return err
		}
		if err := repackExplanations(&b); err != nil {
			return err
		}
		if *name != "" {
			b.Source = *name
		}
		if len(components) > 0 {
			if b.Spaces, err = selectComponents(b.Spaces, components, variants); err != nil {
				return err
			}
		}
	} else {
		src := here
		label = "this hub"
		if *from != "" {
			src, label = cubclient.Client{Cub: cub, Config: config, Context: *from}, *from
		}
		if *name == "" {
			*name = src.Context
		}
		listed, ok, err := readHub(src, *name, *where, components, variants)
		if err != nil {
			if *from != "" {
				// Copying from a hub on another machine that listens there
				// only: the one sentence, at the moment it is true.
				return Unreachable(src, err, "cub --context TEAM mini copy --from-context "+*from+" COMPONENT there, and copy from TEAM here")
			}
			return err
		}
		if !ok {
			printComponents(listed.Spaces, label)
			return nil
		}
		b = listed
		// The hub it goes to starts with no history of these values, so each
		// value's reason goes with it.
		if *toDir == "" && *checkGit == "" {
			if err := carryExplanations(src, &b, b.Source); err != nil {
				return err
			}
		}
	}
	if len(b.Spaces) == 0 {
		return fmt.Errorf("nothing in %s matches", label)
	}
	sort.Slice(b.Spaces, func(i, j int) bool { return b.Spaces[i].Slug < b.Spaces[j].Slug })
	if *as != "" {
		if err := renameApp(&b, *as); err != nil {
			return err
		}
	}
	if *checkGit != "" {
		if *fromFile != "" || *toFile != "" || *toDir != "" || *toOCI != "" || *target != "" {
			return fmt.Errorf("--check-git compares a Git checkout with a hub; it copies nothing")
		}
		src := here
		if *from != "" {
			src = cubclient.Client{Cub: cub, Config: config, Context: *from}
		}
		return CheckGit(os.Stdout, src, b, *checkGit, *githubStatus)
	}
	if *toDir != "" {
		src := here
		if *from != "" {
			src = cubclient.Client{Cub: cub, Config: config, Context: *from}
		}
		return writeDir(os.Stdout, src, b, *toDir, label, *dry)
	}
	if *toOCI != "" {
		units := 0
		for _, s := range b.Spaces {
			units += len(s.Units)
			fmt.Printf("%-34s %s\n", s.Slug, words.Count(len(s.Units), "Unit"))
		}
		if *dry {
			fmt.Printf("\nWould publish %s and %s from %s at %s. Nothing has been published.\n", words.Count(len(b.Spaces), "Space"), words.Count(units, "Unit"), label, *toOCI)
			return nil
		}
		tmp, err := os.CreateTemp("", "confighub-mini-share-*.tar.gz")
		if err != nil {
			return err
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		size, err := writeCopyFile(tmp.Name(), b)
		if err != nil {
			return err
		}
		digest, err := OCI.Push(tmp.Name(), *toOCI)
		if err != nil {
			return err
		}
		fmt.Printf("\nPublished %s and %s from %s at %s (%s, %s). Nothing was changed in the hub.\n", words.Count(len(b.Spaces), "Space"), words.Count(units, "Unit"), label, *toOCI, fileSize(size), digest)
		fmt.Print("Anyone who can read it can make a hub of their own from it.\n" + handover(b, "--from-oci "+*toOCI) + "Publish a later version under a new tag; each copy takes it keeping its own changes.\n")
		return nil
	}
	if *toFile != "" {
		units := 0
		for _, s := range b.Spaces {
			units += len(s.Units)
			fmt.Printf("%-34s %s\n", s.Slug, words.Count(len(s.Units), "Unit"))
		}
		if *dry {
			fmt.Printf("\nWould write %s and %s from %s to %s. Nothing has been written.\n", words.Count(len(b.Spaces), "Space"), words.Count(units, "Unit"), label, *toFile)
			return nil
		}
		size, err := writeCopyFile(*toFile, b)
		if err != nil {
			return err
		}
		fmt.Printf("\nWrote %s and %s from %s to %s (%s). Nothing was changed in the hub.\n", words.Count(len(b.Spaces), "Space"), words.Count(units, "Unit"), label, *toFile, fileSize(size))
		fmt.Print(handover(b, "--from-file "+filepath.Base(*toFile)))
		return nil
	}
	coordinate, err := here.Coordinate()
	if err != nil {
		return hubError(err)
	}
	if b.Server == coordinate.ServerURL && b.Organization == coordinate.OrganizationID {
		return fmt.Errorf("the copy must come from a different hub")
	}
	return writeHub(here, b, label, *target, *dry, *yes, *fromFile == "", started)
}

// readHub gathers the named Components from a hub. With nothing named it returns
// every Space, unloaded, and false, for listing.
func readHub(src cubclient.Client, name, where string, components, variants []string) (copyBundle, bool, error) {
	there, err := src.Coordinate()
	if err != nil {
		return copyBundle{}, false, hubError(err)
	}
	b := copyBundle{Format: copyFormat, Source: name, Server: there.ServerURL, Organization: there.OrganizationID}
	// Named Components are read alone: an organization's hub may have
	// thousands of Spaces, and one it cannot read should not stop this.
	only := ""
	if where == "" && len(components) > 0 {
		found, err := readComponents(src)
		if err != nil {
			return b, false, err
		}
		var ids []string
		for _, c := range components {
			if found[c].ID != "" {
				ids = append(ids, found[c].ID)
			}
		}
		if len(ids) == len(components) {
			only = "ComponentID IN (" + quoted(ids) + ")"
		}
	}
	all, err := listSpaces(src, only)
	if err != nil {
		return b, false, err
	}
	if where == "" && len(components) == 0 {
		b.Spaces = all
		return b, false, nil
	}
	if where != "" {
		if b.Spaces, err = listSpaces(src, where); err != nil {
			return b, false, err
		}
		for _, s := range b.Spaces {
			if s.Component != "" {
				return b, false, fmt.Errorf("%s belongs to Component %s; copy it by naming the Component", s.Slug, s.Component)
			}
		}
	} else if b.Spaces, err = selectComponents(all, components, variants); err != nil {
		return b, false, err
	}
	for i := range b.Spaces {
		if err := loadSpace(src, &b.Spaces[i]); err != nil {
			return b, false, err
		}
	}
	found, err := readComponents(src)
	if err != nil {
		return b, false, err
	}
	seen := map[string]bool{}
	for _, s := range b.Spaces {
		if c, ok := found[s.Component]; ok && !seen[c.Slug] {
			seen[c.Slug] = true
			readGates(src, &c)
			b.Components = append(b.Components, c)
		}
	}
	return b, true, nil
}

// readGates reads which copies of a Component take a change only once
// approved: a stage of a workflow the Component allows that waits for
// something. Only a Component that takes changes only by change order has
// any; without that, a change reaches every copy with no workflow at all.
// When a workflow cannot be read, GatesRead stays false, so that the copy
// says what it could not carry rather than leaving a copy open unsaid.
func readGates(src cubclient.Client, c *copyComponent) {
	if !c.RequireWorkflow {
		c.GatesRead = true
		return
	}
	var gates []copyGate
	at := map[string]int{}
	for _, id := range c.allowed {
		wf, err := src.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", id)
		if err != nil {
			return
		}
		for _, stage := range list(wf, "Stages") {
			pre := list(stage, "Prerequisites")
			if len(pre) == 0 {
				continue
			}
			g := copyGate{Variant: str(stage, "Name"), Workflow: str(wf, "Slug")}
			for _, p := range pre {
				g.Checked = g.Checked || text(p) == "checked"
			}
			for _, p := range list(stage, "ReleasePrerequisites") {
				g.Release = g.Release || text(p) == "approval"
			}
			// A copy can wait under more than one workflow, such as its
			// approval and the review of proposed files; it is gated once.
			if i, ok := at[g.Variant]; ok {
				gates[i].Checked, gates[i].Release = gates[i].Checked || g.Checked, gates[i].Release || g.Release
				continue
			}
			at[g.Variant] = len(gates)
			gates = append(gates, g)
		}
	}
	c.Gates, c.GatesRead = gates, true
}

// gateCopy makes a copy just written here wait for an approval, as it did
// where it came from. It says why it could not, with the command that does
// it, or "".
func gateCopy(dst cubclient.Client, c copyComponent, space, source string) string {
	for _, g := range c.Gates {
		if c.Slug+"-"+g.Variant != space {
			continue
		}
		args := []string{c.Slug, "--variant", g.Variant}
		if g.Checked {
			args = append(args, "--after-check")
		}
		err := requireApproval(dst.Cub, args, approvalSetup{agentNamed: true, copied: true, releaseApproval: g.Release, hub: &dst})
		if err == nil {
			if wf, e := approvalWorkflow(dst, space); e != nil || wf == "" {
				err = fmt.Errorf("it does not wait for one after the approval rule was set up")
			}
		}
		if err != nil {
			return fmt.Sprintf("%s takes changes here with no approval, though it waits for one in %s: %v. To make it wait, as someone who may change the Component %s here:\n  %s",
				space, source, err, c.Slug, requireCommand(dst, c.Slug, g.Variant, g.Checked))
		}
	}
	return ""
}

// requireCommand is the command that makes a copy on a hub wait for an approval.
func requireCommand(dst cubclient.Client, component, variant string, checked bool) string {
	cmd := fmt.Sprintf("cub --context %s mini require-approval %s --variant %s", dst.Context, component, variant)
	if checked {
		cmd += " --after-check"
	}
	return cmd
}

// isGated says whether a copy of the Component waits for an approval where
// it came from.
func (c copyComponent) isGated(space string) bool {
	for _, g := range c.Gates {
		if c.Slug+"-"+g.Variant == space {
			return true
		}
	}
	return false
}

// writeHub puts a bundle into a hub. What is not there is created. A base that
// is already there, from the same source, takes the bundle as a later version by
// a three-way merge; Spaces made from a base are left to promotion.
func writeHub(dst cubclient.Client, b copyBundle, label, target string, dry, yes, fromHub bool, started time.Time) error {
	hereComponents, err := readComponents(dst)
	if err != nil {
		return err
	}
	sourceComponents := map[string]copyComponent{}
	there := cubclient.Coordinate{ServerURL: b.Server, OrganizationID: b.Organization}
	for _, c := range b.Components {
		sourceComponents[c.Slug] = c
		h, ok := hereComponents[c.Slug]
		if !ok || h.Annotations["CopySource"] == b.Source {
			continue
		}
		// The same hub, known here by another name: what it came from is told
		// by the hub's address and organization, and later versions are merged
		// under the name it was recorded with.
		if cameFrom(h.Annotations, there) {
			b.Source = h.Annotations["CopySource"]
			continue
		}
		// A Component of the same name that did not come from this source is
		// someone else's, and is not added to. Work copied up from here is
		// connected to its new parent first.
		return fmt.Errorf("a Component named %s is already here and did not come from %s; nothing was copied. If it was copied up to %s from here, make that its parent first: cub mini connect --to-context %s %s, or with --from-file FILE for a file written there", c.Slug, b.Source, b.Source, b.Source, c.Slug)
	}
	// Only the Spaces this copy writes are looked for, for the same reason.
	var slugs []string
	for _, s := range b.Spaces {
		slugs = append(slugs, s.Slug)
	}
	present := map[string]bool{}
	for i := 0; i < len(slugs); i += 50 {
		existing, err := rows(dst, "space", "list", "--where", "Slug IN ("+quoted(slugs[i:min(i+50, len(slugs))])+")")
		if err != nil {
			return err
		}
		for _, r := range existing {
			present[cubclient.String(object(r, "Space"), "Slug")] = true
		}
	}
	// A Space made from another is created after it, so that the link can be kept.
	byID := map[string]*copySpace{}
	for i := range b.Spaces {
		byID[b.Spaces[i].ID] = &b.Spaces[i]
	}
	var order []*copySpace
	placed := map[string]bool{}
	for len(order) < len(b.Spaces) {
		before := len(order)
		for i := range b.Spaces {
			s := &b.Spaces[i]
			if placed[s.ID] {
				continue
			}
			if up := byID[s.Upstream]; up == nil || placed[up.ID] {
				order, placed[s.ID] = append(order, s), true
			}
		}
		if len(order) == before {
			return fmt.Errorf("the Spaces to copy are made from each other in a circle")
		}
	}
	// One cluster takes one variant of a Component. Two would deliver the same
	// resources twice, so the choice is left to the person.
	per, most := map[string]int{}, 0
	for _, s := range order {
		if byID[s.Upstream] != nil && !present[s.Slug] {
			per[s.Component]++
			if per[s.Component] > most {
				most = per[s.Component]
			}
		}
	}
	switch {
	case target != "":
		if len(per) == 0 {
			return fmt.Errorf("--target delivers Spaces that are made from a base, and the copy has none that are new here")
		}
		for c, n := range per {
			if n > 1 {
				return fmt.Errorf("Component %s has %d variants in the copy; with --target, name the one for this cluster with --variant", c, n)
			}
		}
	}
	var deliver []string
	var spaces, units, protected, later, otherLinks, workflows int
	// What is left taking changes with no approval here, though it waits for
	// one where it came from: open says what the hub refused, which fails the
	// copy; unsure what the copy could not tell.
	var open, unsure []string
	var promote []string
	updated := map[string]bool{}
	made := map[string]bool{}
	// The Components this run made, and how many Spaces of each it wrote,
	// for what to take away when a Space fails part way.
	created, written := map[string]bool{}, map[string]int{}
	for _, s := range order {
		up := byID[s.Upstream]
		kind := "base"
		switch {
		case up != nil:
			kind = "made from " + up.Slug
		case s.Upstream != "":
			kind = "made from a Space that is not being copied; copied without that link"
		}
		if present[s.Slug] {
			switch {
			case up != nil && updated[up.ID]:
				fmt.Printf("%-34s already here; takes the later version by promotion\n", s.Slug)
				promote = append(promote, s.Slug)
			case up != nil || s.Upstream != "" || s.Component == "":
				fmt.Printf("%-34s already here; left alone\n", s.Slug)
				if c, ok := sourceComponents[s.Component]; ok && c.isGated(s.Slug) && !dry {
					if wf, err := approvalWorkflow(dst, s.Slug); err == nil && wf == "" {
						variant := strings.TrimPrefix(s.Slug, c.Slug+"-")
						unsure = append(unsure, fmt.Sprintf("%s was already here, and takes changes with no approval, though it waits for one in %s. To make it wait:\n  %s",
							s.Slug, b.Source, requireCommand(dst, c.Slug, variant, false)))
					}
				}
			default:
				n, err := mergeBase(dst, s, b.Source, dry)
				if err != nil {
					return fmt.Errorf("%s: %w", s.Slug, err)
				}
				if n == 0 {
					fmt.Printf("%-34s already here, and the same version\n", s.Slug)
				} else {
					updated[s.ID] = true
					later += n
				}
			}
			continue
		}
		n := 0
		for _, u := range s.Units {
			for _, p := range u.Protect {
				// The reason beside a kept value is protected with it; count the value.
				if !strings.Contains(p, "$comment$") {
					n++
				}
			}
		}
		spaces, units, protected, otherLinks = spaces+1, units+len(s.Units), protected+n, otherLinks+s.OtherLinks
		line := fmt.Sprintf("%-34s %s, %s", s.Slug, words.Count(len(s.Units), "Unit"), kind)
		if n > 0 {
			line += fmt.Sprintf(", %s", words.Count(n, "protected value"))
		}
		fmt.Println(line)
		if c, ok := sourceComponents[s.Component]; ok && !made[c.Slug] {
			made[c.Slug] = true
			if c.Workflows && !c.GatesRead {
				workflows++
			}
			if _, here := hereComponents[c.Slug]; !here && !dry {
				if err := writeComponent(dst, c, b.Source, there); err != nil {
					return fmt.Errorf("Component %s: %w", c.Slug, err)
				}
				created[c.Slug] = true
			}
		}
		if dry {
			if up != nil && target != "" {
				fmt.Printf("%-34s would be delivered to %s\n", "", target)
			}
			if c, ok := sourceComponents[s.Component]; ok && c.isGated(s.Slug) {
				fmt.Printf("%-34s would change only once approved, as in %s\n", "", b.Source)
			}
			continue
		}
		bind := ""
		if up != nil {
			bind = target
		}
		if err := writeSpace(dst, s, up, b.Source, bind); err != nil {
			// What this Space's copy made is taken away, so that the name is
			// free again: a Space left half-made would stop an adopt under
			// it. A Component made for it goes too when no Space of it was
			// copied before this one.
			left := removeMade(dst, s.Slug, created[s.Component] && written[s.Component] == 0, s.Component)
			if left != "" {
				return fmt.Errorf("%s: %w. %s; Spaces listed above this one were copied", s.Slug, err, left)
			}
			return fmt.Errorf("%s: %w. Nothing of it was left behind; Spaces listed above this one were copied", s.Slug, err)
		}
		written[s.Component]++
		// Before it is delivered or anything else is copied, a copy that
		// waits for an approval where it came from waits for one here.
		if c, ok := sourceComponents[s.Component]; ok && c.isGated(s.Slug) {
			if said := gateCopy(dst, c, s.Slug, b.Source); said != "" {
				open = append(open, said)
			}
		}
		if bind != "" {
			deliver = append(deliver, s.Slug)
		}
	}
	fmt.Println()
	verb, did := "Copied", ""
	if fromHub {
		did = "Nothing was written to what it was copied from."
	}
	if dry {
		verb, did = "Would copy", "Nothing has been changed."
	}
	switch {
	case spaces == 0 && later == 0:
		fmt.Println("Everything in the copy is already here, at the same version.")
	case spaces > 0:
		fmt.Printf("%s %s, %s, %s and %s from %s", verb, words.Count(len(made), "Component"), words.Count(spaces, "Space"), words.Count(units, "Unit"), words.Count(protected, "protected value"), label)
		if !dry {
			fmt.Printf(" in %s", time.Since(started).Round(time.Second))
		}
		fmt.Println(strings.TrimSpace(". " + did))
	}
	if later > 0 {
		if dry {
			fmt.Printf("%s would take a later version, merged with the changes made here. Nothing has been changed.\n", words.Count(later, "Unit"))
		} else {
			fmt.Printf("%s took a later version, merged with the changes made here.\n", words.Count(later, "Unit"))
		}
		if len(promote) > 0 && dry {
			fmt.Printf("Without --dry-run, the Spaces made from them are shown what they would take and keep: %s\n", strings.Join(promote, ", "))
		}
	}
	for _, space := range deliver {
		fmt.Println(deliverSpace(dst, space, target))
	}
	if !dry {
		// A later version is in the bases. What is running takes it by promotion,
		// shown first, so that it is one request and not two. A Space that was
		// shown a version earlier and has not taken it is offered it again.
		byBase := map[string][]string{}
		var bases []*copySpace
		for _, s := range order {
			if up := byID[s.Upstream]; up != nil && present[up.Slug] && present[s.Slug] {
				if len(byBase[up.Slug]) == 0 {
					bases = append(bases, up)
				}
				byBase[up.Slug] = append(byBase[up.Slug], s.Slug)
			}
		}
		// Installations made here from a copied base, which the copy did not
		// bring, take the later version the same way.
		for _, s := range order {
			if s.Upstream != "" || s.Component == "" || s.Slug != s.Component+"-base" || !present[s.Slug] || !updated[s.ID] {
				continue
			}
			_, here, err := componentSpaces(dst, s.Component)
			if err != nil {
				return err
			}
			for _, v := range here {
				if !slices.Contains(byBase[s.Slug], v.Slug) {
					if len(byBase[s.Slug]) == 0 {
						bases = append(bases, s)
					}
					byBase[s.Slug] = append(byBase[s.Slug], v.Slug)
				}
			}
		}
		for _, base := range bases {
			if err := takeLater(dst.Cub, byBase[base.Slug], "Take the later version from "+b.Source, yes, updated[base.ID]); err != nil {
				return err
			}
		}
	}
	if len(made) > 0 && !dry {
		var names []string
		for c := range made {
			names = append(names, c)
		}
		sort.Strings(names)
		fmt.Printf("From now on, changes to it are made in this hub. It comes out again as plain files, with a list of what was changed here and why:\n  cub mini copy %s --to-dir DIRECTORY\n", strings.Join(names, " "))
	}
	if spaces > 0 && !dry && (fromHub || otherLinks > 0 || workflows > 0) {
		fmt.Printf("Not copied: history (each Unit keeps only its last reason), delivery targets, views and filters")
		if otherLinks > 0 {
			fmt.Printf(", %s to Units outside their own Space", words.Count(otherLinks, "link"))
		}
		if workflows > 0 {
			fmt.Printf(", and the change workflows %s name", words.Count(workflows, "Component"))
		}
		fmt.Println(".")
		// The same, in the words a person asked to move an app uses.
		fmt.Println("So the copy has each value and its last reason, not the record of how it changed, and nothing delivers it from there yet: set up its delivery there again.")
	}
	if !dry {
		for _, app := range adoptedApps(b) {
			if made[app] {
				fmt.Printf("To make an app of your own from it, with its setup and reasons: cub mini adopt FOLDER --pattern %s\n", app)
			}
		}
	}
	for _, c := range b.Components {
		switch {
		case !made[c.Slug]:
		case c.GatesRead && c.RequireWorkflow && len(c.Gates) == 0 && created[c.Slug]:
			// It takes changes only by change order there, though no copy
			// waits for an approval; so it does here.
			if err := requireWorkflow(dst, c.Slug, nil); err != nil {
				fmt.Printf("%s takes changes only by change order in %s, and here takes them without one: %v\n", c.Slug, b.Source, err)
			}
		case !c.GatesRead && (c.Workflows || c.RequireWorkflow):
			// A copy file from before copies carried their approvals, or a hub
			// whose workflows could not be read: each copy made from the base
			// may have waited for one there.
			for _, s := range order {
				if s.Component != c.Slug || s.Upstream == "" || present[s.Slug] {
					continue
				}
				variant := strings.TrimPrefix(s.Slug, c.Slug+"-")
				unsure = append(unsure, fmt.Sprintf("%s takes changes here with no approval. %s named change workflows in %s, and this copy does not say whether %s waited for an approval there. To make it wait:\n  %s",
					s.Slug, c.Slug, b.Source, s.Slug, requireCommand(dst, c.Slug, variant, false)))
			}
		}
	}
	for _, u := range unsure {
		if dry {
			u = strings.Replace(u, " takes changes here ", " would take changes here ", 1)
		}
		fmt.Println("\nWarning: " + u)
	}
	if len(open) > 0 {
		return fmt.Errorf("%s", strings.Join(open, "\n"))
	}
	return nil
}

// adoptedApps names the Components in a bundle that cub mini adopt made,
// which another app can be made from: each has a base Space holding the
// Unit app.
func adoptedApps(b copyBundle) []string {
	var apps []string
	for _, s := range b.Spaces {
		if s.Component == "" || s.Slug != s.Component+"-base" {
			continue
		}
		for _, u := range s.Units {
			if u.Slug == "app" {
				apps = append(apps, s.Component)
				break
			}
		}
	}
	sort.Strings(apps)
	return apps
}

// handover is what the person who shares a copy hands over with it: how to
// take it in, and, for an app, how to make an app of one's own from it.
func handover(b copyBundle, from string) string {
	apps := adoptedApps(b)
	if len(apps) != 1 {
		return fmt.Sprintf("To take it into another hub:\n  cub mini copy %s\n", from)
	}
	return fmt.Sprintf("To take it into another hub, and make an app of your own from it there, with its setup and reasons:\n  cub mini copy %s --name NAME\n  cub mini adopt FOLDER --pattern NAME\n", from)
}

// renameApp makes the one app a bundle holds under another name: its
// Component, and each of its Spaces, which carry the Component's name as
// their prefix. What links them, the IDs, is left as it is.
func renameApp(b *copyBundle, name string) error {
	if len(b.Components) != 1 {
		return fmt.Errorf("--name names one app, and the copy holds %s; name the one to copy", words.Count(len(b.Components), "Component"))
	}
	old := b.Components[0].Slug
	if old == name {
		return nil
	}
	for i := range b.Spaces {
		s := &b.Spaces[i]
		if s.Component != old {
			continue
		}
		if rest, ok := strings.CutPrefix(s.Slug, old+"-"); ok {
			s.Slug = name + "-" + rest
		} else if s.Slug == old {
			s.Slug = name
		}
		s.Component = name
	}
	c := &b.Components[0]
	if c.DisplayName == old {
		c.DisplayName = name
	}
	c.Slug = name
	return nil
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// mergeBase brings a later version of a base's Units in from the same source.
// cub merges it against the version that last came from that source, so changes
// made here since are kept. It returns how many Units change.
func mergeBase(dst cubclient.Client, s *copySpace, source string, dry bool) (int, error) {
	dir, err := os.MkdirTemp("", "cub-mini-copy-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	listed, err := rows(dst, "unit", "list", "--space", s.Slug)
	if err != nil {
		return 0, err
	}
	have := map[string]bool{}
	for _, r := range listed {
		have[cubclient.String(object(r, "Unit"), "Slug")] = true
	}
	changed := 0
	for _, u := range s.Units {
		p := filepath.Join(dir, u.Slug+".yaml")
		if err := os.WriteFile(p, u.Data, 0o600); err != nil {
			return changed, err
		}
		reason := fmt.Sprintf("Later version from %s: %s/%s at revision %d", source, s.Slug, u.Slug, u.Revision)
		if u.Reason != "" {
			reason += ". Last change there: " + u.Reason
		}
		if len(reason) > 240 {
			reason = reason[:240]
		}
		if !have[u.Slug] {
			changed++
			fmt.Printf("%-34s %s: new in this version\n", s.Slug, u.Slug)
			if !dry {
				args := []string{"unit", "create", "--space", s.Slug, u.Slug, p, "--merge-external-source", source, "--change-desc", reason}
				if u.Toolchain != "" {
					args = append(args, "--toolchain", u.Toolchain)
				}
				if _, err := dst.Run(args...); err != nil {
					return changed, hubError(err)
				}
			}
			continue
		}
		update := []string{"unit", "update", u.Slug, p, "--space", s.Slug, "--merge-external-source", source, "--change-desc", reason}
		out, err := dst.Run(append(update, "--dry-run", "-o", "mutations")...)
		if err != nil {
			return changed, hubError(err)
		}
		var lines []string
		for _, l := range strings.Split(ansi.ReplaceAllString(string(out), ""), "\n") {
			if t := strings.TrimRight(l, " "); t != "" && !strings.HasPrefix(t, "Changes to unit") && !strings.HasPrefix(t, "Dry run") {
				lines = append(lines, "    "+t)
			}
		}
		if len(lines) == 0 || !strings.Contains(strings.Join(lines, "\n"), "Resource:") {
			continue
		}
		changed++
		fmt.Printf("%-34s %s takes a later version:\n%s\n", s.Slug, u.Slug, strings.Join(lines, "\n"))
		if !dry {
			if _, err := dst.Run(update...); err != nil {
				return changed, hubError(err)
			}
		}
	}
	return changed, nil
}

// writeCopyFile writes a bundle as a gzipped tar: copy.json, and each Unit's
// configuration as a plain file under units/SPACE/, readable without cub.
func writeCopyFile(path string, b copyBundle) (int64, error) {
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	add := func(name string, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	b.Format = copyFormat
	for i := range b.Spaces {
		for j := range b.Spaces[i].Units {
			u := &b.Spaces[i].Units[j]
			u.File = "units/" + b.Spaces[i].Slug + "/" + u.Slug + ".yaml"
			if err := add(u.File, u.Data); err != nil {
				return 0, err
			}
		}
	}
	manifest, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := add("copy.json", manifest); err != nil {
		return 0, err
	}
	historyDoc, err := marshalCopyHistory(b)
	if err != nil {
		return 0, err
	}
	if err := add(copyHistoryFileName, historyDoc); err != nil {
		return 0, err
	}
	if err := tw.Close(); err != nil {
		return 0, err
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func readCopyFile(path string) (copyBundle, error) {
	var b copyBundle
	f, err := os.Open(path)
	if err != nil {
		return b, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return b, fmt.Errorf("%s is not a file written by cub mini copy --to-file: %w", path, err)
	}
	files := map[string][]byte{}
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return b, fmt.Errorf("%s: %w", path, err)
		}
		// Names are looked up, never used as paths, so nothing is written from them.
		data, err := io.ReadAll(io.LimitReader(tr, 256<<20))
		if err != nil {
			return b, fmt.Errorf("%s: %w", path, err)
		}
		files[h.Name] = data
	}
	if err := json.Unmarshal(files["copy.json"], &b); err != nil || b.Format != copyFormat {
		return b, fmt.Errorf("%s is not a file written by cub mini copy --to-file", path)
	}
	for i := range b.Spaces {
		for j := range b.Spaces[i].Units {
			u := &b.Spaces[i].Units[j]
			data, ok := files[u.File]
			if !ok {
				return b, fmt.Errorf("%s names %s and does not contain it", path, u.File)
			}
			u.Data = data
		}
	}
	if historyData, ok := files[copyHistoryFileName]; ok && len(bytes.TrimSpace(historyData)) > 0 {
		if err := applyCopyHistory(&b, historyData); err != nil {
			return b, fmt.Errorf("%s: %w", path, err)
		}
	}
	return b, nil
}

// selectComponents gives the Spaces of the named Components. With variants, only
// those and the Spaces each was made from, since the link and later promotion
// need them.
func selectComponents(all []copySpace, components, variants []string) ([]copySpace, error) {
	byID := map[string]copySpace{}
	known := map[string]bool{}
	for _, s := range all {
		byID[s.ID] = s
		known[s.Component] = true
	}
	keep := map[string]bool{}
	for _, c := range components {
		if !known[c] || c == "" {
			return nil, fmt.Errorf("there is no Component named %q there; run the command with no Component to list them", c)
		}
		found := map[string]bool{}
		for _, s := range all {
			if s.Component != c {
				continue
			}
			if len(variants) == 0 {
				keep[s.ID] = true
				continue
			}
			for _, v := range variants {
				if s.Labels["Variant"] == v {
					found[v] = true
					for at, ok := s, true; ok && !keep[at.ID]; at, ok = byID[at.Upstream] {
						keep[at.ID] = true
					}
				}
			}
		}
		for _, v := range variants {
			if !found[v] {
				return nil, fmt.Errorf("Component %s has no variant %q", c, v)
			}
		}
	}
	var out []copySpace
	for _, s := range all {
		if keep[s.ID] {
			out = append(out, s)
		}
	}
	return out, nil
}

func printComponents(all []copySpace, from string) {
	by := map[string][]string{}
	loose := 0
	for _, s := range all {
		if s.Component == "" {
			loose++
			continue
		}
		v := s.Labels["Variant"]
		if v == "" {
			v = s.Slug
		}
		if stage := s.Labels["Stage"]; stage != "" {
			v += " (" + stage + ")"
		}
		by[s.Component] = append(by[s.Component], v)
	}
	var names []string
	for c := range by {
		names = append(names, c)
	}
	sort.Strings(names)
	fmt.Printf("Components in %s, and their variants:\n", from)
	for _, c := range names {
		sort.Strings(by[c])
		fmt.Printf("  %-32s %s\n", c, strings.Join(by[c], ", "))
	}
	if loose > 0 {
		fmt.Printf("%s %s to no Component; %s copied with --where-space.\n", words.Count(loose, "Space"), words.Agree(loose, "belongs", "belong"), words.Agree(loose, "it is", "those are"))
	}
	fmt.Printf("\nNothing has been copied. Name the Components to copy:\n  cub mini copy --from-context %s COMPONENT [COMPONENT...] --dry-run\n", from)
}

func strings2(o map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range o {
		out[k], _ = v.(string)
	}
	return out
}

func readComponents(c cubclient.Client) (map[string]copyComponent, error) {
	found, err := rows(c, "component", "list")
	if err != nil {
		return nil, err
	}
	out := map[string]copyComponent{}
	for _, r := range found {
		o := object(r, "Component")
		cc := copyComponent{Slug: cubclient.String(o, "Slug"), DisplayName: cubclient.String(o, "DisplayName"), Labels: strings2(object(o, "Labels")), Annotations: strings2(object(o, "Annotations")), ID: cubclient.String(o, "ComponentID"),
			RequireWorkflow: requiredOn(c, o)}
		for _, v := range list(o, "AllowedChangeWorkflowIDs") {
			if id := text(v); id != "" {
				cc.allowed = append(cc.allowed, id)
			}
		}
		for k, v := range o {
			if strings.Contains(k, "ChangeWorkflow") && cubclient.HasConflicts(v) && v != false {
				cc.Workflows = true
			}
		}
		out[cc.Slug] = cc
	}
	return out, nil
}

// writeComponent creates the Component with its name, labels and annotations,
// and records in its annotations which hub it came from.
func writeComponent(dst cubclient.Client, c copyComponent, source string, there cubclient.Coordinate) error {
	args := []string{"component", "create", c.Slug}
	if c.DisplayName != "" && c.DisplayName != c.Slug {
		args = append(args, "--display-name", c.DisplayName)
	}
	pairs := func(flag string, m map[string]string) {
		var keys []string
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			// cub splits these flags on commas, so a value with one cannot be passed.
			if !strings.Contains(m[k], ",") {
				args = append(args, flag, k+"="+m[k])
			}
		}
	}
	pairs("--label", c.Labels)
	annotations := map[string]string{}
	for k, v := range c.Annotations {
		annotations[k] = v
	}
	annotations["CopySource"], annotations["CopySourceServer"], annotations["CopySourceOrganization"] = source, there.ServerURL, there.OrganizationID
	pairs("--annotation", annotations)
	_, err := dst.Run(args...)
	return hubError(err)
}

// removeMade deletes a Space a copy made and could not finish, and, when
// asked, the Component made for it. It says what could not be removed, or
// nothing.
func removeMade(dst cubclient.Client, space string, andComponent bool, component string) string {
	var left []string
	if _, err := dst.Run("space", "delete", "--recursive", "--detach", space); err != nil {
		left = append(left, "the Space "+space)
	}
	if andComponent && len(left) == 0 {
		if _, err := dst.Run("component", "delete", component); err != nil {
			left = append(left, "the Component "+component)
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "Left behind, to delete by hand: " + strings.Join(left, " and ")
}

// quoted is names for a where expression's IN list.
func quoted(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "'" + strings.ReplaceAll(n, "'", "''") + "'"
	}
	return strings.Join(q, ", ")
}

func rows(c cubclient.Client, args ...string) ([]map[string]any, error) {
	b, err := c.Run(append(args, "-o", "json")...)
	if err != nil {
		return nil, hubError(err)
	}
	var out []map[string]any
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("decode cub %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func object(row map[string]any, key string) map[string]any {
	v, _ := row[key].(map[string]any)
	return v
}

func listSpaces(src cubclient.Client, where string) ([]copySpace, error) {
	list := []string{"space", "list"}
	if where != "" {
		list = append(list, "--where", where)
	}
	found, err := rows(src, list...)
	if err != nil {
		return nil, err
	}
	var out []copySpace
	for _, r := range found {
		sp := object(r, "Space")
		out = append(out, copySpace{Slug: cubclient.String(sp, "Slug"), ID: cubclient.String(sp, "SpaceID"), Labels: strings2(object(sp, "Labels")),
			Component: cubclient.String(object(r, "Component"), "Slug"), Upstream: cubclient.String(object(sp, "Annotations"), "UpstreamSpaceID")})
	}
	return out, nil
}

// loadSpace reads a Space's Units, their protected values and its links.
func loadSpace(src cubclient.Client, s *copySpace) error {
	if err := loadRules(src, s); err != nil {
		return err
	}
	listed, err := rows(src, "unit", "list", "--space", s.Slug)
	if err != nil {
		return err
	}
	ids := map[string]string{}
	for _, ur := range listed {
		u := object(ur, "Unit")
		cu := copyUnit{Slug: cubclient.String(u, "Slug"), ID: cubclient.String(u, "UnitID"), Toolchain: cubclient.String(u, "ToolchainType"), Reason: cubclient.String(u, "LastChangeDescription"), Revision: cubclient.Number(u, "HeadRevisionNum"),
			Labels: strings2(object(u, "Labels")), Annotations: strings2(object(u, "Annotations"))}
		ids[cu.ID] = cu.Slug
		if cu.Data, err = src.Run("unit", "data", cu.Slug, "--space", s.Slug); err != nil {
			return hubError(err)
		}
		entries, _, err := unitProtectedEntries(src, s.ID, s.Slug, cu.ID, cu.Slug, u)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Path == "" {
				cu.Protect = append(cu.Protect, e.ResourceType+":"+e.ResourceName)
			} else {
				cu.Protect = append(cu.Protect, e.ResourceType+":"+e.ResourceName+":"+e.Path)
			}
		}
		sort.Strings(cu.Protect)
		s.Units = append(s.Units, cu)
	}
	loadSpaceHistory(src, s)
	links, err := rows(src, "link", "list", "--space", s.Slug)
	if err != nil {
		return err
	}
	for _, lr := range links {
		l := object(lr, "Link")
		kind := cubclient.String(l, "UpdateType")
		if kind == "UpgradeUnit" {
			continue // the link to the Space this one was made from; "cub variant create" makes it again
		}
		to := ids[cubclient.String(l, "ToUnitID")]
		if cubclient.String(l, "ToSpaceID") != s.ID || to == "" {
			s.OtherLinks++
			continue
		}
		s.Links = append(s.Links, copyLink{Slug: cubclient.String(l, "Slug"), From: ids[cubclient.String(l, "FromUnitID")], To: to, Type: kind, Def: linkDefinition(l)})
	}
	return nil
}

func writeSpace(dst cubclient.Client, s, up *copySpace, source, target string) error {
	dir, err := os.MkdirTemp("", "cub-mini-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := func(u copyUnit) (string, error) {
		p := filepath.Join(dir, u.Slug+".yaml")
		return p, os.WriteFile(p, u.Data, 0o600)
	}
	reason := func(u copyUnit) string {
		text := fmt.Sprintf("Copied from %s: %s/%s at revision %d", source, s.Slug, u.Slug, u.Revision)
		if u.Reason != "" {
			text += ". Last change there: " + u.Reason
		}
		if len(text) > 240 {
			text = text[:240]
		}
		return text
	}
	run := func(args ...string) error {
		_, err := dst.Run(args...)
		return hubError(err)
	}
	labels := labelFlags(s, up)
	cloned := map[string][]byte{}
	clonedLabels, clonedAnnotations := map[string]map[string]string{}, map[string]map[string]string{}
	if up == nil {
		create := []string{"space", "create", s.Slug}
		if s.Component != "" {
			create = append(create, "--component", s.Component)
		}
		if err := run(append(create, labels...)...); err != nil {
			return err
		}
		// Before the Units, so that a copied value outside the rules is flagged.
		if err := writeRules(dst, s); err != nil {
			return err
		}
	} else {
		variant := s.Labels["Variant"]
		if variant == "" {
			variant = s.Slug
		}
		create := []string{"variant", "create", variant, up.Slug, "--space-pattern", "template:" + s.Slug,
			"--change-desc", fmt.Sprintf("Copied from %s: %s, made from %s", source, s.Slug, up.Slug)}
		if target != "" {
			create = append(create, "--target", target)
		} else {
			create = append(create, "--no-argo-app")
		}
		if err := run(append(create, labels...)...); err != nil {
			return err
		}
		if err := writeRules(dst, s); err != nil {
			return err
		}
		made, err := rows(dst, "unit", "list", "--space", s.Slug)
		if err != nil {
			return err
		}
		for _, r := range made {
			u := object(r, "Unit")
			slug := cubclient.String(u, "Slug")
			if cloned[slug], err = dst.Run("unit", "data", slug, "--space", s.Slug); err != nil {
				return hubError(err)
			}
			clonedLabels[slug], clonedAnnotations[slug] = strings2(object(u, "Labels")), strings2(object(u, "Annotations"))
		}
	}
	for _, u := range s.Units {
		p, err := file(u)
		if err != nil {
			return err
		}
		// What a Unit made by "cub variant create" already has is not passed again.
		wantAnnotations := unitAnnotations(u)
		var meta []string
		for _, kind := range []struct {
			flag      string
			want, has map[string]string
		}{{"--label", u.Labels, clonedLabels[u.Slug]}, {"--annotation", wantAnnotations, clonedAnnotations[u.Slug]}} {
			var keys []string
			for k := range kind.want {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				// cub splits these flags on commas, so a value with one cannot be passed.
				if v := kind.want[k]; kind.has[k] != v && !strings.Contains(v, ",") {
					meta = append(meta, kind.flag, k+"="+v)
				}
			}
		}
		// A Unit "cub variant create" made has the explanations of the Unit
		// it was made from, in however many parts; this one's own, or none,
		// are what it keeps.
		var stale []string
		for k, v := range clonedAnnotations[u.Slug] {
			if (isExplainsPart(k) || isCopyHistoryAnnotation(k)) && v != "" && wantAnnotations[k] == "" {
				stale = append(stale, k)
			}
		}
		sort.Strings(stale)
		for _, k := range stale {
			meta = append(meta, "--annotation", k+"=")
		}
		create := append([]string{"unit", "create", "--space", s.Slug, u.Slug, p, "--change-desc", reason(u)}, meta...)
		if u.Toolchain != "" {
			create = append(create, "--toolchain", u.Toolchain)
		}
		switch had, ok := cloned[u.Slug]; {
		case up == nil:
			// Named as coming from the source, so that a later version can be merged.
			err = run(append(create, "--merge-external-source", source)...)
		case !ok:
			err = run(create...)
		case !bytes.Equal(bytes.TrimSpace(had), bytes.TrimSpace(u.Data)):
			err = run(append([]string{"unit", "update", "--space", s.Slug, u.Slug, p, "--change-desc", reason(u)}, meta...)...)
		case len(meta) > 0:
			err = run(append([]string{"unit", "update", "--space", s.Slug, u.Slug}, meta...)...)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", u.Slug, err)
		}
		if len(u.History) > 0 {
			replayUnitHistory(dst, s.Slug, u.Slug, u.History, dir)
		}
		if len(u.Protect) > 0 {
			protect := []string{"unit", "set-protection", u.Slug, "--space", s.Slug}
			for _, path := range u.Protect {
				protect = append(protect, "--protect", path)
			}
			if err := run(protect...); err != nil {
				return fmt.Errorf("%s: protecting its values: %w", u.Slug, err)
			}
		}
	}
	if up == nil {
		for _, l := range s.Links {
			create := []string{"link", "create", "--space", s.Slug, l.Slug, l.From, l.To, "--update-type", l.Type}
			if def := linkDefinition(l.Def); len(def) > 0 {
				p := filepath.Join(dir, "link-"+l.Slug+".json")
				b, err := json.Marshal(def)
				if err != nil {
					return err
				}
				if err := os.WriteFile(p, b, 0o600); err != nil {
					return err
				}
				create = append(create, "--filename", p)
				if auto, _ := l.Def["AutoUpdate"].(bool); auto {
					create = append(create, "--auto-update")
				}
			}
			if err := run(create...); err != nil {
				return fmt.Errorf("link %s: %w", l.Slug, err)
			}
		}
	}
	return nil
}

// labelFlags gives the flags that put a Space's labels on its copy. The
// well-known labels have flags of their own, and cub refuses them as plain
// labels. A Space made from another starts with that Space's labels.
func labelFlags(s, up *copySpace) []string {
	known := map[string]string{"Variant": "--variant", "Stage": "--stage", "Environment": "--environment", "Region": "--region", "Layer": "--layer", "Owner": "--owner"}
	plain := "--label"
	if up != nil {
		plain = "--space-label"
	}
	var labels, keys []string
	for k := range s.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := s.Labels[k]
		switch flag, ok := known[k]; {
		case up != nil && (k == "Variant" || up.Labels[k] == v):
		case ok && !(up != nil && k == "Owner"):
			labels = append(labels, flag, v)
		default:
			labels = append(labels, plain, k+"="+v)
		}
	}
	return labels
}

// deliverSpace publishes a Space's Release and says, in one line, what the
// cluster made of it. It waits for the hub to be told the Release was synced,
// not for it to be healthy, since some things stay "progressing" on a small
// cluster for reasons that are not a fault.
func deliverSpace(c cubclient.Client, space, target string) string {
	a := App{Cub: c.Cub, Config: c.Config, Context: c.Context}
	rel, err := a.Publish(Review{}, space)
	if err != nil {
		return fmt.Sprintf("%s was not delivered: %v", space, err)
	}
	deadline := time.Now().Add(90 * time.Second)
	last := ""
	for {
		if o, err := c.Object("Release", "release", "get", fmt.Sprint(rel.ReleaseNum), "--space", space); err == nil {
			live, _ := o["LiveStatus"].(map[string]any)
			sync, _ := live["Sync"].(string)
			health, _ := live["Health"].(string)
			who, _ := live["Reporter"].(string)
			if sync != "" {
				last = sync + "/" + health + ", reported by " + who
			}
			if sync == "Synced" && health != "Missing" {
				return fmt.Sprintf("%s: release %d delivered to %s (%s)", space, rel.ReleaseNum, target, last)
			}
		}
		if time.Now().After(deadline) {
			if last == "" {
				return fmt.Sprintf("%s: release %d published for %s. Nothing has told this hub whether it arrived.", space, rel.ReleaseNum, target)
			}
			return fmt.Sprintf("%s: release %d published for %s, not yet synced after 90 seconds (%s)", space, rel.ReleaseNum, target, last)
		}
		time.Sleep(2 * time.Second)
	}
}

// onlyTarget lists the hub's cluster targets, as <space>/<target>.
func onlyTarget(c cubclient.Client) ([]string, error) {
	listed, err := rows(c, "target", "list", "--space", "*")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range listed {
		t, space := object(r, "Target"), cubclient.String(object(r, "Space"), "Slug")
		if slug := cubclient.String(t, "Slug"); slug != "" && space != "" {
			out = append(out, space+"/"+slug)
		}
	}
	sort.Strings(out)
	return out, nil
}

// confirm asks a yes-or-no question when there is a person at a terminal to
// answer it, and takes no answer as no.
func confirm(question string) bool {
	if !terminal.Stdin() {
		return false
	}
	fmt.Print(question + " [y/N] ")
	var answer string
	if _, err := fmt.Scanln(&answer); err != nil {
		fmt.Println()
	}
	a := strings.ToLower(strings.TrimSpace(answer))
	return a == "y" || a == "yes"
}

// takeAnswer asks the person at a terminal whether to take a later version
// onto what is running; with nobody there, it says the command that takes it.
func takeAnswer(again string) bool {
	if !terminal.Stdin() {
		fmt.Printf("\nNothing running has changed. To take this:\n  %s\n", again)
		return false
	}
	fmt.Print("\nTake this onto what is running? [y/N] ")
	var answer string
	if _, err := fmt.Scanln(&answer); err != nil {
		fmt.Println()
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		fmt.Printf("Nothing running has changed. To take it later:\n  %s\n", again)
		return false
	}
	return true
}

// takeLater shows what the Spaces made from one base would take and keep, and,
// once the person agrees, promotes and publishes them. It is what
// "cub mini promote" does, asked for by the copy that brought the version in.
// The version went into the base as a whole, under no change order, so none
// is named: the newest open order in the base is not it, and can be one
// headed for a gated copy and waiting for the person, under which a
// promotion to any other copy is refused. Where the Component takes changes
// only by change order, cub mini promote makes one of its own for the copy.
func takeLater(cub string, spaces []string, reason string, yes, say bool) error {
	a, err := FromSpaces(cub, spaces)
	if err != nil {
		return err
	}
	if requiresOrders(a.hub(), a.Base) {
		fmt.Printf("\n%s %s changes only by change order. Nothing running has changed. To take the later version:\n", strings.Join(spaces, ", "), words.Agree(len(spaces), "takes", "take"))
		for _, s := range spaces {
			fmt.Printf("  cub mini promote %s\n", s)
		}
		return nil
	}
	r, err := a.reviewWith(nil)
	if err != nil {
		return err
	}
	again := "cub mini promote " + strings.Join(spaces, " ")
	if !r.Pending() {
		if say {
			fmt.Printf("\n%s: nothing to take.\n", strings.Join(spaces, ", "))
		}
		return nil
	}
	fmt.Println()
	for _, st := range r.Stages {
		fmt.Printf("%s\n", st.Space)
		printStage(st)
	}
	if r.Losing() {
		// --yes says to take the later version, not to drop what is kept.
		return fmt.Errorf("nothing running has changed: the later version takes out what holds values kept here, marked \"you lose\" above. To take it anyway, losing them:\n  %s --drop-kept", again)
	}
	if !yes && !takeAnswer(again) {
		return nil
	}
	results, err := a.RollOut(r, r.Hash(), reason, func(string) {})
	printResults(r, results, err == nil, false)
	return err
}

// fileSize says how big a copy file is; most are a few KB, and some under one.
func fileSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%d KB", n/1024)
}
