package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// A tip is a line for the person, at the end of a turn in which a problem
// that confighub mini solves came up. It is a hook's systemMessage, which
// Claude Code shows the person and does not give the model: the agent is told
// nothing, and asked to do nothing differently. Each kind is shown at most
// once a week for a project, and CUB_MINI_TIPS=0 turns them off.

const tipEvery = 7 * 24 * time.Hour

// firstTipKey is the key, among a folder's tips, of when it had its first.
const firstTipKey = "first-seen"

const installURL = "https://github.com/confighubai/confighub-mini-plugin/blob/main/docs/install-mini.md"

func tipsOn() bool { return os.Getenv("CUB_MINI_TIPS") != "0" }

func tipsPath(project string) string { return filepath.Join(Dir(), key(project), "tips.json") }

// readTips is when each line was last shown for a project, by its kind, or
// by its kind and the file or value it was about.
func readTips(project string) map[string]time.Time {
	shown := map[string]time.Time{}
	if b, err := os.ReadFile(tipsPath(project)); err == nil {
		_ = json.Unmarshal(b, &shown)
	}
	return shown
}

func writeTips(project string, shown map[string]time.Time) {
	if b, err := json.Marshal(shown); err == nil {
		_ = os.MkdirAll(filepath.Dir(tipsPath(project)), 0o700)
		_ = os.WriteFile(tipsPath(project), b, 0o600)
	}
}

// tip writes the turn's tip, if there is one and it is due.
func (s session) tip(now time.Time, out io.Writer) error {
	if !tipsOn() || hubSuggestionsOff(s.project) {
		return nil
	}
	kind, line := s.tipForTurn()
	if kind == "" {
		return nil
	}
	if os.Getenv("CUB_MINI_FILE_SYNC") == "1" && adopted(s.project) && (kind == "day2" || kind == "replaced" || kind == "app-settings") {
		// The file hook reports success or failure from the native write.
		// The older local-only advice would contradict that observed result.
		return nil
	}
	shown := readTips(s.project)
	if last, ok := shown[kind]; ok && now.Sub(last) < tipEvery {
		countTip(kind, false, now)
		return nil
	}
	if !offerDue(shown) {
		countTip(kind, false, now)
		return nil
	}
	// With no hub of the person's own, every offer of one waits a week from
	// the first moment a folder had for one: a person who has not yet seen the
	// record do anything reads it as an advertisement, whatever the moment. A
	// cub on PATH is not a hub: it may be ConfigHub's own, with no hub here.
	// An app a hub holds is a hub of the person's own, whether it is the
	// project or a service in a folder below it: the day-two line is only ever
	// about such an app.
	held := adopted(s.project) || kind == "day2"
	first, ok := shown[firstTipKey]
	if !ok {
		first = now
		shown[firstTipKey] = now
	}
	if !miniInstalled() && !held && now.Sub(first) < tipEvery {
		countTip(kind, false, now)
		writeTips(s.project, shown)
		return nil
	}
	countTip(kind, true, now)
	shown[kind] = now
	shown[offeredKey] = now
	writeTips(s.project, shown)
	if err := s.add(Entry{At: now, What: "tip", Text: kind}); err != nil {
		return err
	}
	// What happened comes first, in the plugin's name; the hub that would
	// have helped is one short step after it.
	// What the install does for the person's own settings, in their words:
	// offered as "a hub", nobody in the first week-two run took it, since
	// "hub" and "approval" meant nothing to a person working alone.
	msg := "ConfigHub plugin: " + line + " /confighub:staging keeps a staging and a production copy of these settings on this machine; staging takes your agents' changes at once, production only when you say so. (CUB_MINI_TIPS=0 for none.)"
	if (next[kind] && installedCub() != "") || held || kind == "app-like" {
		// confighub mini is here already: the line names the next step itself.
		msg = "ConfigHub plugin: " + line + " (CUB_MINI_TIPS=0 for none.)"
	}
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": msg})
}

// firstRecord tells the person, once on this machine, at the end of the first
// turn in which an agent changed configuration, that the change was recorded
// and what that gives them. Without it the record is kept but unseen until a
// later agent mentions it.
func (s session) firstRecord(now time.Time, out io.Writer) error {
	if !tipsOn() {
		return nil
	}
	if os.Getenv("CUB_MINI_FILE_SYNC") == "1" && adopted(s.project) {
		return nil // the file hook already gave the action's observed outcome
	}
	told := filepath.Join(Dir(), "first-record-told")
	if _, err := os.Stat(told); err == nil {
		return nil
	}
	changed := s.changedSincePrompt()
	if len(changed) == 0 {
		return nil
	}
	_ = os.MkdirAll(Dir(), 0o700)
	if err := os.WriteFile(told, []byte(now.Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	vals := s.valuesSincePrompt()
	// The example is a value changed from something to something, where
	// there is one: "replicas 2 → 4" says more than a new key.
	c := changed[0]
	for _, x := range changed {
		if v := vals[x]; x.path != "" && len(v) >= 2 && v[0] != "" && v[len(v)-1] != "" {
			c = x
			break
		}
	}
	what := c.file
	if c.path != "" {
		what = c.file + " " + shortPath(c.path)
		if v := vals[c]; len(v) >= 2 && !s.hiddenSincePrompt(c) {
			if v[0] == "" {
				what += " set to " + show(v[len(v)-1])
			} else {
				what += " " + show(v[0]) + " → " + show(v[len(v)-1])
			}
		}
	}
	if c.file == onTheCluster {
		// A value set in a service is not on a cluster, and "cluster" meant
		// nothing to the people whose production is a service.
		place := servicePlace(c.path)
		if place == "" {
			place = "on the cluster"
		}
		what = shortPath(c.path) + ", " + place
	}
	if n := len(changed) - 1; n > 0 {
		what += fmt.Sprintf(", and %d more", n)
	}
	countTip("first-record", true, now)
	if err := s.add(Entry{At: now, What: "tip", Text: "first-record"}); err != nil {
		return err
	}
	msg := "ConfigHub plugin: recorded " + what + "."
	entries := s.entries()
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].What == "prompt" {
			if request := firstSentence(s.clean(entries[i].Text), 160); request != "" {
				msg += fmt.Sprintf(" You asked %q", request)
			}
			break
		}
	}
	msg += " Type /confighub:help to see previews, prod gates, env sharing & OCI bundles (CUB_MINI_TIPS=0 for none)."
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": msg})
}

// shortPath is a value's name as a person reads it: replicas for
// Deployment/api/spec.replicas, LOG_LEVEL for an env file's key.
func shortPath(path string) string { return lastKey(path) }

// lastKey is the last part of a value's name, as a person would type it: what
// follows the last dot or slash outside quotes, with the quotes taken off, so
// that functions."app/api/**".maxDuration is maxDuration and
// labels."app.kubernetes.io/version" is app.kubernetes.io/version.
func lastKey(path string) string {
	start, quoted, escaped := 0, false, false
	for i, r := range path {
		switch {
		case escaped:
			escaped = false
		case r == '\\' && quoted:
			escaped = true
		case r == '"':
			quoted = !quoted
		case (r == '.' || r == '/') && !quoted:
			start = i + 1
		}
	}
	last := path[start:]
	if len(last) >= 2 && last[0] == '"' && last[len(last)-1] == '"' {
		last = strings.ReplaceAll(strings.ReplaceAll(last[1:len(last)-1], `\"`, `"`), `\\`, `\`)
	}
	return last
}

// hiddenSincePrompt says the value is a credential, whose values are not kept.
func (s session) hiddenSincePrompt(c changed) bool {
	for _, e := range s.sinceLastPrompt() {
		for _, v := range e.Values {
			if v.Path == c.path && v.Hidden && (e.File == c.file || c.file == onTheCluster) {
				return true
			}
		}
	}
	return false
}

// next are the kinds of tip whose line names the step to take once confighub
// mini is installed, rather than only what it would keep.
var next = map[string]bool{"production": true, "app-settings": true, "day2": true, "app-like": true}

// installedCub is the cub to name in a tip: the one on PATH, else the newest
// installed by cub mini get or /confighub:staging, written from the home folder; or "" if
// there is none.
func installedCub() string {
	if p, err := exec.LookPath("cub"); err == nil && p != "" {
		return "cub"
	}
	return miniPath()
}

// miniInstalled says cub mini get, /confighub:staging, or the install steps, put a
// confighub mini on this machine, whatever is on PATH.
func miniInstalled() bool { return miniPath() != "" }

// miniPath is the newest cub that cub mini get or /confighub:staging installed, written
// from the home folder, or "" if there is none.
func miniPath() string {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".confighub")
	}
	found, _ := filepath.Glob(filepath.Join(cfg, "mini", "confighub-mini-*", "bin", "cub"))
	if len(found) == 0 {
		return ""
	}
	sort.Strings(found)
	p := found[len(found)-1]
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+string(filepath.Separator)) {
		p = "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// adopted says a folder is an app a hub holds already: cub mini adopt leaves
// a note of it there.
func adopted(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, AdoptedFile)); err == nil {
		return true
	}
	_, kept := readNote(OutsideNote(dir))
	return kept
}

// AdoptedFile is the note cub mini adopt leaves in a folder it made an app of.
const AdoptedFile = ".confighub-app"

// copiesDir is the folder cub mini copies leaves beside the copies it writes,
// DIR/COPY/app.env; its file "app" names the app. It is promote.CopiesDir.
const copiesDir = ".confighub-copies"

// copyOf says which app and copy a folder written by cub mini copies holds,
// as DIR/COPY, or "" when it is no such folder.
func copyOf(dir string) (app, copy string) {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(dir), copiesDir, "app"))
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(string(b)), filepath.Base(dir)
}

var (
	appSettingFiles = map[string]bool{".env": true, "app.env": true, ".env.example": true, ".env.local": true, ".env.development": true, ".env.production": true,
		"docker-compose.yml": true, "docker-compose.yaml": true, "compose.yml": true, "compose.yaml": true}
	settingKey = regexp.MustCompile(`(?m)^\s*(?:export\s+)?([A-Z][A-Z0-9_]*)\s*=`)
)

// productionPath says a path is one production reads: a word in it is prod or
// production, and not pre-prod or non-prod, or a folder or file is named live,
// as in k8s/live/api.yaml, but not live-reload.json.
func productionPath(path string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for i, part := range parts {
		name := part
		if i == len(parts)-1 {
			name = strings.TrimSuffix(part, filepath.Ext(part))
		}
		if strings.EqualFold(name, "live") {
			return true
		}
		words := strings.FieldsFunc(strings.ToLower(part), func(r rune) bool { return r == '.' || r == '_' || r == '-' })
		for j, w := range words {
			if (w == "prod" || w == "production") && (j == 0 || words[j-1] != "pre" && words[j-1] != "non") {
				return true
			}
		}
	}
	return false
}

// adoptCommand is the command that makes the app in dir an app with staging
// and live, from the project's folder.
func (s session) adoptCommand(dir string) string {
	rel, err := filepath.Rel(s.project, dir)
	if err != nil || rel == "" {
		rel = "."
	}
	cub := installedCub()
	if cub == "" {
		cub = "cub"
	}
	return cub + " repo adopt " + rel
}

// folderArg names dir after a slash command, as a folder of the project, or
// nothing for the project's own folder, where the command is typed.
func (s session) folderArg(dir string) string {
	rel, err := filepath.Rel(s.project, dir)
	if err != nil || rel == "" || rel == "." {
		return ""
	}
	return " " + rel
}

// appSettingsTip is the line for a turn that wrote an app's settings file in a
// folder no hub holds yet: the app could have a staging copy with them now,
// and a live copy behind the person's approval.
func (s session) appSettingsTip(turn []Entry) (string, string) {
	for _, e := range turn {
		if e.What != "change" || e.Outside != "" || !appSettingFiles[filepath.Base(e.File)] {
			continue
		}
		path := filepath.Join(s.project, e.File)
		dir := filepath.Dir(path)
		if app, _ := copyOf(dir); adopted(dir) || app != "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > maxFile {
			continue
		}
		var keys []string
		for _, m := range settingKey.FindAllStringSubmatch(string(data), -1) {
			keys = append(keys, m[1])
		}
		which := "its settings"
		switch {
		case len(keys) > 3:
			which = fmt.Sprintf("%s, %s and %d more", keys[0], keys[1], len(keys)-2)
		case len(keys) > 0:
			which = strings.Join(keys, ", ")
		}
		// A second app that starts like one the hub holds is made from that one,
		// so that what the two share is changed in one place.
		if like := s.adoptedLike(dir, keys); like != "" {
			return "app-like", fmt.Sprintf("This app reads %s from %s, as %s does. /confighub:start-from %s%s makes it from %s: it keeps its own values and takes what %s changes next, with staging now and production once you approve.", which, e.File, like, like, s.folderArg(dir), like, like)
		}
		if installedCub() == "" {
			return "app-settings", fmt.Sprintf("This app reads %s from %s. With confighub mini, agents propose changes to these settings for the copy that runs, and each waits for your approval.", which, e.File)
		}
		return "app-settings", fmt.Sprintf("This app reads %s from %s. /confighub:staging%s gives it a staging copy with these settings now, and a production copy that takes them only once you approve.", which, e.File, s.folderArg(dir))
	}
	return "", ""
}

// adoptedLike is the app a hub holds, in another folder of this project, whose
// settings files name at least half of keys, and two or more; or "" if none
// does. Only a few levels and a few thousand entries are looked through, so
// that the end of a turn stays quick.
func (s session) adoptedLike(dir string, keys []string) string {
	if len(keys) < 2 {
		return ""
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	best, bestShared, seen := "", 0, 0
	root := filepath.Clean(s.project)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if seen++; err != nil || seen > 5000 {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			return nil
		}
		if rel, _ := filepath.Rel(root, path); strings.Count(rel, string(filepath.Separator)) >= 3 ||
			(path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "vendor")) {
			return filepath.SkipDir
		}
		if path == dir || !adopted(path) {
			return nil
		}
		app := AdoptedName(path)
		if app == "" {
			return nil
		}
		shared := map[string]bool{}
		for f := range appSettingFiles {
			data, err := os.ReadFile(filepath.Join(path, f))
			if err != nil || len(data) > maxFile {
				continue
			}
			for _, m := range settingKey.FindAllStringSubmatch(string(data), -1) {
				if want[m[1]] {
					shared[m[1]] = true
				}
			}
		}
		if len(shared) >= 2 && 2*len(shared) >= len(keys) && len(shared) > bestShared {
			best, bestShared = app, len(shared)
		}
		return nil
	})
	return best
}

// dayTwoTip is the line for a turn that changed the settings file of an app a
// hub holds: the change is on this machine only, and the hub's copies do not
// have it until it is set there.
func (s session) dayTwoTip(turn []Entry) (string, string) {
	for _, e := range turn {
		if e.What != "change" || e.Outside != "" || !appSettingFiles[filepath.Base(e.File)] {
			continue
		}
		if app, copy := copyOf(filepath.Join(s.project, filepath.Dir(e.File))); app != "" {
			for _, v := range e.Values {
				if v.Hidden || v.New == v.Old || v.New == "" {
					continue
				}
				key := v.Path[strings.LastIndex(v.Path, "/")+1:]
				cub := installedCub()
				if cub == "" {
					cub = "cub"
				}
				rel := filepath.Dir(filepath.Dir(e.File))
				takes := "makes it " + copy + "'s own now"
				if copy == "live" {
					takes = "puts it on the base, waiting for your approval before live has it"
				}
				return "day2", fmt.Sprintf("%s is now %s in %s, on this machine only: %s's %s in the hub does not have it. In a terminal, %s mini copies %s --from %s --change-desc WHY %s.",
					key, show(v.New), e.File, app, copy, cub, app, rel, takes)
			}
			continue
		}
		name := AdoptedName(filepath.Join(s.project, filepath.Dir(e.File)))
		if name == "" {
			continue
		}
		for _, v := range e.Values {
			if v.Hidden || v.New == v.Old || v.New == "" {
				continue
			}
			key := v.Path[strings.LastIndex(v.Path, "/")+1:]
			cub := installedCub()
			if cub == "" {
				cub = "cub"
			}
			return "day2", fmt.Sprintf("%s is now %s in %s, on this machine only: the hub's copies of %s do not have it. In a terminal, %s mini set %s %s=%s --variant staging --change-desc WHY gives staging it now; for live, set it with --variant base, and cub mini waiting shows it for your approval.",
				key, show(v.New), e.File, name, cub, name, key, v.New)
		}
	}
	return "", ""
}

// productionTip is the line for a turn that changed a value in a file whose
// path names production, where nothing waits for anyone to approve it.
func (s session) productionTip(turn []Entry) (string, string) {
	for _, e := range turn {
		if e.What != "change" || e.Outside != "" || !productionPath(e.File) {
			continue
		}
		dir := filepath.Dir(filepath.Join(s.project, e.File))
		if adopted(dir) {
			continue
		}
		for _, v := range e.Values {
			if v.Hidden || v.New == v.Old {
				continue
			}
			lead := "In a terminal, "
			if installedCub() == "" {
				lead = "With confighub mini, "
			}
			step := s.adoptCommand(dir) + " gives this app a live copy that takes a change only once you approve it, and a staging copy that takes it at once."
			if !appSettingFiles[filepath.Base(e.File)] {
				cub := installedCub()
				if cub == "" {
					cub = "cub"
				}
				rel, _ := filepath.Rel(s.project, dir)
				step = fmt.Sprintf("%s mini upload %s --variant live, then %s mini require-approval %s --variant live, makes the next change to it wait for your approval.", cub, rel, cub, filepath.Base(dir))
			}
			return "production", fmt.Sprintf("%s in %s is now %s: a change to what production runs, and nothing asked anyone before it. %s%s", v.Path, e.File, show(v.New), lead, step)
		}
	}
	return "", ""
}

// tipForTurn is the kind and the line for what came up since the last request,
// the most telling first: two changes that disagreed, a value in a file that an
// earlier session set for a reason, a value on the cluster that a file sets
// otherwise, a value set with helm --set.
func (s session) tipForTurn() (string, string) {
	var turn []Entry
	for _, e := range s.entries() {
		if e.What == "prompt" {
			turn = nil
			continue
		}
		turn = append(turn, e)
	}
	for _, e := range turn {
		if e.What == "history" && (strings.HasPrefix(e.File, "before:") || strings.HasPrefix(e.File, "live:")) {
			return "disagreed", "Two changes disagreed about a value on the cluster this turn. confighub mini keeps each value with its reason, and who may change it."
		}
	}
	if kind, line := s.replacedTip(turn); kind != "" {
		return kind, line
	}
	if kind, line := s.dayTwoTip(turn); kind != "" {
		return kind, line
	}
	if kind, line := s.productionTip(turn); kind != "" {
		return kind, line
	}
	if kind, line := s.appSettingsTip(turn); kind != "" {
		return kind, line
	}
	var direct []Entry
	for _, e := range turn {
		if e.What == "command" && e.Command != nil && e.Command.Changes && !e.Command.Failed && len(e.Command.Values) > 0 {
			direct = append(direct, e)
		}
	}
	if len(direct) == 0 {
		return "", ""
	}
	for _, f := range manifestFiles(s.project) {
		data, err := os.ReadFile(filepath.Join(s.project, f))
		if err != nil || len(data) > maxFile {
			continue
		}
		values, ok := Flat(f, data)
		if !ok {
			continue
		}
		if u := undosOnCluster(values, []string{filepath.Base(s.dir)}, [][]Entry{direct}); len(u) > 0 {
			return "cluster-only", fmt.Sprintf("%s was set to %s on the cluster, and %s still says %s, so the next deploy from it puts it back. confighub mini keeps a value like this, with its reason, through deploys and upgrades.",
				u[0].path, u[0].set, f, u[0].value)
		}
	}
	for _, e := range direct {
		if e.Command.Tool != "helm" {
			continue
		}
		for _, v := range e.Command.Values {
			if strings.HasPrefix(v.Path, "Release/") && !v.Hidden {
				name := v.Path[strings.LastIndex(v.Path, "/")+1:]
				return "helm-set", fmt.Sprintf("%s=%s was set with helm --set and is in no values file, so a later helm upgrade without it drops it. confighub mini keeps it through the chart's next version.", name, v.New)
			}
		}
	}
	return "", ""
}

// manifestFiles are the YAML files of the project, a bounded number, relative
// to it.
func manifestFiles(project string) []string {
	var out []string
	_ = filepath.Walk(project, func(path string, info os.FileInfo, err error) error {
		if err != nil || len(out) >= 500 {
			return filepath.SkipDir
		}
		if info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules" || info.Name() == "vendor") {
			return filepath.SkipDir
		}
		if !info.IsDir() && (strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
			if rel, err := filepath.Rel(project, path); err == nil {
				out = append(out, rel)
			}
		}
		return nil
	})
	return out
}

// replacedTip is the line for a value this turn changed in a file that an
// earlier session had set, for a reason it gave or a request it was given:
// Git will keep only the new value, and nothing in it says why the old one
// was set. This is the most common way a plugin user loses a value.
func (s session) replacedTip(turn []Entry) (string, string) {
	changed := map[string]Value{}
	var order []string
	for _, e := range turn {
		if e.What != "change" || e.Outside != "" {
			continue
		}
		for _, v := range e.Values {
			if v.Hidden {
				continue
			}
			k := e.File + "\x00" + v.Path
			if c, ok := changed[k]; ok {
				c.New = v.New
				changed[k] = c
				continue
			}
			changed[k] = v
			order = append(order, k)
		}
	}
	if len(order) == 0 {
		return "", ""
	}
	this := filepath.Base(s.dir)
	var ids []string
	var sets [][]Entry
	for _, r := range records(s.project, false) {
		if r.id == this || strings.HasPrefix(r.id, this+",") {
			continue
		}
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	_, byValue := valueHistory(ids, sets, func(file, path string) bool {
		_, ok := changed[file+"\x00"+path]
		return ok
	})
	for _, k := range order {
		v, hits := changed[k], byValue[k]
		if len(hits) == 0 || v.New == v.Old {
			continue
		}
		h := hits[len(hits)-1]
		if h.hidden || h.outside != "" || h.new != v.Old {
			continue
		}
		because := ""
		switch {
		case h.why != "":
			because = fmt.Sprintf("because: %q", strings.TrimRight(clipLine(wholeLine(h.why), 120), ".;: "))
		case h.asked != "":
			because = fmt.Sprintf("when asked: %q", strings.TrimRight(clipLine(wholeLine(h.asked), 120), ".;: "))
		default:
			continue
		}
		file, path, _ := strings.Cut(k, "\x00")
		return "replaced", fmt.Sprintf("%s in %s is now %s. An earlier agent session set it to %s, %s. Git keeps only the latest value, and not why; confighub mini keeps each value with its reason, and who may change it.",
			path, file, show(v.New), show(v.Old), because)
	}
	return "", ""
}

// severalSetIt says whether more than one session changed one of these
// values: the case where Git keeps only the last, and a hub keeps them all.
func severalSetIt(byValue map[string][]hit, byCommand map[string][]commandHit) bool {
	for _, hits := range byValue {
		seen := map[string]bool{}
		for _, h := range hits {
			seen[h.session] = true
		}
		if len(seen) > 1 {
			return true
		}
	}
	for _, hits := range byCommand {
		seen := map[string]bool{}
		for _, h := range hits {
			seen[h.session] = true
		}
		if len(seen) > 1 {
			return true
		}
	}
	return false
}

// hubLine is the line under why and the review when a value was set more than
// once: what a hub keeps that Git does not. Not shown with CUB_MINI_TIPS=0, or
// to someone already keeping changes in a hub.
func hubLine(markdown bool) string {
	if !tipsOn() || keepingInHub() {
		return ""
	}
	if markdown {
		return "_Git keeps only the latest of these values, and not why. confighub mini keeps each one with its reason, and who may change it: [how to install it](" + installURL + "), or `/confighub:staging` in Claude Code. `CUB_MINI_TIPS=0` turns this line off._"
	}
	return "Git keeps only the latest of these values, and not why. confighub mini keeps each one with its reason, and who may change it. In Claude Code, type /confighub:staging in the app's folder (or see " + installURL + "). CUB_MINI_TIPS=0 turns this line off."
}

// The plugin's offers, of a hub (/confighub:staging, connecting one) and of an
// agent's own key (require-approval), follow three rules. An offer comes only
// when something just happened that a hub would have prevented or explained,
// such as an agent changing a value production also reads; never as a line
// after an answer about something else; and once in a project, until the
// person shows interest. Simulated persons shown an offer after every answer,
// whatever it was about, found it in their way more than anything the agent
// did, and rewording it did not change that.
const (
	offeredKey  = "offered"
	interestKey = "interest"
)

// offerDue says no offer was made in the project yet, or the person showed
// interest since the last one.
func offerDue(shown map[string]time.Time) bool {
	last, ok := shown[offeredKey]
	if !ok {
		return true
	}
	interest, ok := shown[interestKey]
	return ok && interest.After(last)
}

// interested is a prompt in which the person asks about what an offer was
// for: ConfigHub, a hub, approvals or an agent's own key.
var interested = regexp.MustCompile(`(?i)confighub|/confighub:|\bhubs?\b|install-mini|require-approval|approv|agent key|key of its own`)

// noteInterest keeps that the person asked, in their own words, about what an
// offer was for, so that the next offer that is due may come.
func noteInterest(project, prompt string, now time.Time) {
	if !interested.MatchString(prompt) {
		return
	}
	shown := readTips(project)
	shown[interestKey] = now
	writeTips(project, shown)
}

// offerOnce makes one offer, in a line of its own kind, under the rules
// above: it says whether it may be made now, and if so marks it made.
func offerOnce(project string, now time.Time) bool {
	if !tipsOn() || hubSuggestionsOff(project) {
		return false
	}
	shown := readTips(project)
	if !offerDue(shown) {
		return false
	}
	shown[offeredKey] = now
	writeTips(project, shown)
	return true
}
