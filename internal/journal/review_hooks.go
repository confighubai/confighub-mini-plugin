package journal

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// A tool that hooks into an agent, such as Entire or the ConfigHub plugin
// itself when written into a project's settings, adds dozens of values to its
// settings file: each hook's command, matcher, timeout and type. One by one
// they bury the rest of the review. So the hooks a change adds, removes or
// alters are given as one line for each program they run, with the events and
// tools they run on. They stay in the review, since a hook runs code.

var hookEntry = regexp.MustCompile(`^hooks\.([A-Za-z]+)\[(\d+)\]`)

// collapseHooks replaces the values under hooks in an agent's settings with
// one value for each program the changed hooks run.
func collapseHooks(values []reviewedValue, before, after map[string]string) []reviewedValue {
	type group struct {
		why     *recorded
		unknown bool
	}
	groups := map[string]*group{}
	var order []string
	var rest []reviewedValue
	for _, v := range values {
		m := hookEntry.FindStringSubmatch(v.Path)
		if m == nil {
			rest = append(rest, v)
			continue
		}
		entry := m[0]
		prog := entryProgram(after, entry)
		if prog == "" {
			prog = entryProgram(before, entry)
		}
		if prog == "" {
			prog = "a command"
		}
		g := groups[prog]
		if g == nil {
			g = &group{why: v.why}
			groups[prog] = g
			order = append(order, prog)
		}
		if v.why == nil {
			g.unknown = true
		}
	}
	for _, prog := range order {
		g := groups[prog]
		rv := reviewedValue{Value: Value{
			Path: "hooks running " + prog,
			Old:  hookSummary(before, prog),
			New:  hookSummary(after, prog),
		}}
		if !g.unknown {
			rv.why = g.why
		}
		rest = append(rest, rv)
	}
	return rest
}

var execWord = regexp.MustCompile(`\bexec\s+("?)([^\s"']+)`)

// commandProgram is the program a hook's command runs: the one after exec in
// a shell wrapper, or else its first word.
func commandProgram(cmd string) string {
	if m := execWord.FindStringSubmatch(cmd); m != nil {
		return path.Base(m[2])
	}
	words := shellWords(cmd)
	for len(words) > 0 && (words[0] == "sh" || words[0] == "bash" || words[0] == "-c") {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	if inner := shellWords(words[0]); len(inner) > 1 {
		return commandProgram(words[0])
	}
	return path.Base(strings.Trim(words[0], `"'`))
}

// entryProgram is the program the first command of one hook entry runs, such
// as hooks.Stop[0].
func entryProgram(values map[string]string, entry string) string {
	var keys []string
	for k := range values {
		if strings.HasPrefix(k, entry+".hooks[") && strings.HasSuffix(k, "].command") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if p := commandProgram(values[k]); p != "" {
			return p
		}
	}
	return ""
}

// hookSummary says how many hooks run a program, and on which events and
// tools: "10 hooks on PostToolUse (Agent, Skill), SessionStart, Stop".
func hookSummary(values map[string]string, prog string) string {
	events := map[string][]string{}
	count := 0
	seen := map[string]bool{}
	for k, v := range values {
		m := hookEntry.FindStringSubmatch(k)
		if m == nil || !strings.HasSuffix(k, ".command") || commandProgram(v) != prog {
			continue
		}
		count++
		if seen[m[0]] {
			continue
		}
		seen[m[0]] = true
		matcher := values[m[0]+".matcher"]
		events[m[1]] = append(events[m[1]], matcher)
	}
	if count == 0 {
		return ""
	}
	var names []string
	for e := range events {
		names = append(names, e)
	}
	sort.Strings(names)
	var parts []string
	for _, e := range names {
		var ms []string
		for _, m := range events[e] {
			if m != "" && m != "*" {
				ms = append(ms, m)
			}
		}
		sort.Strings(ms)
		if len(ms) > 0 {
			parts = append(parts, e+" ("+strings.Join(ms, ", ")+")")
		} else {
			parts = append(parts, e)
		}
	}
	noun := "hooks"
	if count == 1 {
		noun = "hook"
	}
	return fmt.Sprintf("%d %s on %s", count, noun, strings.Join(parts, ", "))
}
