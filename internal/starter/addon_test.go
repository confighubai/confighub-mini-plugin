package starter

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// copyTree copies a test folder, links and modes as they are, so that a
// test can change its copy.
func copyTree(t *testing.T, from string) string {
	t.Helper()
	to := t.TempDir()
	err := filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		case info.IsDir():
			return os.MkdirAll(dst, 0o755)
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(dst, b, info.Mode().Perm())
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return to
}

// TestANewProviderIsOneAddonFolderAndOneStarterFile loads a starters
// folder for a provider cub mini has no code for, finds the provider by
// what its add-on declares, and plans its delivery; with the add-on's
// folder taken out, the starter is refused by name.
func TestANewProviderIsOneAddonFolderAndOneStarterFile(t *testing.T) {
	folder := copyTree(t, filepath.Join("testdata", "new-provider"))
	ms, err := LoadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	m := ms[0]
	if m.ProviderAddon() == nil || m.DeliveryAddon() == nil || m.DeliveryAddon().ProgramPath() != filepath.Join(folder, "addons", "pagehost", "deliver") {
		t.Fatalf("the starter's add-ons were not found: %+v", m)
	}
	root := write(t, map[string]string{".pagehost-stand-in": "stand-in\n"})
	linked := map[string]string{".pagehost/site.json": `{"site":{"id":"site_fixture"}}`, ".env.production": "PAGE_TITLE=shop\n"}
	type world struct {
		name  string
		files map[string]string
		root  string
		want  bool
	}
	worlds := []world{
		{"linked, with its stand-in", linked, root, true},
		{"not linked", map[string]string{".env.production": "PAGE_TITLE=shop\n"}, root, false},
		{"linked to no site", map[string]string{".pagehost/site.json": `{"site":{}}`, ".env.production": "x=1\n"}, root, false},
		{"a stand-in without its mark", linked, t.TempDir(), false},
	}
	var lines []string
	for _, w := range worlds {
		got := Detect(ms, Inputs{Dir: write(t, w.files), ProviderRoot: w.root})[0]
		if got.Matched != w.want {
			t.Errorf("%s: matched %t (found %v, missing %v)", w.name, got.Matched, got.Found, got.Missing)
		}
		lines = append(lines, w.name+": "+strings.Join(append(got.Found, got.Missing...), "; "))
	}
	p, err := Make(Detect(ms, Inputs{Dir: write(t, linked), ProviderRoot: root}), nil)
	if err != nil || p == nil {
		t.Fatalf("no plan: %v", err)
	}
	wired := strings.Join(p.Wired("shop"), "\n")
	if !strings.Contains(wired, "names the pagehost add-on as what delivers shop-live to production") {
		t.Fatalf("the plan does not name the add-on: %s", wired)
	}
	os.RemoveAll(filepath.Join(folder, "addons", "pagehost"))
	_, err = LoadDir(folder)
	var r *Refused
	if !errors.As(err, &r) || !r.Has(UnknownAddon) {
		t.Fatalf("with the add-on's folder taken out, the starter is not refused as naming an unknown add-on: %v", err)
	}
	record(t, "new_provider", map[string]any{"worlds": lines, "wired": p.Wired("shop"), "without_the_addon": err.Error()})
}

// The packaged provider and worker adapters use the public add-on format.
func TestTheShippedProvidersAreAddonsInTheStartersFolder(t *testing.T) {
	addons, err := LoadAddons(filepath.Join("..", "..", "starters", AddonsFolder))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for n := range addons {
		names = append(names, n)
	}
	sort.Strings(names)
	if strings.Join(names, " ") != "parameter-store temporal-worker unikraft vercel" {
		t.Fatalf("add-ons: %v", names)
	}
	ms := shipped(t)
	for _, n := range []string{"vercel", "parameter-store", "unikraft"} {
		if m := byName(ms, n); m.ProviderAddon() == nil || m.ProviderAddon().Addon != addons[n].Addon {
			t.Errorf("%s does not use the %s add-on", n, n)
		}
	}
}

type hostileAddon struct {
	dir, refusal, fault string
}

func hostileAddons(t *testing.T) []hostileAddon {
	dirs, _ := filepath.Glob(filepath.Join("testdata", "hostile-addons", "*"))
	var out []hostileAddon
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, "case.txt"))
		if err != nil {
			t.Fatal(err)
		}
		head := strings.TrimSpace(strings.TrimPrefix(string(b), "refused: "))
		refusal, fault, _ := strings.Cut(head, "; fault: ")
		out = append(out, hostileAddon{d, refusal, fault})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out
}

func refusedAddonFor(t *testing.T, folder string) []Refusal {
	_, err := LoadDir(folder)
	var r *Refused
	if !errors.As(err, &r) {
		return nil
	}
	var why []Refusal
	for _, p := range r.Problems {
		why = append(why, p.Refusal)
	}
	return why
}

// TestHostileAddonsAreRefusedForTheirStatedReason loads each hostile
// starters folder, whose add-on declaration or starter must be refused for
// the one reason its case states and no other, then plants the fault that
// takes that check out and sees it no longer refused for it.
func TestHostileAddonsAreRefusedForTheirStatedReason(t *testing.T) {
	hs := hostileAddons(t)
	if len(hs) < 10 {
		t.Fatalf("%d hostile add-ons; ten or more are kept", len(hs))
	}
	type result struct {
		Case, Refusal, Fault string
		Before, After        []Refusal
		Caught               bool
	}
	var results []result
	for _, h := range hs {
		folder := copyTree(t, h.dir)
		before := refusedAddonFor(t, folder)
		if len(before) != 1 || string(before[0]) != h.refusal {
			t.Errorf("%s: refused for %v, not for %s alone", filepath.Base(h.dir), before, h.refusal)
		}
		var after []Refusal
		plant(h.fault, func() { after = refusedAddonFor(t, folder) })
		caught := true
		for _, r := range after {
			if string(r) == h.refusal {
				caught = false
			}
		}
		if !caught {
			t.Errorf("%s: still refused for %s with %s planted", filepath.Base(h.dir), h.refusal, h.fault)
		}
		results = append(results, result{filepath.Base(h.dir), h.refusal, h.fault, before, after, caught})
	}
	record(t, "hostile_addons", results)
}

// A provider whose live delivery is selected with --live gives that hint only
// to a folder linked to the provider: a plain web app with no link is told it
// is not linked, as before, and a linked one with --live fits.
func TestTheLiveHintIsOnlyForALinkedFolder(t *testing.T) {
	folder := copyTree(t, filepath.Join("..", "..", "starters"))
	// The live program is built into the package; a stand-in serves here.
	if err := os.WriteFile(filepath.Join(folder, "addons", "vercel", "vercel-delivery"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ms, err := LoadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	m := byName(ms, "vercel")
	web := map[string]string{".env": "PORT=8080\n", "server.js": "process.env.PORT\n"}
	linked := map[string]string{".env": "PORT=8080\n", ".vercel/project.json": `{"projectId":"prj_1","orgId":"team_1"}`}
	for _, c := range []struct {
		name  string
		files map[string]string
		live  bool
		why   string
		fits  bool
	}{
		{"a web app with no link", web, false, "no .vercel/project.json: the folder is not linked to a vercel project", false},
		{"a web app with no link, with --live", web, true, "no .vercel/project.json: the folder is not linked to a vercel project", false},
		{"a linked folder without --live", linked, false, "pass --live to select the linked vercel add-on", false},
		{"a linked folder with --live", linked, true, ".vercel/project.json links an app to vercel for live delivery", true},
	} {
		why, fits := providerLinked(m, Inputs{Dir: write(t, c.files), Live: c.live})
		if why != c.why || fits != c.fits {
			t.Errorf("%s: %q %t, not %q %t", c.name, why, fits, c.why, c.fits)
		}
	}
}
