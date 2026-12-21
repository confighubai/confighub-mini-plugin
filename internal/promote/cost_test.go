package promote

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// A turn's cost is kept beside the revision it made in each Unit, once: a
// Unit that already has the turn's cost, because the change was kept twice,
// is left as it is, and nothing but figures and names is sent.
func TestACostIsKeptOnceAUnit(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\nshift 2\necho \"$*\" >> " + log + "\ncase \"$1 $2\" in\n  \"attestation list\") cat " + filepath.Join(dir, "held") + " 2>/dev/null || echo '[]' ;;\nesac\n"
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "test"}
	cost := journal.TurnCost{Key: "night@2026-11-11T09:00:00Z", Session: "night", Start: time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC),
		Usage: journal.Usage{Models: []string{"claude-opus-5-5"}, Calls: 2, Input: 5, CacheRead: 100, Output: 7}}
	held := `[{"Attestation": {"Type": "ModelUse", "Claims": {"confighub.com/turn": "night@2026-11-11T09:00:00Z", "confighub.com/unit": "worker"}}}]`
	if err := os.WriteFile(filepath.Join(dir, "held"), []byte(held), 0o600); err != nil {
		t.Fatal(err)
	}
	note, err := AttachCost(c, "shop-local", map[string]int{"api": 4, "worker": 7}, cost)
	if err != nil {
		t.Fatal(err)
	}
	if note != "its cost kept with api revision 4; its cost already with worker" {
		t.Errorf("said %q", note)
	}
	b, _ := os.ReadFile(log)
	var creates []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(l, "attestation create") {
			creates = append(creates, l)
		}
	}
	if len(creates) != 1 {
		t.Fatalf("want one attestation made, got %d:\n%s", len(creates), b)
	}
	for _, want := range []string{"--space shop-local", "--where Slug = 'api'", "--revision 4", "--type ModelUse",
		"--claim confighub.com/tokens-in=105", "--claim confighub.com/tokens-in-cache-read=100", "--claim confighub.com/tokens-out=7",
		"--claim confighub.com/calls=2", "--claim confighub.com/turn=night@2026-11-11T09:00:00Z", "--claim confighub.com/unit=api", "--claim confighub.com/revision=4"} {
		if !strings.Contains(creates[0], want) {
			t.Errorf("the attestation does not have %q: %s", want, creates[0])
		}
	}
	var claims []string
	for _, f := range strings.Split(creates[0], "--claim ")[1:] {
		claims = append(claims, strings.SplitN(f, "=", 2)[0])
	}
	sort.Strings(claims)
	for _, k := range claims {
		if !strings.HasPrefix(k, "confighub.com/") {
			t.Errorf("a claim outside confighub.com: %s", k)
		}
	}
}
