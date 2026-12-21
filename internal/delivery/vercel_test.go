package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Vercel set to read only runs project inspect, env ls and env pull, and
// refuses anything that writes before the vercel command is run. Planted,
// the write goes through, so the refusal is seen to be what stops it.
func TestReadOnlyVercelRunsNothingThatWrites(t *testing.T) {
	for _, plant := range []string{"", "read-only-off"} {
		t.Run("planted="+plant, func(t *testing.T) {
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			bin := filepath.Join(dir, "vercel")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$1 $2\" >> "+calls+"\necho '{}'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer Plant(plant)()
			}
			v := Vercel{Dir: dir, Scope: "team", Bin: bin, ReadOnly: true}
			var out map[string]any
			if err := v.run(&out, "", "project", "inspect", "prj"); err != nil {
				t.Fatal(err)
			}
			for _, write := range [][]string{{"env", "add", "K"}, {"env", "rm", "K"}, {"deploy", "--prod"}, {"promote", "dpl"}} {
				_ = v.run(nil, "", write...)
			}
			b, _ := os.ReadFile(calls)
			ran := strings.Count(string(b), "\n")
			if plant == "" && ran != 1 {
				t.Errorf("ran a write on Vercel:\n%s", b)
			}
			if plant != "" && ran == 1 {
				t.Errorf("with read-only-off planted the writes were still refused")
			}
		})
	}
}

// The vercel command prints its answer at the top level in a person's
// terminal and may wrap it in an agent's session; a line of other text before
// the JSON is passed over.
func TestVercelAnswersAreReadInEitherForm(t *testing.T) {
	dir := t.TempDir()
	answer := filepath.Join(dir, "answer")
	bin := filepath.Join(dir, "vercel")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'Vercel CLI 99.0.0' >&2\ncat "+answer+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	v := Vercel{Dir: dir, Scope: "team", Bin: bin}
	for _, form := range []string{
		`{"id":"prj_1","name":"web","owner":{"slug":"team"}}`,
		`{"status":"ok","project":{"id":"prj_1","name":"web","owner":{"slug":"team"}}}`,
		"Retrieving project\n" + `{"id":"prj_1","name":"web","owner":{"slug":"team"}}`,
	} {
		if err := os.WriteFile(answer, []byte(form+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := v.Inspect("prj_1")
		if err != nil || p.ID != "prj_1" || p.Owner.Slug != "team" {
			t.Errorf("%s: read %+v, %v", form, p, err)
		}
	}
	for _, form := range []string{
		`{"envs":[{"key":"A","type":"plain","target":["production"]}]}`,
		`{"status":"ok","envs":[{"key":"A","type":"plain","target":["production"]}]}`,
		`{"status":"ok","result":{"envs":[{"key":"A","type":"plain","target":["production"]}]}}`,
	} {
		if err := os.WriteFile(answer, []byte(form+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		names, _, err := v.ProductionNames("prj_1")
		if err != nil || !names["A"] {
			t.Errorf("%s: read %v, %v", form, names, err)
		}
	}
}
