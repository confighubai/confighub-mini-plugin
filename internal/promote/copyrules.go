package promote

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

var rulesSpace = regexp.MustCompile(`Space\.Slug\s*=\s*'([^']+)'`)

// loadRules reads a Space's Triggers and which others it selects. A Space's own
// ID in its selection means the Space it was made from, which a variant is given
// again when it is made.
func loadRules(src cubclient.Client, s *copySpace) error {
	b, err := rows(src, "space", "list", "--where", "Slug = '"+s.Slug+"'")
	if err != nil {
		return err
	}
	if len(b) == 1 {
		if where := cubclient.String(object(b[0], "Space"), "WhereTrigger"); !strings.HasPrefix(where, "SpaceID") {
			s.RulesFrom = where
		}
	}
	listed, err := rows(src, "trigger", "list", "--space", s.Slug)
	if err != nil {
		return err
	}
	for _, r := range listed {
		t := object(r, "Trigger")
		if cubclient.String(t, "InvocationID") != "" || cubclient.String(t, "Channel") != "" || cubclient.String(t, "WhereUnit") != "" || cubclient.String(t, "UnitFilterID") != "" {
			fmt.Printf("%s: the Trigger %s is not copied: it runs on a channel or an invocation, or for some Units only\n", s.Slug, cubclient.String(t, "Slug"))
			continue
		}
		c := copyTrigger{Slug: cubclient.String(t, "Slug"), Event: cubclient.String(t, "Event"), Toolchain: cubclient.String(t, "ToolchainType"), Function: cubclient.String(t, "FunctionName")}
		c.Warn, _ = t["Warn"].(bool)
		c.Disabled, _ = t["Disabled"].(bool)
		args, _ := t["Arguments"].([]any)
		for _, a := range args {
			arg, _ := a.(map[string]any)
			c.Args = append(c.Args, fmt.Sprint(arg["Value"]))
		}
		s.Triggers = append(s.Triggers, c)
	}
	return nil
}

// writeRules makes a Space's Triggers, leaving any already there, and its
// selection. It says when the Space selected is not in this hub, because rules
// that are missing fail nobody and nothing else would show it.
func writeRules(dst cubclient.Client, s *copySpace) error {
	there := map[string]bool{}
	if len(s.Triggers) > 0 {
		listed, err := rows(dst, "trigger", "list", "--space", s.Slug)
		if err != nil {
			return err
		}
		for _, r := range listed {
			there[cubclient.String(object(r, "Trigger"), "Slug")] = true
		}
	}
	for _, t := range s.Triggers {
		if there[t.Slug] {
			continue
		}
		create := []string{"trigger", "create", "--space", s.Slug}
		if t.Warn {
			create = append(create, "--warn")
		}
		if t.Disabled {
			create = append(create, "--disable")
		}
		create = append(append(create, t.Slug, t.Event, t.Toolchain, t.Function), t.Args...)
		if _, err := dst.Run(create...); err != nil {
			return hubError(err)
		}
	}
	// A Space works out its selection when it is set, so Spaces copied before
	// these Triggers would otherwise never take them.
	if len(s.Triggers) > 0 {
		spaces, err := rows(dst, "space", "list")
		if err != nil {
			return err
		}
		for _, r := range spaces {
			other := object(r, "Space")
			if where := cubclient.String(other, "WhereTrigger"); strings.Contains(where, "'"+s.Slug+"'") {
				// Setting the same selection again changes nothing, so it is cleared first.
				slug := cubclient.String(other, "Slug")
				if _, err := dst.Run("space", "update", slug, "--where-trigger", "-"); err != nil {
					return hubError(err)
				}
				if _, err := dst.Run("space", "update", slug, "--where-trigger", where); err != nil {
					return hubError(err)
				}
			}
		}
	}
	if s.RulesFrom == "" {
		return nil
	}
	if _, err := dst.Run("space", "update", s.Slug, "--where-trigger", s.RulesFrom); err != nil {
		return hubError(err)
	}
	if m := rulesSpace.FindStringSubmatch(s.RulesFrom); m != nil {
		if found, err := rows(dst, "space", "list", "--where", "Slug = '"+m[1]+"'"); err == nil && len(found) == 0 {
			fmt.Printf("%s takes its rules from %s, which is not in this hub, so no rule applies to it yet. Copy %s here too: cub mini copy --where-space \"Slug = '%s'\"\n", s.Slug, m[1], m[1], m[1])
		}
	}
	return nil
}
