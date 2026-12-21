package starter

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// A starter's looks_for.where is a condition in ConfigHub's own --where-data
// language, asked of a facts document cub mini builds from the app's folder.
// It is a conjunction of presence tests, each of one of two forms, so that
// every fact the hub is asked about is one cub mini read with the built-in
// tests' own rules:
//
//	files.* = 'openapi.yaml'       the file is there
//	keys.* = 'app.env:API_PORT'    the file sets the key to a value
//
// The language has no OR and no way to say a path is missing, so `any_file`
// and `absent` stay as they are, beside it.
const BadWhere Refusal = "bad-where"

var whereTerm = regexp.MustCompile(`^(files|keys)\.\* = '([^']+)'$`)

// WhereTerm is one presence test of a where condition.
type WhereTerm struct {
	// File is a path inside the folder; Key is set for a key the file sets.
	File, Key string
}

// ParseWhere reads a where condition into its terms, or says why it is
// refused.
func ParseWhere(expr string) ([]WhereTerm, error) {
	if len(expr) > 500 {
		return nil, fmt.Errorf("a where condition is at most 500 characters")
	}
	var out []WhereTerm
	if plantedIs("where-any") {
		return nil, nil
	}
	for _, part := range strings.Split(expr, " AND ") {
		m := whereTerm.FindStringSubmatch(part)
		if m == nil {
			return nil, fmt.Errorf("%q is not a test cub mini asks about: files.* = 'PATH' or keys.* = 'PATH:KEY', joined with AND", part)
		}
		t := WhereTerm{File: m[2]}
		if m[1] == "keys" {
			i := strings.LastIndex(m[2], ":")
			if i <= 0 || i == len(m[2])-1 {
				return nil, fmt.Errorf("%q names a key as PATH:KEY", part)
			}
			t.File, t.Key = m[2][:i], m[2][i+1:]
			if !keyPathForm.MatchString(t.Key) {
				return nil, fmt.Errorf("%q: %q is not a key: a name of letters, digits, _ and -, with a dot between the parts of a nested key", part, t.Key)
			}
		}
		if leavesFolder(t.File) {
			return nil, fmt.Errorf("%q is not a path inside the app's folder", t.File)
		}
		out = append(out, t)
	}
	return out, nil
}

// Facts is the document a where condition is asked of: for each file or key
// the condition names, whether the folder has it, by the rules the built-in
// tests keep (a regular file inside the folder, a settings or JSON file of
// 1 MiB or less that is text). It holds names and nothing read from a file.
func Facts(dir string, terms []WhereTerm) []byte {
	files, keys := []string{}, []string{}
	for _, t := range terms {
		if t.Key == "" {
			if present(dir, t.File) || (plantedIs("facts-lax") && lax(dir, t.File)) {
				files = append(files, t.File)
			}
			continue
		}
		if _, ok := keySet(dir, KeyTest{File: t.File, Key: t.Key}); ok {
			keys = append(keys, t.File+":"+t.Key)
		}
	}
	sort.Strings(files)
	sort.Strings(keys)
	b, _ := yaml.Marshal(map[string][]string{"files": files, "keys": keys})
	return b
}

// NamesFiles says whether the starter names every file it needs: in files,
// or in a where condition.
func (m *Manifest) NamesFiles() bool {
	if len(m.LooksFor.Files) > 0 {
		return true
	}
	terms, err := ParseWhere(m.LooksFor.Where)
	if err != nil {
		return false
	}
	for _, t := range terms {
		if t.Key == "" {
			return true
		}
	}
	return false
}

func detectWhere(m *Manifest, in Inputs) (string, bool) {
	expr := m.LooksFor.Where
	terms, err := ParseWhere(expr)
	if err != nil {
		return err.Error(), false
	}
	if in.Where == nil {
		return fmt.Sprintf("where %q needs a hub to ask, and there is none", expr), false
	}
	held, err := in.Where(expr, Facts(in.Dir, terms))
	switch {
	case err != nil:
		return fmt.Sprintf("where %q could not be asked: %v", expr, err), false
	case held:
		return fmt.Sprintf("where %q holds", expr), true
	}
	return fmt.Sprintf("where %q does not hold", expr), false
}

// lax is the fact as it would be read without the built-in rules: any path
// that can be statted, a link out of the folder included.
func lax(dir, rel string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
}
