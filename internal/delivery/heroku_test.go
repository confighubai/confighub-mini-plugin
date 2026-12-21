package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Heroku set to read only runs apps:info, config, addons and
// pipelines:info, and refuses anything that writes before the heroku
// command is run. Planted, the writes go through, so the refusal is seen to
// be what stops them.
func TestReadOnlyHerokuRunsNothingThatWrites(t *testing.T) {
	for _, plant := range []string{"", "read-only-off"} {
		t.Run("planted="+plant, func(t *testing.T) {
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			bin := filepath.Join(dir, "heroku")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$1\" >> "+calls+"\necho '{}'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer Plant(plant)()
			}
			h := Heroku{Bin: bin, ReadOnly: true}
			if _, err := h.Config("shop"); err != nil {
				t.Fatal(err)
			}
			for _, write := range [][]string{{"config:set", "-a", "shop", "K=v"}, {"config:unset", "-a", "shop", "K"}, {"pipelines:promote", "-a", "shop"}, {"ps:restart", "-a", "shop"}} {
				_, _, _ = h.run(write...)
			}
			b, _ := os.ReadFile(calls)
			ran := strings.Count(string(b), "\n")
			if plant == "" && ran != 1 {
				t.Errorf("ran a write on Heroku:\n%s", b)
			}
			if plant != "" && ran == 1 {
				t.Errorf("with read-only-off planted the writes were still refused")
			}
		})
	}
}

// Each answer of the heroku command is read in the form its source prints
// and in the other forms it might take: the app inside "app" or at the top
// level, its pipeline coupling as an object or a list of one, config vars
// flat or wrapped, add-ons as a list or wrapped, pipeline apps wrapped or
// bare, each coupling under any of its names; a line of other text before
// the JSON is passed over, and what the command writes on standard error is
// never read as an answer.
func TestHerokuAnswersAreReadInEitherForm(t *testing.T) {
	dir := t.TempDir()
	answer := filepath.Join(dir, "answer")
	bin := filepath.Join(dir, "heroku")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho ' ›   Warning: heroku update available' >&2\necho '{\"name\":\"not-this\"}' >&2\ncat "+answer+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := Heroku{Bin: bin}
	set := func(form string) {
		t.Helper()
		if err := os.WriteFile(answer, []byte(form+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, form := range []string{
		`{"addons":[],"app":{"name":"shop","id":"a1"},"collaborators":[],"dynos":[],"pipeline_coupling":{"stage":"production","pipeline":{"id":"p1","name":"shop-pipe"}}}`,
		`{"name":"shop","id":"a1","pipeline_coupling":[{"stage":"production","pipeline":{"id":"p1","name":"shop-pipe"}}]}`,
		"Heroku notice\n" + `{"app":{"name":"shop","id":"a1","pipeline_coupling":{"stage":"production","pipeline":{"id":"p1","name":"shop-pipe"}}}}`,
	} {
		set(form)
		a, err := h.Info("shop")
		if err != nil || a.Name != "shop" || a.Stage != "production" || a.PipelineID != "p1" || a.Pipeline != "shop-pipe" {
			t.Errorf("%s: read %+v, %v", form, a, err)
		}
	}
	set(`{"addons":[],"app":{"name":"shop"},"pipeline_coupling":null}`)
	if a, err := h.Info("shop"); err != nil || a.Pipeline != "" || a.Stage != "" {
		t.Errorf("no pipeline: %+v, %v", a, err)
	}
	for _, form := range []string{`{"A":"1","B":"two"}`, `{"config_vars":{"A":"1","B":"two"}}`, "notice\n" + `{"A":"1","B":"two"}`} {
		set(form)
		c, err := h.Config("shop")
		if err != nil || len(c) != 2 || c["B"] != "two" {
			t.Errorf("%s: read %v, %v", form, c, err)
		}
	}
	set(`{"A":"1","B":{"x":"y"}}`)
	if _, err := h.Config("shop"); err == nil {
		t.Errorf("read config vars that are not all text")
	}
	for _, form := range []string{
		`[{"config_vars":["DATABASE_URL"],"attachments":[{"name":"HEROKU_POSTGRESQL_RED"}]},{"config_vars":[],"attachments":[{"name":"redis"}]}]`,
		`{"addons":[{"config_vars":["DATABASE_URL"],"attachments":[{"name":"HEROKU_POSTGRESQL_RED"},{"name":"REDIS","config_vars":["REDIS_TLS_URL"]}]}]}`,
	} {
		set(form)
		owned, err := h.AddonVars("shop")
		if err != nil || !owned["DATABASE_URL"] || !owned["HEROKU_POSTGRESQL_RED_URL"] || !owned["REDIS_URL"] {
			t.Errorf("%s: read %v, %v", form, owned, err)
		}
	}
	set(`[]`)
	if owned, err := h.AddonVars("shop"); err != nil || len(owned) != 0 {
		t.Errorf("no add-ons: %v, %v", owned, err)
	}
	for _, form := range []string{
		`{"pipeline":{"id":"p1","name":"shop-pipe"},"apps":[{"name":"shop","pipelineCoupling":{"stage":"production"}},{"name":"shop-staging","pipelineCoupling":{"stage":"staging"}}]}`,
		`[{"name":"shop","pipeline_coupling":{"stage":"production"}},{"name":"shop-staging","coupling":{"stage":"staging"}}]`,
		`{"apps":[{"name":"shop","stage":"production"},{"name":"shop-staging","stage":"staging"}]}`,
	} {
		set(form)
		apps, err := h.PipelineApps("p1")
		if err != nil || len(apps) != 2 || apps[0] != (HerokuStageApp{"shop", "production"}) || apps[1] != (HerokuStageApp{"shop-staging", "staging"}) {
			t.Errorf("%s: read %v, %v", form, apps, err)
		}
	}
}

// The Heroku apps a folder's Git remotes point to are read from the
// repository's configuration, in a folder of the repository or a worktree,
// over HTTPS and SSH; remotes elsewhere are not Heroku's.
func TestHerokuRemotesAreReadFromGit(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "shop")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "worktrees", "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = git@github.com:acme/shop.git\n[remote \"heroku\"]\n\turl = https://git.heroku.com/shop.git\n\tfetch = +refs/heads/*:refs/remotes/heroku/*\n[remote \"staging\"]\n\turl = git@heroku.com:shop-staging.git\n[remote \"evil\"]\n\turl = https://git.heroku.com.example/x.git\n[branch \"main\"]\n\turl = https://git.heroku.com/not-a-remote.git\n"
	if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "heroku=shop staging=shop-staging"
	line := func(rs []HerokuRemote) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Remote+"="+r.App)
		}
		return strings.Join(out, " ")
	}
	sub := filepath.Join(repo, "web")
	os.MkdirAll(sub, 0o755)
	for _, d := range []string{repo, sub} {
		if got := line(HerokuRemotes(d)); got != want {
			t.Errorf("%s: %s, want %s", d, got, want)
		}
	}
	wt := filepath.Join(dir, "wt")
	os.MkdirAll(wt, 0o755)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "wt")+"\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "worktrees", "wt", "commondir"), []byte("../..\n"), 0o644)
	if got := line(HerokuRemotes(wt)); got != want {
		t.Errorf("worktree: %s, want %s", got, want)
	}
	if got := HerokuRemotes(t.TempDir()); got != nil {
		t.Errorf("no repository: %v", got)
	}
}
