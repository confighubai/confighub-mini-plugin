package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
)

// sharedLine tells the person, at the end of a turn in which an agent changed
// a value in a file that more than one environment reads, which environments
// take the change and which file would change one of them only. It offers
// nothing and names no hub, so it is shown from the first day, and once a week
// for a file in a folder. It says nothing when the agent also changed an
// environment's own file this turn: it knew which file is whose.
func (s session) sharedLine(last string, now time.Time, out io.Writer) error {
	if !tipsOn() {
		return nil
	}
	turn := s.sinceLastPrompt()
	edited := map[string]bool{}
	for _, e := range turn {
		if e.What == "change" && e.Outside == "" {
			edited[filepath.ToSlash(e.File)] = true
		}
	}
	if len(edited) == 0 {
		return nil
	}
	shown := readTips(s.project)
	for _, e := range changesByFile(turn) {
		file := filepath.ToSlash(e.File)
		if sharedEnvNames[filepath.Base(file)] {
			c, ok := envSharedChange(s.project, e)
			if !ok {
				continue
			}
			key := "shared " + file
			before := reachedBefore(shown, now)
			if last, ok := shown[key]; ok && now.Sub(last) < tipEvery {
				countTip("shared", false, now)
				writeTips(s.project, shown)
				continue
			}
			shown[key] = now
			countTip("shared", true, now)
			msg := c.personLine()
			if hub := s.hubWouldHaveWaited(file, before, shown, now); hub != "" {
				msg += " " + hub
			}
			writeTips(s.project, shown)
			if err := s.add(Entry{At: now, What: "tip", Text: key}); err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(map[string]string{"systemMessage": msg})
		}
		if !sharedFileKind(e.File) {
			continue
		}
		readers := environmentsReading(s.project, file)
		if len(readers) == 0 {
			continue
		}
		known := false
		for _, r := range readers {
			known = known || edited[r.own]
		}
		if known {
			continue
		}
		key := "shared " + file
		if last, ok := shown[key]; ok && now.Sub(last) < tipEvery {
			countTip("shared", false, now)
			continue
		}
		// The file to edit is the own file of the environment the person most
		// likely meant: the first that is not production.
		var envs []string
		var own envReader
		for _, r := range readers {
			envs = append(envs, r.env)
			if own.own == "" && r.own != "" {
				own = r
			}
		}
		if own.own == "" {
			continue
		}
		// An agent that already named the file that would change one
		// environment only has said it; a line repeating it reads as noise.
		if containsWord(last, own.own) {
			countTip("shared", false, now)
			continue
		}
		shown[key] = now
		writeTips(s.project, shown)
		countTip("shared", true, now)
		if err := s.add(Entry{At: now, What: "tip", Text: key}); err != nil {
			return err
		}
		msg := fmt.Sprintf("ConfigHub plugin: %s reaches %s. %s would change %s only.", changeIn(e), listed(envs), own.own, own.env)
		return json.NewEncoder(out).Encode(map[string]string{"systemMessage": msg})
	}
	return nil
}

// reachedFor is how long an agent's edit reaching production through a
// shared file is remembered, so that the hub is named only when it has
// happened before.
const reachedFor = 30 * 24 * time.Hour

// reachedBefore says whether an agent's edit to a shared file reached
// production in this project in an earlier turn within reachedFor, and
// remembers this one when none did. People who read the hub's sentence after
// the first time called it an advertisement; after the second time it names
// something that has happened to them twice.
func reachedBefore(shown map[string]time.Time, now time.Time) bool {
	const kind = "shared-reached"
	if first, ok := shown[kind]; ok && now.Sub(first) < reachedFor && now.After(first) {
		return true
	}
	shown[kind] = now
	return false
}

// hubWouldHaveWaited is the sentence, after a change that reached
// production, saying what a hub would have done at that moment, with the one
// way to get it. It is said only when an agent's edit has reached production
// this way before in the project, where no hub is in use, the person has not
// said no to hubs for this project, and not more than once a week for a
// project; otherwise it is "".
func (s session) hubWouldHaveWaited(file string, before bool, shown map[string]time.Time, now time.Time) string {
	if !before || hubSuggestionsOff(s.project) || keepingInHub() {
		return ""
	}
	const kind = "shared-hub"
	if last, ok := shown[kind]; ok && now.Sub(last) < tipEvery {
		countTip(kind, false, now)
		return ""
	}
	// An offer is made once in a project until the person shows interest.
	if !offerDue(shown) {
		countTip(kind, false, now)
		return ""
	}
	shown[kind] = now
	shown[offeredKey] = now
	countTip(kind, true, now)
	if miniInstalled() {
		return "This has happened here before. With this app in your hub, production would have waited for your yes: in a terminal, " + s.adoptCommand(filepath.Join(s.project, filepath.Dir(file))) + " sets that up."
	}
	return "This has happened here before. With a hub, production would have waited for your yes: type /confighub:staging to set one up."
}

// changesByFile is one change for each file an agent changed this turn, in
// the order first changed, with each value's first old and last new value, so
// that a file edited twice reads as one change.
func changesByFile(turn []Entry) []Entry {
	var out []Entry
	index := map[string]int{}
	for _, e := range turn {
		if e.What != "change" || e.Outside != "" {
			continue
		}
		i, ok := index[e.File]
		if !ok {
			index[e.File] = len(out)
			out = append(out, Entry{File: e.File, Whole: e.Whole, Values: append([]Value(nil), e.Values...)})
			continue
		}
		for _, v := range e.Values {
			merged := false
			for j, m := range out[i].Values {
				if m.Path == v.Path {
					out[i].Values[j].New, out[i].Values[j].Hidden = v.New, m.Hidden || v.Hidden
					merged = true
				}
			}
			if !merged {
				out[i].Values = append(out[i].Values, v)
			}
		}
	}
	return out
}

// sharedFileKind says a file is of a kind an environment can share: a
// Kubernetes manifest or Helm values in YAML, or a Terraform var file.
func sharedFileKind(file string) bool {
	lower := strings.ToLower(file)
	return isYAML(lower) || strings.HasSuffix(lower, ".tfvars")
}

// changeIn is a change as the person reads it: "memory_mb 2048 → 1024 in
// common.tfvars", or only that the file changed when its values are not read.
func changeIn(e Entry) string {
	for _, v := range e.Values {
		if v.New == v.Old {
			continue
		}
		key := shortPath(v.Path)
		switch {
		case v.Hidden:
			return key + " changed in " + e.File
		case v.Old == "":
			return key + " set to " + show(v.New) + " in " + e.File
		case v.New == "":
			return key + " removed from " + e.File
		}
		return key + " " + show(v.Old) + " → " + show(v.New) + " in " + e.File
	}
	return "a change to " + e.File
}

// listed joins names as a sentence does: "staging and prod", "dev, staging and prod".
func listed(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
