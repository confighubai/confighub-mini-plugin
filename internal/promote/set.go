package promote

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// Set is "cub mini set". It is "cub function set" with the rest of the request
// filled in: it finds the Space of the Component that is in use, marks what it
// writes as protected so that a later version does not overwrite it, records
// the reason, and publishes when the Space runs on a cluster.
//
// The words after the Component are cub's own: a function name, with or without
// its "set-" prefix, and its arguments. For a settings file, KEY=VALUE is a
// short form of "set-string-path '*' KEY VALUE".
//
// A copy behind an approval workflow is never written: whoever's sign-in runs
// it, the change is proposed, and the copy changes only once a person approves
// it. A change to the base that such a copy follows is proposed for it too.
func Set(cub string, args []string) error { return set(cub, args, true) }

// SandboxProposalChange is one non-secret setting delta captured during a
// sandbox run, carrying the baseline value (Old / HadOld) needed for three-way
// comparison before replaying into a Hub.
type SandboxProposalChange struct {
	Key    string
	Old    string
	HadOld bool
	New    string
}

// SandboxConflict describes one overlapping setting where the Hub moved away
// from the sandbox's baseline value.
type SandboxConflict struct {
	Key      string
	Old      string
	Current  string
	Proposed string
}

// SandboxConflictError is returned when replaying a sandbox handoff would
// overwrite newer Hub state. Zero writes are issued when this error is returned.
type SandboxConflictError struct {
	Space        string
	Unit         string
	HeadRevision int
	Conflicts    []SandboxConflict
}

func (e *SandboxConflictError) Error() string {
	var parts []string
	for _, c := range e.Conflicts {
		oldVal := c.Old
		if oldVal == "" {
			oldVal = "(unset)"
		}
		curVal := c.Current
		if curVal == "" {
			curVal = "(unset)"
		}
		parts = append(parts, fmt.Sprintf("%s (old=%q, current=%q, proposed=%q)", c.Key, oldVal, curVal, c.Proposed))
	}
	return fmt.Sprintf("stale sandbox replay conflict in %s/%s: %s", e.Space, e.Unit, strings.Join(parts, "; "))
}

// ProposeSandboxHandoff proposes captured non-secret KEY=VALUE changes from a
// sandbox run into component's base space and carries them via --fleet so
// staging updates and approval-gated production receives a waiting ChangeOrder.
func ProposeSandboxHandoff(cub, component, envName, reason string, pairs []string) (string, error) {
	if cub == "" || component == "" || len(pairs) == 0 {
		return "", fmt.Errorf("missing cub, component, or settings pairs")
	}
	why := strings.TrimSpace(reason)
	if why == "" {
		why = fmt.Sprintf("Captured from %s sandbox", envName)
	}
	args := make([]string, 0, len(pairs)+6)
	args = append(args, component)
	args = append(args, pairs...)
	args = append(args, "--variant", "base", "--fleet", "--change-desc", why)
	prevQuiet := quietSet
	quietSet = true
	defer func() { quietSet = prevQuiet }()
	if err := set(cub, args, true); err != nil {
		return "", err
	}
	return fmt.Sprintf("proposed into %s-base (staging updated, prod waiting)", component), nil
}

// ProposeSandboxHandoffSafe performs a three-way comparison against the Hub's
// current base unit state (plus any knownCurrent values just written in the
// same replay batch) and checks HeadRevisionNum before proposing changes:
//   - Keys whose current Hub value already equals Proposed are skipped (idempotent retry).
//   - Keys whose current Hub value differs from Old (and Proposed) return
//     *SandboxConflictError showing old, current, and proposed values with zero writes.
//   - Independent keys whose current Hub value still matches Old are proposed
//     cleanly, preserving unrelated edits on other keys.
func ProposeSandboxHandoffSafe(cub, component, unitSlug, envName, reason string, changes []SandboxProposalChange, knownCurrent map[string]string) (string, map[string]string, error) {
	if cub == "" || component == "" || len(changes) == 0 {
		return "", nil, fmt.Errorf("missing cub, component, or settings changes")
	}
	if strings.TrimSpace(unitSlug) == "" {
		unitSlug = "app"
	}
	baseSpace := component + "-base"
	c := cubclient.Client{
		Cub:     cub,
		Config:  os.Getenv("CUB_CONFIG"),
		Context: os.Getenv("CUB_CONTEXT"),
	}
	u, err := c.Object("Unit", "unit", "get", "--space", baseSpace, unitSlug)
	if err != nil {
		return "", nil, fmt.Errorf("%s/%s could not be read before replay: %v", baseSpace, unitSlug, hubError(err))
	}
	headRev := cubclient.Number(u, "HeadRevisionNum")
	toolchain := cubclient.String(u, "ToolchainType")
	data, err := c.Run("unit", "data", unitSlug, "--space", baseSpace)
	if err != nil {
		return "", nil, fmt.Errorf("%s/%s data could not be read before replay: %v", baseSpace, unitSlug, hubError(err))
	}
	var current map[string]string
	if strings.HasPrefix(toolchain, "AppConfig/") {
		current = settingsValues(toolchain, unitSlug, data)
	} else {
		current = map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if k, v, ok := strings.Cut(trimmed, "="); ok {
				k = strings.TrimSpace(k)
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				if k != "" {
					current[k] = v
				}
			}
		}
	}
	if current == nil {
		current = map[string]string{}
	}
	for k, v := range knownCurrent {
		current[k] = v
	}

	var conflicts []SandboxConflict
	var pairs []string
	applied := map[string]string{}
	for _, ch := range changes {
		if ch.Key == "" || ch.New == "" {
			continue
		}
		cur, exists := current[ch.Key]
		if exists && cur == ch.New {
			// Idempotent retry: the Hub already holds this exact value.
			applied[ch.Key] = ch.New
			continue
		}
		hasBase := ch.HadOld || ch.Old != ""
		if hasBase {
			if !exists || cur != ch.Old {
				conflicts = append(conflicts, SandboxConflict{
					Key:      ch.Key,
					Old:      ch.Old,
					Current:  cur,
					Proposed: ch.New,
				})
				continue
			}
		} else if exists {
			conflicts = append(conflicts, SandboxConflict{
				Key:      ch.Key,
				Old:      "",
				Current:  cur,
				Proposed: ch.New,
			})
			continue
		}
		pairs = append(pairs, ch.Key+"="+ch.New)
		applied[ch.Key] = ch.New
	}
	if len(conflicts) > 0 {
		return "", nil, &SandboxConflictError{
			Space:        baseSpace,
			Unit:         unitSlug,
			HeadRevision: headRev,
			Conflicts:    conflicts,
		}
	}
	if len(pairs) == 0 {
		if headRev > 0 {
			return fmt.Sprintf("already applied in %s (idempotent; revision %d)", baseSpace, headRev), applied, nil
		}
		return fmt.Sprintf("already applied in %s (idempotent)", baseSpace), applied, nil
	}

	// Re-check HeadRevisionNum immediately before writing when the Hub exposes
	// revision numbers, so a concurrent write between read and write fails closed.
	if headRev > 0 {
		if u2, err2 := c.Object("Unit", "unit", "get", "--space", baseSpace, unitSlug); err2 == nil {
			if headRev2 := cubclient.Number(u2, "HeadRevisionNum"); headRev2 > 0 && headRev2 != headRev {
				return "", nil, fmt.Errorf("concurrent revision change in %s/%s (expected rev %d, now rev %d); retry replay", baseSpace, unitSlug, headRev, headRev2)
			}
		}
	}

	note, err := ProposeSandboxHandoff(cub, component, envName, reason, pairs)
	if err != nil {
		return "", nil, err
	}
	return note, applied, nil
}

// PullSandboxConfig reads non-secret KEY=VALUE settings for component and
// envName from a ConfigHub hub at sandbox boot. In sandbox/staging environments,
// it reads from <component>-staging (falling back to <component>-base) and
// never pulls <component>-live unless explicitly requested outside sandbox mode.
func PullSandboxConfig(cub, component, envName string) (map[string]string, string, error) {
	if cub == "" || component == "" {
		return nil, "", fmt.Errorf("missing cub or component")
	}
	envLower := strings.ToLower(strings.TrimSpace(envName))
	var candidates []string
	switch envLower {
	case "", "sandbox", "staging", "test":
		candidates = []string{component + "-staging", component + "-base"}
	case "live", "prod", "production":
		candidates = []string{component + "-live"}
	default:
		candidates = []string{component + "-" + envLower, component + "-staging", component + "-base"}
	}
	c := cubclient.Client{
		Cub:     cub,
		Config:  os.Getenv("CUB_CONFIG"),
		Context: os.Getenv("CUB_CONTEXT"),
	}
	var lastErr error
	for _, space := range candidates {
		raw, err := c.Run("unit", "data", "--space", space, "app")
		if err != nil {
			lastErr = err
			continue
		}
		vals := map[string]string{}
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			k, v, ok := strings.Cut(trimmed, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			v = strings.Trim(v, `"'`)
			if k != "" {
				vals[k] = v
			}
		}
		return vals, "pulled from " + space, nil
	}
	return nil, "", lastErr
}

// setOnly is Set for a command that asks for the gated copies itself, such as
// an upload, which proposes all it changed in one change order.
func setOnly(cub string, args []string) error { return set(cub, args, false) }

func set(cub string, args []string, propose bool) error {
	flags := words.NewFlags("set")
	reason := flags.String("change-desc", "", "why; recorded with the change (required)")
	reasonAlias := flags.String("reason", "", "")
	unit := flags.String("unit", "", "only this Unit of the Component")
	resource := flags.String("resource", "", "only this resource, as KIND/NAME or KIND/NAMESPACE/NAME, when a Unit holds several of its kind")
	variant := flags.String("variant", "", "which variant of the Component, when there are several")
	dry := flags.Bool("dry-run", false, "show what would change, and write nothing")
	changeset := flags.String("changeset", "", "an open ChangeSet the change belongs to, such as an agent's session")
	fleet := flags.Bool("fleet", false, "with --variant base: carry the change on at once, to every staging copy that follows the base, and ask for each production, behind its owner's approval")
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), `Change something in a Component, keep it through later versions, and say why.

  cub mini set COMPONENT FUNCTION ARG... --change-desc WHY
  cub mini set COMPONENT KEY=VALUE... --variant staging --change-desc WHY     for a settings file
  cub mini set APP KEY=VALUE... --variant base --fleet --change-desc WHY
                                  and carry it on: staging copies now,
                                  each production behind its approval

FUNCTION is one of cub's own mutating functions, with or without its "set-"
prefix; "cub function list" lists them. The value is protected, so a later
version will not replace it, and the reason is recorded and written beside it.
Setting a value it already has keeps it.

Examples:
  cub mini set platform replicas 2 --change-desc "We run two"
  cub mini set assistant TIMEOUT_SECONDS=120 --change-desc "Production waits longer"
  cub mini set gpu-operator set-string-path nvidia.com/v1/ClusterPolicy spec.driver.version 580.95.05 \
      --change-desc "Our nodes are certified with this driver"
  cub mini set gpu-operator set-bool-path nvidia.com/v1/ClusterPolicy spec.dcgmExporter.enabled false \
      --change-desc "We collect GPU metrics ourselves"

For a field of any resource, custom resources included, use set-string-path,
set-int-path or set-bool-path with the resource's type and the field's path.
Put a value that starts with "-" after "--", at the end:
  cub mini set metrics-server set-string-path apps/v1/Deployment \\
      spec.template.spec.containers.0.args.1 --change-desc "No signed certificates" -- --kubelet-insecure-tls

Flags:
`)
		flags.PrintDefaults()
	}
	var positional, literal []string
	// After "--", everything is taken as it is: a value that is a command-line
	// flag, as a kept argument of a container's is.
	for i, a := range args {
		if a == "--" {
			args, literal = args[:i], args[i+1:]
			break
		}
	}
	for rest := args; ; {
		if err := words.Parse(flags, rest); errors.Is(err, flag.ErrHelp) {
			return nil
		} else if err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	if err := applyReasonAlias(reason, reasonAlias, "--change-desc", "--reason"); err != nil {
		return err
	}
	positional = append(positional, literal...)
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	switch {
	case *fleet && *variant != "base":
		return fmt.Errorf("--fleet carries a change to the shared settings on to every copy that follows them, so it needs --variant base; a value of one copy's own reaches no other copy, so there is nothing to carry. Nothing was changed")
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	case len(positional) < 2:
		return fmt.Errorf("say what to set: cub mini set COMPONENT replicas 2, or cub mini set COMPONENT KEY=VALUE for a settings file")
	case strings.TrimSpace(*reason) == "" && !*dry:
		return fmt.Errorf("say why, so that whoever reads it later knows: --change-desc \"...\"")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	component, function, rest := positional[0], positional[1], positional[2:]
	exists, variants, err := componentSpaces(c, component)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("there is no Component named %s here", component)
	}
	// The change goes where the Component is in use. With nothing made from the
	// base yet, that is the base.
	space := component + "-base"
	switch {
	case *variant == "base":
		// The base is not a variant, but it is where an agent behind the gate
		// is told to make its change, so it can be named like one.
	case *variant != "":
		space = ""
		for _, v := range variants {
			if v.Variant == *variant {
				space = v.Slug
			}
		}
		if space == "" {
			// A copy made from a copy, such as a fix tried on a customer's copy,
			// is a variant of the Component too.
			if space, err = descendantVariant(c, component, *variant); err != nil {
				return err
			}
		}
		if space == "" {
			return fmt.Errorf("%s has no variant %q", component, *variant)
		}
	case len(variants) == 1:
		space = variants[0].Slug
	case len(variants) > 1:
		// Standard /confighub:staging apps have exactly staging + live: default to staging
		// so an everyday "cub mini set APP KEY=VAL --change-desc WHY" succeeds on the first try
		// without ever writing directly to live.
		var stagingSlug string
		onlyStagingAndLive := len(variants) == 2
		for _, v := range variants {
			switch v.Variant {
			case "staging":
				stagingSlug = v.Slug
			case "live":
			default:
				onlyStagingAndLive = false
			}
		}
		if onlyStagingAndLive && stagingSlug != "" {
			space = stagingSlug
			if !quietSet {
				fmt.Fprintf(os.Stderr, "Using --variant staging (pass --variant live to propose for production).\n")
			}
		} else {
			return fmt.Errorf("%s has several variants (%s); say which with --variant", component, strings.Join(slugs(variants), ", "))
		}
	}
	listed, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var toolchains []string
	for _, r := range listed {
		u := object(r, "Unit")
		if *unit != "" && cubclient.String(u, "Slug") != *unit {
			continue
		}
		if t := cubclient.String(u, "ToolchainType"); t != "" && !seen[t] {
			seen[t] = true
			toolchains = append(toolchains, t)
		}
	}
	sort.Strings(toolchains)
	if len(toolchains) == 0 {
		return fmt.Errorf("%s has no such Unit", space)
	}
	if len(positional) > 2 && allPairs(positional[1:]) {
		err := setPairs(cub, c, pairsRequest{component: component, space: space, pairs: positional[1:], variants: variants, listed: listed, toolchains: toolchains,
			reason: *reason, unit: *unit, variant: *variant, changeset: *changeset, dry: *dry, fleet: *fleet, propose: propose})
		if err == nil && propose && !*dry && !quietSet && (*variant == "staging" || *variant == "base") {
			carryStaging(c, component)
		}
		return err
	}
	var kvKey, kvValue string
	if key, value, ok := strings.Cut(function, "="); ok && len(rest) == 0 {
		kvKey, kvValue = key, value
		// A Component with several settings files: KEY=VALUE names no file,
		// and set on every one it would add the key to files it is not in.
		if *unit == "" && len(listed) > 1 {
			var names []string
			for _, r := range listed {
				names = append(names, cubclient.String(object(r, "Unit"), "Slug"))
			}
			sort.Strings(names)
			return fmt.Errorf("%s has %s (%s); say which file %s is in with --unit", space, words.Count(len(listed), "settings file"), strings.Join(names, ", "), key)
		}
		for _, t := range toolchains {
			if !strings.HasPrefix(t, "AppConfig/") {
				return fmt.Errorf("KEY=VALUE is for settings files; %s holds %s. Name the function, for example: cub mini set %s replicas 2", space, t, component)
			}
		}
		function, rest = "set-string-path", []string{"*", key, value}
		if structured(toolchains) {
			// A YAML, JSON or TOML settings file holds typed values; an env file holds text.
			if value == "true" || value == "false" {
				function = "set-bool-path"
			} else if _, err := strconv.ParseInt(value, 10, 64); err == nil {
				function = "set-int-path"
			}
		}
	}
	// An agent's own key is refused a gated copy by the hub itself; a session
	// on the person's sign-in is not, and wrote production with no approval.
	// A workflow that cannot be read is left to the hub, as an upload leaves it.
	if wf, err := approvalWorkflow(c, space); err == nil && wf != "" {
		return setGated(c, component, space, gatedSet{key: kvKey, value: kvValue, function: function, args: rest, unit: *unit, resource: *resource,
			reason: *reason, positional: positional, listed: listed}, *dry)
	}
	gates, unitSlug, before, err := gatesFor(c, component, space, variants, listed, *unit, propose, kvKey != "")
	if err != nil {
		return err
	}
	call := func(toolchain string, more ...string) (string, error) {
		a := []string{"function", "set", "--space", space, "--toolchain", toolchain, "--protect"}
		if *unit != "" {
			a = append(a, "--unit", *unit)
		}
		if *resource != "" {
			a = append(a, "--resource", *resource)
		}
		if *reason != "" {
			a = append(a, "--change-desc", *reason)
		}
		if *changeset != "" {
			a = append(a, "--changeset", *changeset)
		}
		a = append(a, more...)
		// cub stops reading its own flags at "--", so a value may start with "-".
		a = append(a, "--")
		a = append(append(a, function), rest...)
		out, err := c.Run(a...)
		return string(out), hubError(err)
	}
	changes := 0
	var failed error
	for _, t := range toolchains {
		out, err := call(t, "--dry-run", "-o", "mutations")
		if err != nil {
			failed = err
			continue
		}
		var lines []string
		for _, l := range strings.Split(ansi.ReplaceAllString(out, ""), "\n") {
			if s := strings.TrimRight(l, " "); s != "" && !strings.HasPrefix(s, "Changes to unit") && !strings.HasPrefix(s, "Dry run") && !strings.HasPrefix(s, "Awaiting") && !strings.HasPrefix(s, "Function(s) succeeded") && !strings.HasPrefix(s, "Config data") && strings.TrimSpace(s) != "No changes" {
				lines = append(lines, "  "+s)
			}
		}
		if !strings.Contains(strings.Join(lines, "\n"), "Resource:") {
			continue
		}
		changes++
		if !quietSet {
			fmt.Printf("%s\n%s\n", space, strings.Join(lines, "\n"))
		}
		if *dry {
			continue
		}
		if _, err := call(t); err != nil {
			return err
		}
		if commentable(function, t, rest) {
			typ := rest[0]
			if typ == "*" && (t == "AppConfig/YAML" || t == "AppConfig/JSON") {
				typ = "NoSchema"
			}
			// The value is written and kept by now. A comment cannot sit beside
			// every value, such as one part of an argument in a list; the reason
			// is in the revision either way, and is not worth calling this a failure.
			if err := comment(c, space, *unit, *resource, t, typ, rest[1], *reason, *changeset); err != nil {
				fmt.Println("The reason could not go beside this value in the file. It is recorded with the change.")
			}
		} else if f := strings.TrimPrefix(function, "set-"); strings.HasPrefix(t, "Kubernetes/") && (f == "replicas" || f == "env" || f == "container-image") {
			// The shorthands name no type or path, so the reason is written
			// beside each value they set, wherever it now is.
			for _, v := range asPaths(function, rest) {
				if _, err := besideValue(c, space, *unit, v.types, v.path, v.value, *reason, *changeset, false); err != nil {
					return err
				}
			}
		}
	}
	switch {
	case changes == 0 && failed != nil:
		return failed
	case changes == 0 && !*dry && len(asPaths(function, rest)) > 0:
		var kept []string
		for _, v := range asPaths(function, rest) {
			k, err := besideValue(c, space, *unit, v.types, v.path, v.value, *reason, *changeset, true)
			if err != nil {
				return err
			}
			kept = append(kept, k...)
		}
		if len(kept) == 0 {
			v := asPaths(function, rest)[0]
			fmt.Printf("%s: nothing changed; nothing in it has %s = %s.\n", space, v.path, v.value)
			sayNothingCarried(*fleet)
			return nil
		}
		var has []string
		for _, v := range asPaths(function, rest) {
			has = append(has, v.path+"="+v.value)
		}
		fmt.Printf("%s already has %s. A later version of what %s is made from will not overwrite this value now.\n", space, strings.Join(has, ", "), space)
		for _, k := range kept {
			fmt.Printf("  %s\n", k)
		}
		if len(toolchains) == 1 && toolchains[0] == "AppConfig/Env" {
			fmt.Println("No reason is recorded: in an env file, a note beside a value can be read as part of the value.")
		} else {
			fmt.Printf("Reason recorded beside the value: %s\n", *reason)
		}
		// The reason is a comment in the data, so the Space has a new
		// revision; publishing it keeps what runs at the hub's latest.
		for _, v := range variants {
			if v.Slug == space && v.Target != "" {
				fmt.Println(deliverSpace(c, space, "its cluster"))
			}
		}
		sayNothingCarried(*fleet)
		return nil
	case changes == 0:
		fmt.Printf("%s: nothing changed; it already has that value, or nothing in it takes one.\n", space)
		sayNothingCarried(*fleet)
		return nil
	case *dry:
		if !quietSet {
			for _, g := range gates {
				fmt.Printf("%s would keep its current settings until you approve the change.\n", copyWord(component, g.space))
			}
			if *fleet {
				sayWouldCarry(c, component, listed)
			}
			fmt.Println("\nNothing has been changed.")
		}
		return nil
	}
	if !quietSet {
		fmt.Printf("Saved in %s, with the reason: %s. A later version of what %s is made from will not overwrite this value.\n", space, strings.TrimRight(strings.TrimSpace(*reason), "."), space)
	}
	var kvs []keyValue
	if kvKey != "" {
		kvs = []keyValue{{kvKey, kvValue}}
	}
	asked, err := proposeSet(c, component, gates, unitSlug, kvs, before, *reason)
	if err != nil {
		return err
	}
	reportBrokenRules(c, space)
	for _, v := range variants {
		if v.Slug == space && v.Target != "" {
			fmt.Println(deliverSpace(c, space, "its cluster"))
		}
	}
	// Staging takes a change to it, or to the shared settings, at once, and
	// needs no approval: it is carried on to the Heroku staging app the
	// person said yes to, as a staging copy with a cluster is carried there.
	if propose && !quietSet && (*variant == "staging" || *variant == "base") {
		carryStaging(c, component)
	}
	if *fleet {
		return carrySetting(c, component, variants, listed, *reason, asked)
	}
	return nil
}

// gatesFor is the copies behind an approval that a change to the base asks
// for, when the change is made in the base and asking is wanted, with the
// Unit the change is in and its values before it, when a value is named.
func gatesFor(c cubclient.Client, component, space string, variants []made, listed []map[string]any, unit string, propose, values bool) ([]setGate, string, map[string]string, error) {
	if !propose || space != component+"-base" {
		return nil, "", nil, nil
	}
	var gates []setGate
	for _, v := range variants {
		if wf, err := approvalWorkflow(c, v.Slug); err == nil && wf != "" {
			gates = append(gates, setGate{space: v.Slug, workflow: wf})
		}
	}
	if len(gates) == 0 || !values {
		return gates, "", nil, nil
	}
	if unit == "" {
		unit = cubclient.String(object(listed[0], "Unit"), "Slug")
	}
	before, _, err := unitValues(c, space, unit)
	return gates, unit, before, err
}

// quietSet is set while an upload runs Set for each value it changes: the
// upload says what changed itself, in one account.
var quietSet bool

// pathValue is one value a change names: the resource types that can hold it,
// its path as cub writes it, and the value.
type pathValue struct {
	types       []string
	path, value string
}

// The workload types whose pod template cub's container functions change.
var workloads = []string{"apps/v1/Deployment", "apps/v1/StatefulSet", "apps/v1/DaemonSet", "apps/v1/ReplicaSet", "batch/v1/Job"}

// asPaths names the values a change sets as paths, so that a value a Space
// already has can be kept. The path functions name theirs; the common
// shorthands are given the paths cub protects when they do change something.
// For anything else it returns nothing, and the change is reported as unchanged.
func asPaths(function string, args []string) []pathValue {
	switch strings.TrimPrefix(function, "set-") {
	case "string-path", "int-path", "bool-path":
		if len(args) == 3 {
			return []pathValue{{[]string{args[0]}, args[1], args[2]}}
		}
	case "replicas":
		if len(args) == 1 {
			return []pathValue{{[]string{"apps/v1/Deployment", "apps/v1/StatefulSet", "apps/v1/ReplicaSet"}, "spec.replicas", args[0]}}
		}
	case "container-image":
		if len(args) == 2 {
			return []pathValue{{workloads, "spec.template.spec.containers.?name=" + args[0] + ".image", args[1]}}
		}
	case "env":
		if len(args) < 2 {
			return nil
		}
		var out []pathValue
		for _, kv := range args[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return nil
			}
			out = append(out, pathValue{workloads, "spec.template.spec.containers.?name=" + args[0] + ".env.?name=" + k + ".value", v})
		}
		return out
	}
	return nil
}

// structured says every toolchain holds settings as YAML or JSON, whose values
// have types, rather than as text.
func structured(toolchains []string) bool {
	for _, t := range toolchains {
		if t != "AppConfig/YAML" && t != "AppConfig/JSON" && t != "AppConfig/TOML" {
			return false
		}
	}
	return len(toolchains) > 0
}

// descendantVariant finds a variant of a Component made from one of its other
// variants rather than from its base.
func descendantVariant(c cubclient.Client, component, variant string) (string, error) {
	listed, _, err := ownSpaces(c, component)
	if err != nil {
		return "", err
	}
	parent := map[string]string{}
	var base string
	type sp struct{ id, slug, variant string }
	var all []sp
	for _, r := range listed {
		s := object(r, "Space")
		id := cubclient.String(s, "SpaceID")
		parent[id] = cubclient.String(object(s, "Annotations"), "UpstreamSpaceID")
		all = append(all, sp{id, cubclient.String(s, "Slug"), cubclient.String(object(s, "Labels"), "Variant")})
		if cubclient.String(s, "Slug") == component+"-base" {
			base = id
		}
	}
	for _, s := range all {
		if s.variant != variant {
			continue
		}
		seen := map[string]bool{}
		for at := parent[s.id]; at != "" && !seen[at]; at = parent[at] {
			seen[at] = true
			if at == base {
				return s.slug, nil
			}
		}
	}
	return "", nil
}

// brokenRules names the validating Triggers a Unit currently fails.
func brokenRules(unit map[string]any) []string {
	errs, _ := unit["ValidationErrors"].(map[string]any)
	names := make([]string, 0, len(errs))
	for name := range errs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// policyRemediationHint tells humans and coding agents how to handle a
// validating Trigger failure: fix the value first, or if the choice is
// deliberate (such as replicas=1 on a single-instance app), record an explicit
// policy-exception annotation with a --change-desc reason.
const policyRemediationHint = "Fix the value to satisfy the rule—or, if the choice is deliberate (e.g. replicas=1 on a single-instance service), ask the owner and record an explicit policy-exception annotation with --change-desc \"<reason>\" rather than silently changing the value or weakening the rule."

// reportBrokenRules says when a change broke a rule set for its Space, as an
// ordinary validating Trigger: ConfigHub keeps the change and will not release
// it, and an agent that is not told takes the change as done. Triggers run just
// after a write, so a Space that has rules is given a moment.
func reportBrokenRules(c cubclient.Client, space string) {
	b, err := c.Run("space", "get", space, "-o", "json")
	if err != nil {
		return
	}
	var got map[string]any
	if json.Unmarshal(b, &got) != nil {
		return
	}
	s := object(got, "Space")
	where := cubclient.String(s, "WhereTrigger")
	if where == "" {
		return
	}
	onlyOwnRule := where == rulesFor(true) && str(s, "TriggerFilterID") == ""
	if slug, broken := waitForRules(c, space, onlyOwnRule); len(broken) > 0 {
		fmt.Printf("This breaks the rules set for %s (%s). The value is in the hub, and it will not be released or reach the service until it is fixed.\n", slug, strings.Join(broken, ", "))
		fmt.Printf("  %s\n", policyRemediationHint)
	}
}

// setGate is a copy that takes a change only under a change order of its
// approval workflow.
type setGate struct{ space, workflow string }

// keyValue is one setting a change names.
type keyValue struct{ key, value string }

// proposeSet asks for a change just made in the base to reach each gated copy
// that follows it, with a change order that carries what it changes, as an
// upload's does: one order for every value set together. A copy that keeps
// its own value is not reached by a change to the base, so nothing is asked
// for it, and that is said. It returns the orders it made.
func proposeSet(c cubclient.Client, component string, gates []setGate, unit string, kvs []keyValue, before map[string]string, reason string) ([]waits, error) {
	base := component + "-base"
	var asked []waits
	for _, g := range gates {
		if len(kvs) > 0 {
			now, _, err := unitValues(c, g.space, unit)
			if err != nil {
				return asked, err
			}
			var lines []string
			var wrote []uploadWrite
			for _, kv := range kvs {
				had, inBase := before[kv.key]
				held, inCopy := now[kv.key]
				switch {
				case inCopy && held == kv.value:
					continue
				case inCopy && held != had:
					fmt.Printf("%s keeps its own %s=%s, so this change does not reach it.\n", copyWord(component, g.space), kv.key, held)
					continue
				}
				lines = append(lines, proposalLine(unit, proposed{path: kv.key, from: held, to: kv.value}))
				wrote = append(wrote, uploadWrite{space: base, unit: unit, path: kv.key, from: had, added: !inBase, to: kv.value})
			}
			if len(lines) == 0 {
				continue
			}
			order, err := proposeUpload(c, component, g.space, g.workflow, reason, lines, "", wrote)
			if err != nil {
				return asked, err
			}
			asked = append(asked, waits{g.space, order})
			continue
		}
		// A function names no value to compare: the order is made, and what
		// it would change in the copy is read from the hub's preview of it.
		// One that changes nothing, as for a value the copy keeps as its
		// own, is given up and said.
		proposeQuietly = true
		order, err := proposeUpload(c, component, g.space, g.workflow, reason, nil, "", nil)
		proposeQuietly = false
		if err != nil {
			return asked, err
		}
		ob, on, _ := strings.Cut(order, "/")
		if changes(c, g.space, ob, on) {
			fmt.Printf("\n%s keeps its current settings until you approve this change. To see the change and approve it:\n%s", copyWord(component, g.space), approveForPerson(ob, on))
			asked = append(asked, waits{g.space, order})
			continue
		}
		if _, err := c.Run("changeorder", "update", on, "--space", ob, "--aborted-reason", "It changes nothing in "+g.space+", which keeps its own value"); err != nil {
			return asked, hubError(err)
		}
		fmt.Printf("%s keeps its own value there, so this change does not reach it; nothing was asked for it.\n", copyWord(component, g.space))
	}
	return asked, nil
}

// changes says what promoting a change order would change in a copy is not
// nothing, read as cub mini waiting reads it: a value the copy keeps as its
// own does not count. A change that cannot be read counts, so the person is
// still asked.
func changes(c cubclient.Client, space, base, name string) bool {
	o, err := c.Object("ChangeOrder", "changeorder", "get", name, "--space", base)
	if err != nil {
		return true
	}
	w := waitingOrder{base: base, name: name, id: cubclient.String(o, "ChangeOrderID")}
	lines, _, _ := shipped(c, &w, space)
	changed, _ := splitKept(lines)
	if len(lines) == 0 {
		return true
	}
	return len(changed) > 0 && !(len(changed) == 1 && strings.HasPrefix(changed[0], "nothing:"))
}

// setGated is cub mini set on a copy behind an approval: nothing is written
// there, whoever is signed in. Production's own value is proposed: in an env
// file by the file's prepared setter, and in anything else as the one function
// cub mini set would run, which the person reads before approving. Where that
// cannot be set up, nothing is written, and the routes that remain are named.
func setGated(c cubclient.Client, component, space string, g gatedSet, dry bool) error {
	word := copyWord(component, space)
	refuse := func(why string) error {
		shared := append([]string{"cub", "mini", "set"}, g.positional...)
		shared = append(shared, "--variant", "base")
		if g.unit != "" {
			shared = append(shared, "--unit", g.unit)
		}
		if g.resource != "" {
			shared = append(shared, "--resource", g.resource)
		}
		msg := fmt.Sprintf("nothing was changed: %s (%s) takes a change only once a person approves it, so cub mini set does not write it, whoever is signed in", word, space)
		if why != "" {
			msg += ", and " + why
		}
		msg += fmt.Sprintf(". To change a value it takes from the shared settings, set it there; %s then gets it as a change that waits for your approval:\n  %s --change-desc %q", word, strings.Join(shared, " "), strings.TrimSpace(g.reason))
		if space == component+"-live" {
			msg += fmt.Sprintf("\nTo propose a value of %s's own, the person sets that up once, then this runs again:\n  cub mini require-approval %s --variant live --file-proposals", strings.ToLower(word), component)
		}
		return fmt.Errorf("%s", msg)
	}
	if space != component+"-live" {
		return refuse("")
	}
	if err := ownProposalsReady(c, component); err != nil {
		return refuse(err.Error())
	}
	if g.key != "" && fileSetter(c, component) {
		if dry {
			fmt.Printf("Without --dry-run, this would propose %s=%s for %s's own settings. %s would keep its current value until you approve it.\n\nNothing has been changed.\n", g.key, g.value, strings.ToLower(word), word)
			return nil
		}
		order, err := ProposeFileSettings(c, component, map[string]string{g.key: g.value}, g.reason)
		if err != nil {
			return fmt.Errorf("nothing was changed in %s: %w", space, err)
		}
		if order == "" {
			fmt.Printf("%s has %s=%s already; nothing was proposed.\n", word, g.key, g.value)
			return nil
		}
		fmt.Print(fileProposalSaid([]string{g.key}, order))
		return nil
	}
	call := ownCall{unit: g.unit, function: g.function, args: g.args, where: whereResource(g.resource)}
	if !strings.HasPrefix(call.function, "set-") {
		call.function = "set-" + call.function
	}
	for _, r := range g.listed {
		u := object(r, "Unit")
		if call.unit == "" && len(g.listed) == 1 || cubclient.String(u, "Slug") == call.unit {
			call.unit, call.toolchain = cubclient.String(u, "Slug"), cubclient.String(u, "ToolchainType")
		}
	}
	if call.toolchain == "" {
		return fmt.Errorf("nothing was changed: %s has several Units; say which one to propose the change for with --unit", space)
	}
	if g.resource != "" && call.where == "" {
		return fmt.Errorf("nothing was changed: --resource %s names no resource as KIND/NAME or KIND/NAMESPACE/NAME", g.resource)
	}
	if dry {
		lines, err := call.dryRun(c, space)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			fmt.Printf("%s has that already; nothing would be proposed.\n", word)
			return nil
		}
		fmt.Printf("Without --dry-run, this would propose for %s's own settings:\n  %s\n%s would keep its current values until you approve it.\n\nNothing has been changed.\n", strings.ToLower(word), strings.Join(lines, "\n  "), word)
		return nil
	}
	order, lines, err := proposeOwnChange(c, component, call, g.reason)
	if err != nil {
		return fmt.Errorf("nothing was changed in %s: %w", space, err)
	}
	if order == "" {
		fmt.Printf("%s has that already; nothing was proposed.\n", word)
		return nil
	}
	fmt.Print(ownProposalSaid(order, lines))
	return nil
}

// gatedSet is what cub mini set was asked to do, for a copy behind an
// approval: a settings key and value, or a function and its arguments.
type gatedSet struct {
	key, value, function, unit, resource, reason string
	args, positional                             []string
	listed                                       []map[string]any
}
