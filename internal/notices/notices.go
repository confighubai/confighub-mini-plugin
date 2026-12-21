// Package notices writes the licenses a program built from this repository
// has to be passed on with.
package notices

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// Write writes the license of Go and of every module a program is built from,
// as their licenses ask of anyone who passes the program on, headed by what the
// program is part of. main is the program's package, such as ./cmd/confighub-mini.
// platforms, each GOOS/GOARCH, are those the notices go with, since a module
// may be linked on one platform only; with none, the platform go builds for.
// It returns how many modules there are.
func Write(path, main, what string, platforms ...string) (int, error) {
	var b strings.Builder
	b.WriteString(what + " is built with Go and the modules below. Their licenses follow.\n")
	add := func(name, dir string) {
		var files []string
		for _, pattern := range []string{"LICENSE*", "LICENSE*", "COPYING*", "NOTICE*"} {
			found, _ := filepath.Glob(filepath.Join(dir, pattern))
			files = append(files, found...)
		}
		if len(files) == 0 && name == "Go" {
			// Homebrew keeps Go's license beside GOROOT, not in it.
			files, _ = filepath.Glob(filepath.Join(filepath.Dir(dir), "LICENSE*"))
		}
		if len(files) == 0 {
			panic("no license found for " + name + " in " + dir)
		}
		for _, f := range files {
			fmt.Fprintf(&b, "\n================================================================\n%s (%s)\n================================================================\n\n", name, filepath.Base(f))
			b.Write(must(os.ReadFile(f)))
		}
	}
	add("Go", strings.TrimSpace(string(must(exec.Command("go", "env", "GOROOT").Output()))))
	if len(platforms) == 0 {
		platforms = []string{""}
	}
	seen := map[string]bool{}
	var mods []string
	for _, platform := range platforms {
		list := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}", main)
		if goos, goarch, ok := strings.Cut(platform, "/"); ok {
			list.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch)
		}
		out := must(list.Output())
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line != "" && !seen[line] {
				seen[line] = true
				mods = append(mods, line)
			}
		}
	}
	sort.Strings(mods)
	for _, line := range mods {
		name, dir, _ := strings.Cut(line, " ")
		add(name, dir)
	}
	return len(mods), os.WriteFile(path, []byte(b.String()), 0o644)
}
