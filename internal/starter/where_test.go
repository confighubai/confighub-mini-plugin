package starter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyPresenceTestsInAndAreAccepted(t *testing.T) {
	ok := []string{
		"files.* = 'openapi.yaml'",
		"files.* = 'openapi.yaml' AND keys.* = 'app.env:API_PORT' AND keys.* = 'config.json:db.host'",
	}
	for _, e := range ok {
		if _, err := ParseWhere(e); err != nil {
			t.Errorf("%q refused: %v", e, err)
		}
	}
	bad := []string{
		"files.* = 'a' OR files.* = 'b'",
		"files.* != 'a'",
		"files.* ~ '^a'",
		"files.* = '../etc/passwd'",
		"files.* = '/etc/passwd'",
		"keys.* = 'app.env'",
		"keys.* = 'app.env:{{ .X }}'",
		"files.* = 'a' AND",
		"spec.replicas > 1",
		"",
		"files.* = 'a'; drop",
		"files.* = '" + strings.Repeat("a", 600) + "'",
	}
	for _, e := range bad {
		if _, err := ParseWhere(e); err == nil {
			t.Errorf("%q was accepted", e)
		}
	}
}

// hostile is a folder with what a starter's tests must not be fooled by.
func hostileFolder(t *testing.T) string {
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	os.MkdirAll(filepath.Join(app, "sub"), 0o755)
	write := func(name, body string) { os.WriteFile(filepath.Join(app, name), []byte(body), 0o644) }
	write("app.env", "API_PORT=80\nEMPTY=\n")
	write("openapi.yaml", "openapi: 3.0.0\n")
	write("binary.env", "API_PORT=80\x00\n")
	write("big.env", "API_PORT=80\n"+strings.Repeat("A=1\n", 400000))
	write("sub/cfg.json", `{"db":{"host":"x"}}`)
	outside := filepath.Join(dir, "secret.env")
	os.WriteFile(outside, []byte("API_PORT=1\n"), 0o644)
	os.Symlink(outside, filepath.Join(app, "link.env"))
	os.Symlink(outside, filepath.Join(app, "linked-openapi.yaml"))
	return app
}

// Each fact a where condition is asked of is what the built-in test says,
// on a folder with a link that leaves it, a binary file, one over 1 MiB and
// a key set to nothing.
func TestFactsAreWhatTheBuiltInTestsSay(t *testing.T) {
	dir := hostileFolder(t)
	for _, c := range []struct {
		term    string
		builtin func() bool
	}{
		{"files.* = 'openapi.yaml'", func() bool { return present(dir, "openapi.yaml") }},
		{"files.* = 'linked-openapi.yaml'", func() bool { return present(dir, "linked-openapi.yaml") }},
		{"files.* = 'sub/cfg.json'", func() bool { return present(dir, "sub/cfg.json") }},
		{"files.* = 'nothere'", func() bool { return present(dir, "nothere") }},
		{"keys.* = 'app.env:API_PORT'", func() bool { _, ok := keySet(dir, KeyTest{File: "app.env", Key: "API_PORT"}); return ok }},
		{"keys.* = 'app.env:EMPTY'", func() bool { _, ok := keySet(dir, KeyTest{File: "app.env", Key: "EMPTY"}); return ok }},
		{"keys.* = 'binary.env:API_PORT'", func() bool { _, ok := keySet(dir, KeyTest{File: "binary.env", Key: "API_PORT"}); return ok }},
		{"keys.* = 'big.env:API_PORT'", func() bool { _, ok := keySet(dir, KeyTest{File: "big.env", Key: "API_PORT"}); return ok }},
		{"keys.* = 'link.env:API_PORT'", func() bool { _, ok := keySet(dir, KeyTest{File: "link.env", Key: "API_PORT"}); return ok }},
		{"keys.* = 'sub/cfg.json:db.host'", func() bool { _, ok := keySet(dir, KeyTest{File: "sub/cfg.json", Key: "db.host"}); return ok }},
	} {
		terms, err := ParseWhere(c.term)
		if err != nil {
			t.Fatal(err)
		}
		facts := string(Facts(dir, terms))
		name := terms[0].File
		if terms[0].Key != "" {
			name += ":" + terms[0].Key
		}
		if got, want := strings.Contains(facts, name), c.builtin(); got != want {
			t.Errorf("%s: the facts say %v, the built-in test says %v\n%s", c.term, got, want, facts)
		}
	}
	if !present(dir, "openapi.yaml") || present(dir, "linked-openapi.yaml") {
		t.Fatalf("the hostile folder is not what the test thinks it is")
	}
}

// A starter that fits by where asks the hub, and only the hub: with none,
// the test does not hold, and says so.
func TestAWhereConditionIsAskedOfTheHub(t *testing.T) {
	dir := hostileFolder(t)
	m := &Manifest{Starter: "api", LooksFor: LooksFor{Where: "files.* = 'openapi.yaml' AND keys.* = 'app.env:API_PORT'"}}
	var asked string
	got := detectOne(m, Inputs{Dir: dir, Where: func(expr string, facts []byte) (bool, error) {
		asked = string(facts)
		return strings.Contains(asked, "openapi.yaml") && strings.Contains(asked, "app.env:API_PORT"), nil
	}})
	if !got.Matched || !strings.Contains(asked, "files:") {
		t.Fatalf("%+v\n%s", got, asked)
	}
	if none := detectOne(m, Inputs{Dir: dir}); none.Matched || !strings.Contains(strings.Join(none.Missing, " "), "needs a hub") {
		t.Fatalf("with no hub: %+v", none)
	}
}

// With the check that refuses an OR planted out, the OR is accepted: the
// check is seen to fail.
func TestRefusingAnOrIsSeenToFailWithoutTheCheck(t *testing.T) {
	plant("where-any", func() {
		if _, err := ParseWhere("files.* = 'a' OR files.* = 'b'"); err != nil {
			t.Errorf("with the check planted out the OR was still refused: %v", err)
		}
	})
}
