package promote

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// appFiles is what a folder gives an app's copies: the settings every copy
// starts from, and, for each copy adopt makes, the file the person already
// keeps as that environment's own, with its values. An env app keeps
// .env.staging beside .env; a Terraform app keeps staging.tfvars beside
// common.tfvars. Each becomes that copy's own values, so that the hub's
// staging is the person's staging.
type appFiles struct {
	format string             // how the person writes settings: "env" or "tfvars"
	base   []setting          // what every copy starts from
	own    map[string]ownFile // by copy, staging and live
	others []string           // environment files for copies adopt does not make, such as dev.tfvars
}

type ownFile struct {
	File   string // relative to the folder
	Values map[string]string
}

// The annotation on a Component that says how its settings files are written,
// so that cub mini copies writes and takes each copy in that form.
const formatAnnotation = "confighub-mini.settings"

// readAppFiles reads a folder as adopt does: a Terraform folder by its var
// files, with the shared ones as the base and each environment's as that
// copy's own; any other folder by its settings files and code, with
// .env.staging and .env.production as the copies' own.
func readAppFiles(dir string) appFiles {
	var tfvars []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tfvars") {
			tfvars = append(tfvars, e.Name())
		}
	}
	sort.Strings(tfvars)
	if len(tfvars) > 0 {
		return readTfvars(dir, tfvars)
	}
	out := appFiles{format: "env", base: findSettings(dir), own: map[string]ownFile{}}
	for _, name := range copyEnvFiles {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		out.take(copyFor(environmentName(name)), name, envValues(string(b)))
	}
	return out
}

// readTfvars reads a Terraform folder. The files every environment reads,
// from what the README's terraform lines or the file names say, are the base;
// the file each environment is given last is that environment's own. A var
// file that is nobody's shared file and named for no environment is read as
// the base too, as terraform.tfvars is.
func readTfvars(dir string, tfvars []string) appFiles {
	out := appFiles{format: "tfvars", own: map[string]ownFile{}}
	shared, ownOf := map[string]bool{}, map[string]string{}
	for _, f := range tfvars {
		readers := journal.EnvironmentsReading(dir, f)
		if len(readers) == 0 {
			continue
		}
		shared[f] = true
		for _, r := range readers {
			if _, taken := ownOf[r.Env]; !taken {
				ownOf[r.Env] = r.Own
			}
		}
	}
	isOwn := map[string]bool{}
	for _, f := range ownOf {
		isOwn[f] = true
	}
	for _, f := range tfvars {
		if shared[f] || isOwn[f] {
			continue
		}
		if env := environmentName(f); copyFor(env) != "" {
			ownOf[env] = f
		} else {
			shared[f] = true
		}
	}
	for _, f := range tfvars {
		if !shared[f] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		values, _ := journal.Flat(f, b)
		for _, k := range sortedKeys(values) {
			out.base = append(out.base, setting{Key: k, Value: values[k], From: f})
		}
	}
	var envs []string
	for env := range ownOf {
		envs = append(envs, env)
	}
	sort.Strings(envs)
	for _, env := range envs {
		f := ownOf[env]
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		values, _ := journal.Flat(f, b)
		out.take(copyFor(env), f, values)
	}
	return out
}

// take keeps a file as a copy's own, or names it as one adopt makes no copy
// for; a second file for the same copy is named too, so nothing is read twice.
func (a *appFiles) take(copy, file string, values map[string]string) {
	if _, taken := a.own[copy]; copy == "" || taken {
		a.others = append(a.others, file)
		return
	}
	a.own[copy] = ownFile{File: file, Values: values}
}

// environmentName is the environment a file is named for: staging for
// .env.staging, staging.tfvars or envs/staging.tfvars.
func environmentName(file string) string {
	name := filepath.Base(file)
	switch {
	case strings.HasPrefix(name, ".env."):
		return strings.TrimPrefix(name, ".env.")
	case strings.HasSuffix(name, ".tfvars"):
		return strings.TrimSuffix(strings.TrimSuffix(name, ".tfvars"), ".auto")
	}
	return ""
}

// copyFor is the copy adopt makes for an environment's name, or "" when it
// makes none: staging for staging, and live for production, in the words
// people use for them.
func copyFor(env string) string {
	switch strings.ToLower(env) {
	case "staging", "stage", "stg":
		return "staging"
	case "live", "prod", "production":
		return "live"
	}
	return ""
}

// copyOfFile is the copy a file is the own file of, by its name, or "" for a
// file every copy reads.
func copyOfFile(file string) string {
	return copyFor(environmentName(file))
}
