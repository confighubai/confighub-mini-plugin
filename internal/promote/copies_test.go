package promote

import (
	"strings"
	"testing"
)

func env(pairs ...string) map[string]string {
	m := map[string]string{}
	for _, p := range pairs {
		k, v, _ := strings.Cut(p, "=")
		m[k] = v
	}
	return m
}

// Each copy's edit is that copy's change; what the hub changed since is kept
// when the edit did not touch it, and refused by name when it did.
func TestEachCopysEditIsThatCopysChange(t *testing.T) {
	copies := []string{"demo", "live", "staging"}
	start := map[string]map[string]string{
		"staging": env("LOG_LEVEL=info", "REPLICAS=2"), "live": env("LOG_LEVEL=info", "REPLICAS=2"), "demo": env("LOG_LEVEL=info")}
	mine := map[string]map[string]string{
		"staging": env("LOG_LEVEL=debug", "REPLICAS=2"), "live": env("LOG_LEVEL=info", "REPLICAS=3"), "demo": env("LOG_LEVEL=info")}
	now := map[string]map[string]string{
		"staging": env("LOG_LEVEL=info", "REPLICAS=4"), "live": env("LOG_LEVEL=info", "REPLICAS=2"), "demo": env("LOG_LEVEL=info")}
	p := planCopies(copies, start, mine, now, "app.env", nil)
	if len(p.refused) > 0 {
		t.Fatalf("refused: %v", p.refused)
	}
	if p.changed["staging"]["LOG_LEVEL"] != "debug" || len(p.changed["staging"]) != 1 {
		t.Errorf("staging: %v", p.changed["staging"])
	}
	if p.changed["live"]["REPLICAS"] != "3" || len(p.changed["live"]) != 1 {
		t.Errorf("live: %v", p.changed["live"])
	}
	if _, ok := p.changed["demo"]; ok {
		t.Errorf("demo was not edited: %v", p.changed["demo"])
	}
}

func TestWhatCopiesRefuse(t *testing.T) {
	for _, c := range []struct {
		name             string
		start, mine, now map[string]string
		want             string
	}{
		{"clash", env("LOG_LEVEL=info"), env("LOG_LEVEL=warn"), env("LOG_LEVEL=error"), "LOG_LEVEL on staging was changed in the hub since, to error, where the file has warn"},
		{"taken out", env("LOG_LEVEL=info", "REPLICAS=2"), env("REPLICAS=2"), env("LOG_LEVEL=info", "REPLICAS=2"), "LOG_LEVEL was taken out of staging/app.env"},
		{"credential", env("LOG_LEVEL=info"), env("LOG_LEVEL=info", "API_TOKEN=tok-77aa88bb99cc"), env("LOG_LEVEL=info"), "API_TOKEN in staging/app.env is a credential"},
		{"removed", env("LOG_LEVEL=info"), nil, env("LOG_LEVEL=info"), "staging/app.env was removed"},
	} {
		p := planCopies([]string{"staging"}, map[string]map[string]string{"staging": c.start}, map[string]map[string]string{"staging": c.mine}, map[string]map[string]string{"staging": c.now}, "app.env", nil)
		if len(p.refused) != 1 || !strings.Contains(p.refused[0], c.want) || len(p.changed) != 0 {
			t.Errorf("%s: refused %v, changed %v", c.name, p.refused, p.changed)
		}
		if strings.Contains(strings.Join(p.refused, " "), "tok-77aa88bb99cc") {
			t.Errorf("%s: a credential's value is shown", c.name)
		}
	}
}

// The same value changed in the file and in the hub is no clash, and nothing
// edited is nothing to take.
func TestTheSameValueIsNoClash(t *testing.T) {
	one := func(m map[string]string) map[string]map[string]string {
		return map[string]map[string]string{"staging": m}
	}
	p := planCopies([]string{"staging"}, one(env("LOG_LEVEL=info")), one(env("LOG_LEVEL=debug")), one(env("LOG_LEVEL=debug")), "app.env", nil)
	if len(p.refused) > 0 || p.changed["staging"]["LOG_LEVEL"] != "debug" {
		t.Errorf("refused %v, changed %v", p.refused, p.changed)
	}
	p = planCopies([]string{"staging"}, one(env("LOG_LEVEL=info")), one(env("LOG_LEVEL=info")), one(env("LOG_LEVEL=warn")), "app.env", nil)
	if len(p.refused) > 0 || len(p.changed) > 0 {
		t.Errorf("nothing edited: refused %v, changed %v", p.refused, p.changed)
	}
}

// A value live keeps as its own, from the person's production file, is not
// changed by a change to the base, so an edit to it in live's file is
// refused with the command that changes live with the person's say; a value
// live has from the base goes on the base as before.
func TestAnEditToLivesOwnValueIsRefusedWithTheCommandThatChangesIt(t *testing.T) {
	one := func(m map[string]string) map[string]map[string]string {
		return map[string]map[string]string{"live": m}
	}
	live := env("LOG_LEVEL=info", "desired_count=3")
	base := env("LOG_LEVEL=info")
	p := planCopies([]string{"live"}, one(live), one(env("LOG_LEVEL=info", "desired_count=5")), one(live), "app.tfvars", base)
	if len(p.refused) != 1 || !strings.Contains(p.refused[0], "desired_count is live's own") || !strings.Contains(p.refused[0], "cub mini set APP desired_count=5 --variant live") {
		t.Errorf("refused %v, changed %v", p.refused, p.changed)
	}
	p = planCopies([]string{"live"}, one(live), one(env("LOG_LEVEL=warn", "desired_count=3")), one(live), "app.tfvars", base)
	if len(p.refused) != 0 || p.changed["live"]["LOG_LEVEL"] != "warn" {
		t.Errorf("refused %v, changed %v", p.refused, p.changed)
	}
}
