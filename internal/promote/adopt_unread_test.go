package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A folder whose settings are in a file adopt does not read, such as
// api/api.env, is told the file adopt found, and the two ways on: rename it,
// or upload it as it is. The names come from the folder, so each is written
// so that no name can break the line or the terminal.
func TestAdoptNamesTheEnvFileItDoesNotRead(t *testing.T) {
	none := "api reads no settings adopt can find: none in app.env, .env, a compose file, .env.example or a .tfvars file, no kustomization, and none read in its code with process.env, os.environ, os.getenv or os.Getenv"
	one := "api reads no settings adopt can find, and it does not read %s. Rename it to .env and adopt again, or keep it as it is with: cub mini upload api --variant live --target none"
	many := "api reads no settings adopt can find, and it does not read %s. Rename the one the app reads to .env and adopt again, or keep them as they are with: cub mini upload api --variant live --target none"
	many40 := make([]string, 40)
	for i := range many40 {
		many40[i] = fmt.Sprintf("s%02d.env", i)
	}
	for _, c := range []struct {
		name  string
		files []string
		dirs  []string
		link  string
		want  string
	}{
		{"one NAME.env", []string{"api.env"}, nil, "", fmt.Sprintf(one, "api.env")},
		{"two of them", []string{"api.env", "secrets.env"}, nil, "", fmt.Sprintf(many, "api.env and secrets.env")},
		{"an empty one", []string{"empty.env"}, nil, "", fmt.Sprintf(one, "empty.env")},
		{"upper case", []string{"API.ENV"}, nil, "", fmt.Sprintf(one, "API.ENV")},
		{"an environment's own adopt does not take", []string{".env.qa"}, nil, "", fmt.Sprintf(one, ".env.qa")},
		{"a folder named like one", nil, []string{"conf.env"}, "", none},
		{"one in a subfolder", nil, []string{"config"}, "", none},
		{"a backup", []string{"api.env.bak", "api.env~"}, nil, "", none},
		{"a link elsewhere, named and never read", nil, nil, "/etc/passwd", fmt.Sprintf(one, "linked.env")},
		{"a newline in the name", []string{"a\nb.env"}, nil, "", fmt.Sprintf(one, `"a\nb.env"`)},
		{"a terminal escape in the name", []string{"\x1b[31mred.env"}, nil, "", fmt.Sprintf(one, `"\x1b[31mred.env"`)},
		{"a dash first", []string{"-rf.env"}, nil, "", fmt.Sprintf(one, `"-rf.env"`)},
		{"a space in the name", []string{"my api.env"}, nil, "", fmt.Sprintf(one, `"my api.env"`)},
		{"forty of them", many40, nil, "", fmt.Sprintf(many, "s00.env, s01.env, s02.env, s03.env, s04.env and 35 more")},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "api")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range c.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("LOG_LEVEL=info\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, d := range c.dirs {
				_ = os.MkdirAll(filepath.Join(dir, d), 0o755)
				_ = os.WriteFile(filepath.Join(dir, d, "api.env"), []byte("LOG_LEVEL=info\n"), 0o600)
			}
			if c.link != "" {
				if err := os.Symlink(c.link, filepath.Join(dir, "linked.env")); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(root)
			if files := readAppFiles("api"); len(files.base) > 0 || len(files.own) > 0 {
				t.Fatalf("adopt read settings from %v", c.files)
			}
			err := noSettings("api")
			if err == nil || err.Error() != c.want {
				t.Errorf("said\n  %v\nwant\n  %s", err, c.want)
			}
			if err != nil && strings.ContainsAny(err.Error(), "\n\x1b") {
				t.Errorf("a name broke the line: %q", err)
			}
		})
	}
}
