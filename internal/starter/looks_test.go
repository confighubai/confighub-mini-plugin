package starter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// looksFor is a starter that looks for what the test names, beside an
// app.env, which every world here has.
func looksFor(t *testing.T, looks string) *Manifest {
	t.Helper()
	m, err := Parse("looks.yaml", []byte("starter: looks\nversion: 1\nabout: A test starter.\nlooks_for:\n"+looks+"owns: [LOOKS_]\ndefaults:\n  - key: LOOKS_ON\n    value: \"1\"\n    reason: A test default.\nwires:\n  approval: live\n"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type lookCase struct {
	name  string
	looks string
	files map[string]string
	setup func(dir string)
	want  bool
	fault string
	kind  string // "removed" for a condition taken away, "hostile" for an input written to break it
}

func lookCases(t *testing.T) []lookCase {
	outside := write(t, map[string]string{"prod.tfvars": "region = \"eu\"\n", "site.json": `{"site":{"id":"s1"}}`})
	huge := "SITE_ID=s1\n" + strings.Repeat("# padding\n", 220000)
	many := func(dir string) {
		for i := 0; i < maxListedDir+5; i++ {
			os.WriteFile(filepath.Join(dir, "conf", fmt.Sprintf("f%05d.txt", i)), nil, 0o600)
		}
	}
	return []lookCase{
		{"a file matching *.tfvars fits", "  files_matching: [\"*.tfvars\"]\n", map[string]string{"prod.tfvars": "region = \"eu\"\n"}, nil, true, "", ""},
		{"with no file matching *.tfvars it does not fit", "  files_matching: [\"*.tfvars\"]\n", map[string]string{"main.tf": "x\n"}, nil, false, "pattern-ignored", "removed"},
		{"with Dockerfile absent it fits", "  files: [app.env]\n  absent: [Dockerfile]\n", map[string]string{"app.env": "A=1\n"}, nil, true, "", ""},
		{"with Dockerfile there it does not fit", "  files: [app.env]\n  absent: [Dockerfile]\n", map[string]string{"app.env": "A=1\n", "Dockerfile": "FROM scratch\n"}, nil, false, "absent-ignored", "removed"},
		{"a JSON file that sets the key fits", "  keys:\n    - {file: .pagehost/site.json, key: site.id}\n", map[string]string{".pagehost/site.json": `{"site":{"id":"s1"}}`}, nil, true, "", ""},
		{"a JSON file without the key does not fit", "  keys:\n    - {file: .pagehost/site.json, key: site.id}\n", map[string]string{".pagehost/site.json": `{"site":{"name":"s1"}}`}, nil, false, "key-ignored", "removed"},
		{"a settings file that sets the key to the value fits", "  keys:\n    - {file: app.env, key: RUNTIME, equals: worker}\n", map[string]string{"app.env": "RUNTIME=\"worker\"\n"}, nil, true, "", ""},
		{"a settings file that sets the key to another value does not fit", "  keys:\n    - {file: app.env, key: RUNTIME, equals: worker}\n", map[string]string{"app.env": "RUNTIME=web\n"}, nil, false, "equals-ignored", "removed"},
		{"a key file larger than 1 MiB is not read", "  keys:\n    - {file: app.env, key: SITE_ID}\n", map[string]string{"app.env": huge}, nil, false, "size-unbounded", "hostile"},
		{"a key file with binary content is not read", "  keys:\n    - {file: app.env, key: SITE_ID}\n", map[string]string{"app.env": "SITE_ID=s1\n\x00\x01\x02"}, nil, false, "binary-read", "hostile"},
		{"a key file that is a link out of the folder is not read", "  keys:\n    - {file: .pagehost/site.json, key: site.id}\n", map[string]string{".pagehost/site.json": "->" + filepath.Join(outside, "site.json")}, nil, false, "follow-links-out", "hostile"},
		{"a pattern's match that is a link out of the folder does not count", "  files_matching: [\"*.tfvars\"]\n", map[string]string{"prod.tfvars": "->" + filepath.Join(outside, "prod.tfvars")}, nil, false, "follow-links-out", "hostile"},
		{"a pattern's folder that is a link out of the folder is not looked in", "  files_matching: [\"conf/*.tfvars\"]\n", map[string]string{"conf": "->" + outside}, nil, false, "follow-links-out", "hostile"},
		{"a folder of more than 10,000 entries is not looked through", "  files_matching: [\"conf/*.tfvars\"]\n", map[string]string{"conf/prod.tfvars": "x\n"}, many, false, "listing-unbounded", "hostile"},
	}
}

func lookFailures(t *testing.T, cases []lookCase) []string {
	var failed []string
	for _, c := range cases {
		dir := write(t, c.files)
		if c.setup != nil {
			c.setup(dir)
		}
		got := Detect([]*Manifest{looksFor(t, c.looks)}, Inputs{Dir: dir})[0]
		if got.Matched != c.want {
			failed = append(failed, fmt.Sprintf("%s: matched %t (found %v, missing %v)", c.name, got.Matched, got.Found, got.Missing))
		}
	}
	return failed
}

// TestEachNewPresenceTestIsSeenToFail runs each test a starter can now
// name: a pattern of names, a file's absence, and a key in a file. Each is
// then seen to fail with its condition removed (the file that matched, the
// file that was absent, the key or its value) and with the guard that
// handles a hostile input taken out.
func TestEachNewPresenceTestIsSeenToFail(t *testing.T) {
	cases := lookCases(t)
	if failed := lookFailures(t, cases); len(failed) > 0 {
		t.Fatalf("presence tests failed:\n%s", strings.Join(failed, "\n"))
	}
	type result struct {
		Case, Kind, Fault string
		After             string `json:"after"`
	}
	var results []result
	for _, c := range cases {
		if c.fault == "" {
			continue
		}
		var after []string
		plant(c.fault, func() { after = lookFailures(t, []lookCase{c}) })
		r := result{Case: c.name, Kind: c.kind, Fault: c.fault}
		if len(after) == 0 {
			r.After = "still passes: the fault was not caught"
			t.Errorf("%s: still passes with %s planted", c.name, c.fault)
		} else {
			r.After = "fails: " + after[0]
		}
		results = append(results, r)
	}
	record(t, "new_presence_tests", results)
}

// TestAKeyTestPrintsNoValueItRead: what a starter looked for is said, and
// never a value read from the app's files.
func TestAKeyTestPrintsNoValueItRead(t *testing.T) {
	m := looksFor(t, "  keys:\n    - {file: app.env, key: SITE_REGION, equals: eu-west}\n")
	got := Detect([]*Manifest{m}, Inputs{Dir: write(t, map[string]string{"app.env": "SITE_REGION=ap-south-hidden\n"})})[0]
	if got.Matched || strings.Contains(strings.Join(got.Missing, " "), "ap-south-hidden") {
		t.Fatalf("got %+v", got)
	}
}

// TestALinkFileCanBeASettingsFile: a provider whose tool leaves KEY = VALUE
// lines, as flyctl does in fly.toml, is found by the same reader a key test
// uses; without the key it is not.
func TestALinkFileCanBeASettingsFile(t *testing.T) {
	m := looksFor(t, "  files: [app.env]\n")
	m.LooksFor.Provider = "fly"
	m.provider = &Addon{Addon: "fly", Link: Link{File: "fly.toml", Keys: []string{"app"}}, StandIn: ".fly-stand-in"}
	root := write(t, map[string]string{".fly-stand-in": "x\n"})
	got := Detect([]*Manifest{m}, Inputs{Dir: write(t, map[string]string{"app.env": "A=1\n", "fly.toml": "app = \"shop\"\nprimary_region = \"ams\"\n"}), ProviderRoot: root})[0]
	if !got.Matched {
		t.Fatalf("a fly.toml that sets app does not link: %v", got.Missing)
	}
	got = Detect([]*Manifest{m}, Inputs{Dir: write(t, map[string]string{"app.env": "A=1\n", "fly.toml": "primary_region = \"ams\"\n"}), ProviderRoot: root})[0]
	if got.Matched || got.Missing[0] != "fly.toml names no app" {
		t.Fatalf("a fly.toml without app links: %+v", got)
	}
}
