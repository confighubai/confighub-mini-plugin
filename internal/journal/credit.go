package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// fromRecord tells the person, at the end of a turn whose answer used what the
// record gave the agent, that it came from the record. An agent says "it was
// raised for your launch on Tuesday" without saying how it knew, and the person,
// who never saw the record, credits nobody. The line names the value, the
// earlier request, and where to see every change to it. It speaks once a week
// for each value in a folder, across sessions: said once a session, it came
// back every day for a value the day's work did not touch, and read as noise.
// And only when the answer repeats words of the earlier request that the
// person's own request does not have, or names the value.
func (s session) fromRecord(last string, now time.Time, out io.Writer) error {
	if !tipsOn() || strings.TrimSpace(last) == "" {
		return nil
	}
	given, changed := map[string]bool{}, map[string]bool{}
	var refs []string // resources and services whose history was given, as cluster:REF
	for _, e := range s.sinceLastPrompt() {
		switch {
		case e.What == "history" && strings.HasPrefix(e.File, "cluster:"):
			refs = append(refs, strings.TrimPrefix(e.File, "cluster:"))
		case e.What == "history":
			given[e.File] = true
		case e.What == "change":
			for _, v := range e.Values {
				changed[e.File+"\x00"+v.Path] = true
			}
		case e.What == "command" && e.Command != nil && e.Command.Changes:
			for _, v := range e.Command.Values {
				changed[e.Command.Target+"\x00"+v.Path] = true
			}
		}
	}
	if len(given) == 0 && len(refs) == 0 {
		return nil
	}
	prompt := ""
	for _, e := range s.entries() {
		if e.What == "prompt" {
			prompt = e.Text
		}
	}
	this := filepath.Base(s.dir)
	said := map[string]bool{}
	var ids []string
	var sets [][]Entry
	for _, r := range records(s.project, false) {
		for _, e := range r.entries {
			if e.What == "tip" && strings.HasPrefix(e.Text, "from-record ") {
				if now.Sub(e.At) < tipEvery {
					said[strings.TrimPrefix(e.Text, "from-record ")] = true
				}
				// One such line a day for the folder: a week with several
				// values gave one a day, and read as noise.
				if now.Sub(e.At) < 24*time.Hour {
					return nil
				}
			}
		}
		if r.id == this || strings.HasPrefix(r.id, this+",") {
			// Of the session itself, only what it noticed was changed outside
			// it, as the agent was given it: a value a person set by hand
			// since is not the value the earlier session left.
			var outside []Entry
			for _, en := range r.entries {
				if en.Outside != "" {
					outside = append(outside, en)
				}
			}
			if len(outside) == 0 {
				continue
			}
			r.entries = outside
		}
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	// One candidate per value given this turn: the latest change to it by
	// another session, in a file or by a command on a cluster or a service.
	type candidate struct {
		key, file, path, why, new string
		hidden                    bool
		place                     string
	}
	var cands []candidate
	order, byValue := valueHistory(ids, sets, func(f, _ string) bool { return given[f] })
	for _, k := range order {
		h := byValue[k][len(byValue[k])-1]
		file, path, _ := strings.Cut(k, "\x00")
		cands = append(cands, candidate{k, file, path, firstOf(h.why, h.asked), h.new, h.hidden, ""})
	}
	// A key that several of the folder's files set, as LIMIT in .env.staging
	// and in .env.production, is named with its file: "left LIMIT at 240"
	// read as production's value when it was one file's.
	inFiles := map[string]map[string]bool{}
	for _, k := range order {
		file, path, _ := strings.Cut(k, "\x00")
		if inFiles[path] == nil {
			inFiles[path] = map[string]bool{}
		}
		inFiles[path][file] = true
	}
	for i, c := range cands {
		if len(inFiles[c.path]) > 1 {
			cands[i].place = " in " + filepath.Base(c.file)
		}
	}
	corder, cvalues := commandHistory(ids, sets, func(path string) bool {
		for _, r := range refs {
			if path == r || strings.HasPrefix(path, r+"/") {
				return true
			}
		}
		return false
	})
	for _, k := range corder {
		h := cvalues[k][len(cvalues[k])-1]
		target, path, _ := strings.Cut(k, "\x00")
		place := servicePlace(path)
		if place == "" {
			place = "on the cluster"
		}
		cands = append(cands, candidate{k, target, path, firstOf(h.why, h.asked), h.new, h.hidden, " " + place})
	}
	for _, c := range cands {
		k, file, path, why, h := c.key, c.file, c.path, c.why, c
		if why == "" || h.hidden || said[k] {
			continue
		}
		// The answer used the record when it repeats the earlier request's own
		// words, or names the value the person's request did not.
		// Named in passing, by an agent that changed something else, is not
		// the record at work; named by an agent that changed it is.
		name := shortPath(path)
		named := changed[k] && len([]rune(name)) >= 4 && containsWord(last, name) && !containsWord(prompt, name)
		if !named && len(sharedWords(why, last, prompt+" "+path+" "+file)) < 2 {
			continue
		}
		countTip("from-record", true, now)
		if err := s.add(Entry{At: now, What: "tip", Text: "from-record " + k}); err != nil {
			return err
		}
		// Said as what the agent did with what it knew: "was told why X is Y"
		// read as if the agent had changed X.
		msg := fmt.Sprintf("ConfigHub plugin: the agent left %s at %s%s, knowing why: an earlier session set it, asked %q. Every change to it: /confighub:why %s",
			name, show(h.new), c.place, firstSentence(why, 200), name)
		if changed[k] {
			msg = fmt.Sprintf("ConfigHub plugin: the agent changed %s from %s%s knowing why it was set: an earlier session set it, asked %q. Every change to it: /confighub:why %s",
				name, show(h.new), c.place, firstSentence(why, 200), name)
		}
		return json.NewEncoder(out).Encode(map[string]string{"systemMessage": msg})
	}
	return nil
}

var wordRE = regexp.MustCompile(`[\p{L}\p{N}]+`)

// commonWords are words too ordinary to show that an answer drew on a request.
var commonWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields("this that with from have will would could should them they their there these those what when where which while your yours about after before into over under then than just only also more most some such very want wants need needs make made sure file files value values setting settings config change changed changes set raise lower keep kept please can't don't does done back still each every here like look") {
		commonWords[w] = true
	}
}

// sharedWords are the words of why, four letters or more and not common, that
// the answer has and the rest does not: what the answer could only have taken
// from the earlier request.
func sharedWords(why, answer, rest string) []string {
	in := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, w := range wordRE.FindAllString(strings.ToLower(s), -1) {
			m[w] = true
		}
		return m
	}
	a, r := in(answer), in(rest)
	var shared []string
	seen := map[string]bool{}
	for _, w := range wordRE.FindAllString(strings.ToLower(why), -1) {
		if len([]rune(w)) < 4 || commonWords[w] || seen[w] || r[w] || !a[w] {
			continue
		}
		seen[w] = true
		shared = append(shared, w)
	}
	return shared
}

// containsWord says text has word, as a whole word, in any case.
func containsWord(text, word string) bool {
	return regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(word) + `($|[^\p{L}\p{N}_])`).MatchString(text)
}
