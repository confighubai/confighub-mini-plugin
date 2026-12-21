package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

// sharedEnvNames are the settings files every environment of an app reads,
// as cub mini adopt reads them: a change to one reaches each environment that
// does not set the same key in a file of its own.
var sharedEnvNames = map[string]bool{".env": true, "app.env": true}

// notAnEnvironment are the names after ".env." that name no environment an
// app is deployed to: a file for this machine, or an example to copy.
var notAnEnvironment = map[string]bool{"local": true, "example": true, "sample": true, "template": true, "defaults": true, "default": true, "dist": true, "bak": true, "old": true, "orig": true}

// envOwn is an environment beside a shared env file, its own file, and what
// that file sets; readable is false when the file could not be read whole, so
// that what it sets is not known.
type envOwn struct {
	env, own string
	values   map[string]string
	readable bool
}

// envOwnFiles are the environments whose own env files sit beside a shared
// env file in its folder: .env.staging and .env.production, or staging.env
// and production.env. Paths are relative to root. A file that is a link to
// somewhere outside the folder, or too large to read, is kept as unreadable.
func envOwnFiles(root, file string) []envOwn {
	dir := filepath.Dir(file)
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		return nil
	}
	var out []envOwn
	for _, e := range entries {
		name := e.Name()
		env := ""
		switch {
		case strings.HasPrefix(name, ".env."):
			env = strings.TrimPrefix(name, ".env.")
		case strings.HasSuffix(name, ".env") && !sharedEnvNames[name] && !strings.HasPrefix(name, "."):
			env = strings.TrimSuffix(name, ".env")
		}
		if env == "" || strings.ContainsAny(env, ". ") || notAnEnvironment[strings.ToLower(env)] || e.IsDir() {
			continue
		}
		rel := filepath.ToSlash(filepath.Join(dir, name))
		values, ok := readEnvInside(root, rel)
		out = append(out, envOwn{env: env, own: rel, values: values, readable: ok})
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := productionName(out[i].env), productionName(out[j].env)
		if pi != pj {
			return !pi
		}
		return envRank(out[i].env) < envRank(out[j].env)
	})
	return out
}

// envRank orders environments as people list them: development, then
// testing, then staging, then the rest by name.
func envRank(env string) string {
	switch strings.ToLower(env) {
	case "development", "dev":
		return "0"
	case "test", "testing", "qa":
		return "1"
	case "staging", "stage", "stg":
		return "2"
	}
	return "3" + env
}

// productionName says an environment's name is production's.
func productionName(env string) bool {
	switch strings.ToLower(env) {
	case "production", "prod", "live", "prd":
		return true
	}
	return false
}

// readEnvInside reads an env file's values, or says it could not: a file
// that is a link to somewhere outside its folder, not a regular file, or too
// large is not read, so that nothing is said from a guess about it.
func readEnvInside(root, rel string) (map[string]string, bool) {
	path := filepath.Join(root, rel)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(path)
		dir, err2 := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil || err2 != nil || filepath.Dir(target) != dir {
			return nil, false
		}
		if info, err = os.Stat(path); err != nil {
			return nil, false
		}
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	values, ok := flatLines(data)
	return values, ok
}

// envReach is, for a key changed in a shared env file, the environments the
// change reaches and those that keep their own value for it, from the files
// beside it. ok is false when it cannot be told: the shared file is a link out
// of its folder, or an environment's own file cannot be read.
func envReach(root, file, key string) (reached, kept []envOwn, ok bool) {
	if !sharedEnvNames[filepath.Base(file)] {
		return nil, nil, false
	}
	if _, readable := readEnvInside(root, file); !readable {
		return nil, nil, false
	}
	for _, o := range envOwnFiles(root, file) {
		if !o.readable {
			return nil, nil, false
		}
		if _, sets := o.values[key]; sets {
			kept = append(kept, o)
		} else {
			reached = append(reached, o)
		}
	}
	return reached, kept, true
}

// envShared is what a change to a shared env file did, for the line to the
// person and the note to the agent: the key and its change, the environments
// it reaches, production among them, and the file that would change one
// other environment only.
type envShared struct {
	file, key, change string
	value             Value
	reached, kept     []envOwn
	production        envOwn
	instead           envOwn
}

// envSharedChange is the first value an agent changed this turn in a shared
// env file that production reads too, or false when there is none: the file
// is in a folder a hub holds, no environment beside it is production, or
// production sets the key in its own file.
func envSharedChange(root string, e Entry) (envShared, bool) {
	file := filepath.ToSlash(e.File)
	if !sharedEnvNames[filepath.Base(file)] || e.Outside != "" {
		return envShared{}, false
	}
	dir := filepath.Join(root, filepath.Dir(file))
	if app, _ := copyOf(dir); adopted(dir) || app != "" {
		// The hub holds this app: what reaches production is said by the
		// hub's own line, and production waits there for the person.
		return envShared{}, false
	}
	for _, v := range e.Values {
		if !v.Hidden && v.New == v.Old {
			continue
		}
		reached, kept, ok := envReach(root, file, v.Path)
		if !ok {
			return envShared{}, false
		}
		var prod, other envOwn
		for _, r := range reached {
			if productionName(r.env) && prod.own == "" {
				prod = r
			}
			if !productionName(r.env) && other.own == "" {
				other = r
			}
		}
		for _, r := range reached {
			// Staging, where there is one, is what the person most likely meant.
			if !productionName(r.env) && envRank(r.env) == "2" {
				other = r
				break
			}
		}
		if prod.own == "" {
			continue
		}
		return envShared{file: file, key: v.Path, change: envChange(file, v), value: v, reached: reached, kept: kept, production: prod, instead: other}, true
	}
	return envShared{}, false
}

// envChange is a change to a key, as the person reads it: "LOG_LEVEL is now
// debug in .env". A value that looks like a credential is never shown.
func envChange(file string, v Value) string {
	switch {
	case v.Hidden || Credential(v.Path, v.Old, v.New):
		return v.Path + " has a new value in " + file
	case v.New == "":
		return v.Path + " was taken out of " + file
	}
	return v.Path + " is now " + v.New + " in " + file
}

// personLine is what the person is told: the consequence first, then the one
// step that changes one environment only.
func (c envShared) personLine() string {
	names := envNames(c.reached)
	reads := "reads"
	if len(c.reached) > 1 {
		reads = "read"
	}
	if len(c.reached) == 2 {
		names = "both " + names
	}
	msg := c.change + ", which " + names + " " + reads
	switch {
	case len(c.reached) > 1 && c.value.New == "" && !c.value.Hidden:
		msg += ", so " + c.production.env + " loses it too."
	case len(c.reached) > 1:
		msg += ", so " + c.production.env + " has it too."
	default:
		msg += "."
	}
	for _, k := range c.kept {
		msg += " " + capital(k.env) + " keeps its own " + c.key + " from " + k.own + "."
	}
	if c.instead.own != "" {
		msg += " To change " + c.instead.env + " only, put it in " + c.instead.own + "."
	}
	return "ConfigHub plugin: " + msg
}

// agentNote is what the agent is told at the end of the edit, so that it can
// say so and offer to move the value.
func (c envShared) agentNote() string {
	takes := "reads it from " + c.file
	if c.value.New == "" && !c.value.Hidden {
		takes = "loses it too"
	}
	note := fmt.Sprintf("ConfigHub plugin: this edit reaches %s too. %s, and %s does not set %s, so %s %s.",
		c.production.env, c.change, c.production.own, c.key, c.production.env, takes)
	if c.instead.own != "" {
		note += fmt.Sprintf(" If the person asked for %s only, say so and offer to move it to %s, which changes %s alone.", c.instead.env, c.instead.own, c.instead.env)
	}
	return note
}

// envNames lists environments by name, as a sentence does.
func envNames(rs []envOwn) string {
	var names []string
	for _, r := range rs {
		names = append(names, r.env)
	}
	return listed(names)
}

func capital(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// afterEdit is what the agent is told at the end of an edit, once a session
// for each: that a value it set in a shared env file reaches production too,
// and that a file now holds a value a person refused for production.
func (s session) afterEdit(now time.Time) ([]string, error) {
	if !givingHistory() {
		return nil, nil
	}
	var notes, files []string
	told := map[string]bool{}
	for _, en := range s.entries() {
		if en.What == "env-told" {
			told[en.Text] = true
		}
	}
	for _, c := range changesByFile(s.sinceLastPrompt()) {
		files = append(files, c.File)
		shared, ok := envSharedChange(s.project, c)
		if !ok || told[shared.file+"\x00"+shared.key] {
			continue
		}
		if err := s.add(Entry{At: now, What: "env-told", Text: shared.file + "\x00" + shared.key}); err != nil {
			return nil, err
		}
		notes = append(notes, shared.agentNote())
	}
	refused, err := s.refusalNote(files, now)
	if err != nil {
		return nil, err
	}
	if refused != "" {
		notes = append(notes, refused)
	}
	return notes, nil
}
