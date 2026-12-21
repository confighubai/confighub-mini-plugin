package promote

import (
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// Connect makes another hub, such as the company's ConfigHub, the parent of
// work this hub copied up to it: the Components it has a copy of from here are
// recorded as coming from there, as they would be had they been copied down
// from it. Its later versions then come down with "cub mini copy
// --from-context", merged keeping the changes made here; changes here go up
// only when offered. It writes nothing to the other hub.
func Connect(cub string, args []string) error {
	flags := words.NewFlags("connect")
	to := flags.String("to-context", "", "the cub context of the hub the work was copied up to; it is only read")
	fromFile := flags.String("from-file", "", "instead, a file written there by cub mini copy --to-file, for a hub this one cannot reach")
	name := flags.String("source-name", "", "with --from-file: the name later versions from that hub are merged under (default: the name in the file)")
	dry := flags.Bool("dry-run", false, "say what would be connected, and change nothing")
	var components []string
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
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	switch {
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	case (*to == "") == (*fromFile == ""):
		return fmt.Errorf("name the hub the work was copied up to, --to-context NAME, or give a file written there, --from-file FILE")
	case *to == context:
		return fmt.Errorf("--to-context names this hub; name the hub the work was copied up to")
	}
	here := cubclient.Client{Cub: cub, Config: config, Context: context}
	me, err := here.Coordinate()
	if err != nil {
		return hubError(err)
	}
	hereComponents, err := readComponents(here)
	if err != nil {
		return err
	}
	// The parent, and what it has: read from it, or from a file written there.
	var parent cubclient.Coordinate
	var thereComponents map[string]copyComponent
	if *fromFile != "" {
		b, err := readCopyFile(*fromFile)
		if err != nil {
			return err
		}
		parent = cubclient.Coordinate{ServerURL: b.Server, OrganizationID: b.Organization}
		thereComponents = map[string]copyComponent{}
		for _, c := range b.Components {
			thereComponents[c.Slug] = c
		}
		*to = b.Source
		if *name != "" {
			*to = *name
		}
	} else {
		there := cubclient.Client{Cub: cub, Config: config, Context: *to}
		if parent, err = there.Coordinate(); err != nil {
			return hubError(err)
		}
		if thereComponents, err = readComponents(there); err != nil {
			return err
		}
	}
	// With none named: every Component the other hub has a copy of from here.
	if len(components) == 0 {
		for slug, c := range thereComponents {
			if _, ok := hereComponents[slug]; ok && cameFrom(c.Annotations, me) {
				components = append(components, slug)
			}
		}
		sort.Strings(components)
		if len(components) == 0 {
			return fmt.Errorf("%s has nothing copied from this hub; copy it up first: cub --context %s mini copy --from-context %s COMPONENT", *to, *to, context)
		}
	}
	for _, slug := range components {
		h, ok := hereComponents[slug]
		if !ok {
			return fmt.Errorf("there is no Component named %s in this hub", slug)
		}
		t, ok := thereComponents[slug]
		switch {
		case !ok:
			return fmt.Errorf("%s has no Component named %s; copy it up first: cub --context %s mini copy --from-context %s %s", *to, slug, *to, context, slug)
		case !cameFrom(t.Annotations, me):
			return fmt.Errorf("%s's Component %s did not come from this hub; nothing was connected", *to, slug)
		case cameFrom(h.Annotations, parent):
			fmt.Printf("%-34s already comes from %s\n", slug, *to)
			continue
		}
		how := "cub mini copy --from-context " + *to
		if *fromFile != "" {
			how = "cub mini copy --from-file FILE, a later file written there"
		}
		fmt.Printf("%-34s from now on comes from %s: its later versions come down with %s, keeping the changes made here\n", slug, *to, how)
		if *dry {
			continue
		}
		if _, err := here.Run("component", "update", slug, "--annotation", "CopySource="+*to,
			"--annotation", "CopySourceServer="+parent.ServerURL, "--annotation", "CopySourceOrganization="+parent.OrganizationID); err != nil {
			return hubError(err)
		}
	}
	if *dry {
		fmt.Println("Nothing was changed.")
	}
	return nil
}

// cameFrom is whether a Component's record of where it was copied from names
// the hub at this coordinate.
func cameFrom(annotations map[string]string, hub cubclient.Coordinate) bool {
	return hub.ServerURL != "" && annotations["CopySourceServer"] == hub.ServerURL && annotations["CopySourceOrganization"] == hub.OrganizationID
}

// CopiedUp names the Components another hub has a copy of from this one, of
// those named or, with none named, all of them, and each one's Spaces there.
func CopiedUp(here, there cubclient.Client, components []string) (map[string][]string, error) {
	me, err := here.Coordinate()
	if err != nil {
		return nil, hubError(err)
	}
	theirs, err := readComponents(there)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, c := range components {
		want[c] = true
	}
	var ids []string
	slugByID := map[string]string{}
	for slug, c := range theirs {
		if (len(want) == 0 || want[slug]) && cameFrom(c.Annotations, me) {
			ids = append(ids, c.ID)
			slugByID[c.ID] = slug
		}
	}
	for c := range want {
		if t, ok := theirs[c]; !ok || !cameFrom(t.Annotations, me) {
			return nil, fmt.Errorf("%s has no Component %s copied from this hub; copy it up first", there.Context, c)
		}
	}
	out := map[string][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	spaces, err := listSpaces(there, "ComponentID IN ("+quoted(ids)+")")
	if err != nil {
		return nil, err
	}
	for _, slug := range slugByID {
		out[slug] = nil
	}
	for _, s := range spaces {
		out[s.Component] = append(out[s.Component], s.Slug)
	}
	return out, nil
}
