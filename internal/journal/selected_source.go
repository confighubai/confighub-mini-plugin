package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SelectedSource is a checkout observed after a supported clone or template
// command. It does not replace the folder's first-observed starting point.
// Template names record the requested template; its revision is not guessed.
type SelectedSource struct {
	At         time.Time `json:"at"`
	Operation  string    `json:"operation"`
	Checkout   string    `json:"checkout"`
	Repository string    `json:"repository,omitempty"`
	Commit     string    `json:"commit"`
	Template   string    `json:"template,omitempty"`
}

func literalSourceWord(s string) bool { return s != "" && !strings.ContainsAny(s, "$`\n\r") }

// Only standalone commands with literal coordinates are recognized. A shell
// pipeline, changed working directory or an expression is not evidence of a
// checkout location. Nothing here executes the recorded shell text.
func selectedCheckout(command, cwd string) (kind, target, template string) {
	parts := commandsOf(command)
	if len(parts) != 1 {
		return
	}
	w := shellWords(parts[0])
	if len(w) < 3 {
		return
	}
	if filepath.Base(w[0]) == "git" {
		i := 1
		if len(w) > 3 && w[i] == "-C" {
			if !literalSourceWord(w[i+1]) {
				return
			}
			if filepath.IsAbs(w[i+1]) {
				cwd = w[i+1]
			} else {
				cwd = filepath.Join(cwd, w[i+1])
			}
			i += 2
		}
		if i >= len(w) || w[i] != "clone" {
			return
		}
		i++
		var positional []string
		for ; i < len(w); i++ {
			a := w[i]
			switch a {
			case "-b", "--branch", "--depth", "--filter":
				i++
				if i >= len(w) || !literalSourceWord(w[i]) {
					return
				}
			case "--quiet", "-q", "--single-branch", "--no-tags", "--no-checkout":
			case "--":
				positional = append(positional, w[i+1:]...)
				i = len(w)
			default:
				if strings.HasPrefix(a, "--branch=") || strings.HasPrefix(a, "--depth=") || strings.HasPrefix(a, "--filter=") {
					continue
				}
				if strings.HasPrefix(a, "-") {
					return
				}
				positional = append(positional, a)
			}
		}
		if len(positional) < 1 || len(positional) > 2 || !literalSourceWord(positional[0]) {
			return
		}
		target = strings.TrimSuffix(filepath.Base(positional[0]), ".git")
		if repository := originRepository(positional[0]); repository != "" {
			target = filepath.Base(repository)
		}
		if len(positional) == 2 {
			target = positional[1]
		}
		if !literalSourceWord(target) {
			return "", "", ""
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
		return "git clone", target, ""
	}
	if filepath.Base(w[0]) == "gh" && len(w) >= 4 && w[1] == "repo" && w[2] == "create" {
		name := w[3]
		cloned := false
		for i := 4; i < len(w); i++ {
			switch w[i] {
			case "--clone":
				cloned = true
			case "--template":
				i++
				if i >= len(w) {
					return
				}
				template = w[i]
			default:
				if strings.HasPrefix(w[i], "--template=") {
					template = strings.TrimPrefix(w[i], "--template=")
				}
			}
		}
		if !cloned || !literalSourceWord(name) || !literalSourceWord(template) {
			return "", "", ""
		}
		if !strings.Contains(template, "://") {
			template = "https://github.com/" + template
		}
		template = originRepository(template)
		if template == "" {
			return "", "", ""
		}
		return "gh repo create --template", filepath.Join(cwd, filepath.Base(name)), template
	}
	return "", "", ""
}

func sourceIdentity(s SelectedSource) string {
	return s.Operation + "\x00" + s.Checkout + "\x00" + s.Repository + "\x00" + s.Commit + "\x00" + s.Template
}

func selectedSources(project string) []SelectedSource {
	return projectSources(project, true)
}

func projectSources(project string, local bool) []SelectedSource {
	var sources []SelectedSource
	var files []string
	if local {
		files, _ = filepath.Glob(filepath.Join(Dir(), key(project), "source-*.record"))
	}
	for _, file := range files {
		var source SelectedSource
		b, err := os.ReadFile(file)
		if err == nil && json.Unmarshal(b, &source) == nil && source.Commit != "" {
			sources = append(sources, source)
		}
	}
	for _, record := range RepoRecords(project) {
		sources = append(sources, record.Sources...)
	}
	sort.SliceStable(sources, func(i, j int) bool { return sources[i].At.Before(sources[j].At) })
	seen := map[string]bool{}
	var unique []SelectedSource
	for _, source := range sources {
		id := sourceIdentity(source)
		if !seen[id] {
			unique = append(unique, source)
			seen[id] = true
		}
	}
	return unique
}

func (s session) recordSelectedSource(command, cwd string, now time.Time) error {
	kind, target, template := selectedCheckout(command, cwd)
	if kind == "" {
		return nil
	}
	project, err := filepath.EvalSymlinks(s.project)
	if err != nil {
		return nil
	}
	target, err = filepath.EvalSymlinks(target)
	if err != nil {
		return nil
	}
	relative, err := filepath.Rel(project, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", target}, args...)...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	// A checkout must be a root, not an arbitrary pre-existing parent repository.
	root := git("rev-parse", "--show-toplevel")
	root, _ = filepath.EvalSymlinks(root)
	if root != target {
		return nil
	}
	commit := git("rev-parse", "--verify", "HEAD")
	if commit == "" {
		return nil
	}
	source := SelectedSource{now.UTC(), kind, s.clean(filepath.ToSlash(relative)), s.clean(originRepository(git("remote", "get-url", "origin"))), commit, s.clean(template)}
	if err := s.writeSelectedSource(source); err != nil {
		return err
	}
	// A session often clones a child folder and the next session opens that
	// checkout directly. Keep the observation there as well, relative to its root.
	if target != project {
		source.Checkout = "."
		child := s
		child.project = filepath.Join(s.project, relative)
		return child.writeSelectedSource(source)
	}
	return nil
}

func (s session) writeSelectedSource(source SelectedSource) error {
	path := filepath.Join(Dir(), key(s.project), "source-"+hash(sourceIdentity(source))+".record")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(source, "", "  ")
	if err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	_, err = s.signRepoRecord(path)
	return err
}

func writeSelectedSources(w io.Writer, project string, markdown, repoOnly bool) {
	for _, source := range projectSources(project, !repoOnly) {
		label := "Selected source:"
		if markdown {
			label = "**Selected source:**"
		}
		repo := source.Repository
		if repo == "" {
			repo = "local Git checkout"
		}
		fmt.Fprintf(w, "%s %s at %s in %s, observed after %s (%s).\n", label, repo, source.Commit, source.Checkout, source.Operation, source.At.Format(time.RFC3339))
		if source.Template != "" {
			fmt.Fprintf(w, "Requested template: %s; its revision was not observed.\n", source.Template)
		}
		fmt.Fprintln(w)
	}
}
