package promote

import (
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// gitChange is one value someone changed in Git: in which object, at which
// path, from what to what, and the commit that says why.
type gitChange struct {
	Component, Unit, File, Object, Type, Path string
	From, To                                  any
	Commit, Author, Subject                   string
}

// object identity, as Kubernetes has it: apiVersion, kind, namespace, name.
func identity(doc map[string]any) (typ, id string) {
	apiVersion, _ := doc["apiVersion"].(string)
	kind, _ := doc["kind"].(string)
	meta, _ := doc["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	ns, _ := meta["namespace"].(string)
	if ns != "" {
		name = ns + "/" + name
	}
	return apiVersion + "/" + kind, apiVersion + "/" + kind + " " + name
}

// leaves flattens a document into its values by path, in the syntax cub's
// path functions take: a dot in a key is written ~1, a list element by its
// position.
func leaves(v any, path string, out map[string]any) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			k = strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), ".", "~1")
			p := k
			if path != "" {
				p = path + "." + k
			}
			leaves(x, p, out)
		}
	case []any:
		for i, x := range t {
			leaves(x, path+"."+strconv.Itoa(i), out)
		}
	default:
		out[path] = v
	}
}

func objectsIn(data []byte) (map[string]map[string]any, error) {
	docs, err := documents(data)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, d := range docs {
		// ConfigHub never takes in a rendered Secret, so one in Git is not
		// the hub's to change.
		if d["kind"] == "Secret" {
			continue
		}
		_, id := identity(d)
		out[id] = d
	}
	return out, nil
}

func git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(ee.Stderr)))
		}
		return "", err
	}
	return string(out), nil
}

// FromGit is cub mini copy --from-git DIR --variant V --since COMMIT: what
// people committed to Git since the hub last wrote there, taken into the
// variant, each value set with cub mini set and the commit's message as its
// reason. A change is read from Git alone, the files at COMMIT against the
// files now, so that nothing the hub did to them looks like someone's change.
// It refuses an object added or removed in Git, a value taken out, and a value
// the variant changed too since COMMIT, naming each, and changes nothing then.
func FromGit(cub, dir, variant, since string, components []string, dry bool) error {
	if variant == "" {
		return fmt.Errorf("say which copy: cub mini copy --from-git DIR --variant VARIANT [--since COMMIT]")
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
	if dirty, err := git(dir, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	} else if strings.TrimSpace(dirty) != "" {
		return fmt.Errorf("%s has changes not committed; only what is committed is taken in, with its commit as the reason. Commit them first", dir)
	}
	head, err := git(dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return err
	}
	head = strings.TrimSpace(head)
	full, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	full = strings.TrimSpace(full)
	covered := coveredSpaces(c, dir, variant, components)
	if since == "" {
		if since, err = recordedCommit(c, covered); err != nil {
			return err
		}
	}
	// What was taken in, or found to need nothing, is recorded on each Space,
	// so that next time the commit need not be given.
	mark := func() error {
		for _, space := range covered {
			if _, err := c.Run("space", "update", "--patch", space, "--annotation", gitCommitKey+"="+full); err != nil {
				return hubError(err)
			}
		}
		return nil
	}
	if _, err := git(dir, "rev-parse", "--verify", since+"^{commit}"); err != nil {
		return err
	}
	files, err := git(dir, "diff", "--name-only", since, "HEAD")
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, c := range components {
		wanted[c] = true
	}
	// Each folder at the top of DIR is a Component, named as it is or as
	// COMPONENT-VARIANT, the way cub mini copy --to-dir writes it.
	byFolder := map[string][]string{}
	for _, f := range strings.Fields(files) {
		folder, _, ok := strings.Cut(f, "/")
		if !ok || !(strings.HasSuffix(f, ".yaml") || strings.HasSuffix(f, ".yml")) {
			continue
		}
		component := strings.TrimSuffix(folder, "-"+variant)
		if len(wanted) > 0 && !wanted[component] {
			continue
		}
		byFolder[component] = append(byFolder[component], f)
	}
	if len(byFolder) == 0 {
		short, _ := git(dir, "rev-parse", "--short", since)
		fmt.Printf("Nothing to take in: no configuration in %s changed between %s and %s.\n", dir, strings.TrimSpace(short), head)
		if dry {
			return nil
		}
		return mark()
	}
	var changes []gitChange
	var refused []string
	var names []string
	for component := range byFolder {
		names = append(names, component)
	}
	sort.Strings(names)
	for _, component := range names {
		space := component + "-" + variant
		units, err := rows(c, "unit", "list", "--space", space)
		if err != nil {
			return fmt.Errorf("%s: %w", space, err)
		}
		hub := map[string]map[string]any{}
		unitOf := map[string]string{}
		for _, r := range units {
			slug := cubclient.String(object(r, "Unit"), "Slug")
			data, err := c.Run("unit", "data", slug, "--space", space)
			if err != nil {
				return hubError(err)
			}
			objs, err := objectsIn(data)
			if err != nil {
				continue
			}
			for id, o := range objs {
				hub[id], unitOf[id] = o, slug
			}
		}
		for _, f := range byFolder[component] {
			before, after := map[string]map[string]any{}, map[string]map[string]any{}
			if old, err := git(dir, "show", since+":"+f); err == nil {
				if before, err = objectsIn([]byte(old)); err != nil {
					return fmt.Errorf("%s at %s: %w", f, since, err)
				}
			}
			if now, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
				if after, err = objectsIn(now); err != nil {
					return fmt.Errorf("%s: %w", f, err)
				}
			}
			history := fileHistory(dir, since, f)
			parts := history.latest()
			for id, o := range after {
				typ, _ := identity(o)
				was, existed := before[id]
				if !existed {
					// An object can move between files; it is new only if it is
					// new to the hub's copy too.
					if _, held := hub[id]; !held {
						refused = append(refused, fmt.Sprintf("%s: %s is new in Git (%s, commit %s); upload it to say which layer it belongs to", space, id, f, parts[0]))
					}
					continue
				}
				old, now := map[string]any{}, map[string]any{}
				leaves(was, "", old)
				leaves(o, "", now)
				held := map[string]any{}
				if h, ok := hub[id]; ok {
					leaves(h, "", held)
				} else {
					refused = append(refused, fmt.Sprintf("%s: %s is in Git and not in the hub's copy", space, id))
					continue
				}
				paths := make([]string, 0, len(now))
				for p := range now {
					paths = append(paths, p)
				}
				sort.Strings(paths)
				for _, p := range paths {
					if fmt.Sprint(old[p]) == fmt.Sprint(now[p]) {
						continue
					}
					if fmt.Sprint(held[p]) == fmt.Sprint(now[p]) {
						continue // the hub has it already
					}
					if _, was := old[p]; was && fmt.Sprint(held[p]) != fmt.Sprint(old[p]) {
						refused = append(refused, fmt.Sprintf("%s: %s %s was changed in Git (%v → %v, commit %s) and in the hub (now %v); say which stands with cub mini set", space, id, p, old[p], now[p], parts[0], held[p]))
						continue
					}
					by := history.changed(id, p, old[p])
					changes = append(changes, gitChange{component, unitOf[id], f, id, typ, p, old[p], now[p], by[0], by[1], by[2]})
				}
				for p := range old {
					if _, still := now[p]; !still {
						refused = append(refused, fmt.Sprintf("%s: %s %s was taken out in Git (commit %s); a value taken out is not taken in yet", space, id, p, parts[0]))
					}
				}
			}
			for id := range before {
				if _, still := after[id]; !still {
					if _, elsewhere := hubFiles(dir, byFolder[component], id); !elsewhere {
						refused = append(refused, fmt.Sprintf("%s: %s was removed in Git (%s, commit %s); delete it in the hub to say so", space, id, f, parts[0]))
					}
				}
			}
		}
	}
	for _, ch := range changes {
		fmt.Printf("  %-22s %s %s: %v → %v   %s (commit %s, by %s)\n", ch.Component, ch.Object, ch.Path, ch.From, ch.To, ch.Subject, ch.Commit, ch.Author)
	}
	if len(refused) > 0 {
		fmt.Println("\nNot taken in:")
		for _, r := range refused {
			fmt.Println("  " + r)
		}
		return fmt.Errorf("nothing was changed: %s in Git cannot be taken in as %s", words.Count(len(refused), "change"), words.Agree(len(refused), "it is", "they are"))
	}
	if len(changes) == 0 {
		fmt.Printf("Nothing to take in: the hub's copy already has what %s has.\n", head)
		if dry {
			return nil
		}
		return mark()
	}
	for _, ch := range changes {
		if _, ok := ch.To.(float64); ok {
			return fmt.Errorf("nothing was changed: %s %s is a number with a fraction, which cub's path functions do not set; set it with cub mini set", ch.Object, ch.Path)
		}
	}
	if dry {
		fmt.Printf("\n%s would be set in the hub's copy. Nothing has been changed.\n", words.Count(len(changes), "value"))
		return nil
	}
	for _, ch := range changes {
		fn := "set-string-path"
		switch ch.To.(type) {
		case int, int64:
			fn = "set-int-path"
		case bool:
			fn = "set-bool-path"
		}
		reason := fmt.Sprintf("%s (Git, commit %s, by %s)", ch.Subject, ch.Commit, ch.Author)
		args := []string{ch.Component, fn, ch.Type, ch.Path, fmt.Sprint(ch.To), "--variant", variant, "--unit", ch.Unit, "--change-desc", reason}
		if err := Set(cub, args); err != nil {
			return fmt.Errorf("%s %s: %w", ch.Object, ch.Path, err)
		}
	}
	if err := mark(); err != nil {
		return err
	}
	fmt.Printf("\nTaken in from %s up to %s: %s, each with its commit's reason. The commit is recorded on the copy, so next time --since can be left out.\n", dir, head, words.Count(len(changes), "value"))
	return nil
}

// commits are the commits since a point that touched one file, oldest first,
// each with the file's objects as that commit left them.
type commits struct {
	list  [][3]string // hash, author, subject
	state []map[string]map[string]any
}

func fileHistory(dir, since, file string) commits {
	var h commits
	log, _ := git(dir, "log", "--reverse", "--format=%h%x09%an%x09%s", since+"..HEAD", "--", file)
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		objs := map[string]map[string]any{}
		if data, err := git(dir, "show", parts[0]+":"+file); err == nil {
			objs, _ = objectsIn([]byte(data))
		}
		h.list = append(h.list, [3]string{parts[0], parts[1], parts[2]})
		h.state = append(h.state, objs)
	}
	return h
}

func (h commits) latest() [3]string {
	if len(h.list) == 0 {
		return [3]string{}
	}
	return h.list[len(h.list)-1]
}

// changed names the last commit that changed a value: the one whose value
// differs from the one before it, starting from the value at the point since.
func (h commits) changed(id, path string, from any) [3]string {
	by, prev := h.latest(), fmt.Sprint(from)
	for i, objs := range h.state {
		values := map[string]any{}
		if o, ok := objs[id]; ok {
			leaves(o, "", values)
		}
		if v := fmt.Sprint(values[path]); v != prev {
			by, prev = h.list[i], v
		}
	}
	return by
}

// gitCommitKey is the annotation on a copy's Space that names the last commit
// of its Git taken in, or found to need nothing.
const gitCommitKey = "mini.confighub.com/git-commit"

// coveredSpaces are the copies the folders at the top of DIR are, as
// COMPONENT or COMPONENT-VARIANT, that the hub has.
func coveredSpaces(c cubclient.Client, dir, variant string, components []string) []string {
	wanted := map[string]bool{}
	for _, x := range components {
		wanted[x] = true
	}
	out, _ := git(dir, "ls-tree", "-d", "--name-only", "HEAD")
	var spaces []string
	for _, folder := range strings.Fields(out) {
		component := strings.TrimSuffix(folder, "-"+variant)
		if len(wanted) > 0 && !wanted[component] {
			continue
		}
		space := component + "-" + variant
		if _, err := c.Object("Space", "space", "get", space); err == nil {
			spaces = append(spaces, space)
		}
	}
	sort.Strings(spaces)
	return spaces
}

// recordedCommit is the commit recorded on every one of the copies, or an
// error that says which have none or another.
func recordedCommit(c cubclient.Client, spaces []string) (string, error) {
	if len(spaces) == 0 {
		return "", fmt.Errorf("no folder here is a copy this hub has; say which commit with --since")
	}
	byCommit := map[string][]string{}
	for _, space := range spaces {
		sp, err := c.Object("Space", "space", "get", space)
		if err != nil {
			return "", hubError(err)
		}
		commit, _ := object(sp, "Annotations")[gitCommitKey].(string)
		byCommit[commit] = append(byCommit[commit], space)
	}
	if none := byCommit[""]; len(none) > 0 {
		return "", fmt.Errorf("no commit is recorded for %s yet; say which with --since, the commit the hub last wrote", strings.Join(none, ", "))
	}
	if len(byCommit) > 1 {
		var parts []string
		for commit, ss := range byCommit {
			parts = append(parts, commit[:min(7, len(commit))]+" for "+strings.Join(ss, ", "))
		}
		sort.Strings(parts)
		return "", fmt.Errorf("the copies were taken in up to different commits (%s); name the Components, or say which with --since", strings.Join(parts, "; "))
	}
	for commit := range byCommit {
		return commit, nil
	}
	return "", nil
}

// hubFiles says whether an object removed from one file is in another of the
// Component's files now, as when it moved between files.
func hubFiles(dir string, files []string, id string) (string, bool) {
	matches, _ := filepath.Glob(filepath.Join(dir, filepath.Dir(files[0]), "*.y*ml"))
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		objs, err := objectsIn(data)
		if err != nil {
			continue
		}
		if _, ok := objs[id]; ok {
			return m, true
		}
	}
	return "", false
}
