package promote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// A starter kept in the hub is data: its definition is a structured Unit,
// so one default and its reason change with one cub function set, a query
// over the hub's Units finds the starters that set a key, and an app made
// earlier takes the new default without losing a value of its own.
// STARTER_LIVE_PACKAGE names an unpacked package.
func TestAStarterDefaultChangesWithOneFunctionSet(t *testing.T) {
	h := newStarterHub(t, "sdata")
	h.publish("team-api", teamAPI)
	if got := strings.TrimSpace(h.run("unit", "get", "--space", "starters", "team-api", "-o", "jq=.Unit.ToolchainType")); strings.Trim(got, `"`) != starter.HubToolchain {
		t.Fatalf("the starter is held as %s, not as data", got)
	}
	first := h.adopt(h.app("orders", map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "API_AUDIT_LOG=false\n"}))
	if !strings.Contains(first, "starters/team-api revision") {
		t.Fatalf("adopt did not use the hub's starter:\n%s", first)
	}
	if v := h.values("orders-base")["API_TIMEOUT_SECONDS"]; v != "10" {
		t.Fatalf("orders starts with API_TIMEOUT_SECONDS=%q", v)
	}

	// Which starters set this key: a query, not a search through files.
	asks := "defaults.*.key = 'API_TIMEOUT_SECONDS'"
	if out := h.run("unit", "list", "--space", "starters", "--where-data", asks, "-o", "jq=.[].Unit.Slug"); !strings.Contains(out, "team-api") {
		t.Fatalf("cub unit list --where-data %q does not find team-api:\n%s", asks, out)
	}

	// One default and its reason, one function set; then the owner approves.
	why := "A slow caller held every worker for ten seconds"
	h.run("function", "set", "--space", "starters", "--unit", "team-api", "--toolchain", starter.HubToolchain, "--change-desc", why,
		"--", "set-yq", `.version = 2 | (.defaults[] | select(.key == "API_TIMEOUT_SECONDS") | .value) = "5"`)
	h.run("changeorder", "create", "--space", "starters", "team-api-v2", "--in-scope-space", "starters", "--change-workflow", "workflows/starters-approval", "--description", why)
	h.run("variant", "approve", "starters", "--change-order", "starters/team-api-v2", "--note", "read it")
	if out := h.run("revision", "list", "team-api", "--space", "starters"); !strings.Contains(out, why) {
		t.Fatalf("the revision does not carry the reason:\n%s", out)
	}

	// An app made earlier is told, and takes the default once; its own
	// value stays its own.
	again := h.adopt(h.app("orders", map[string]string{".env": "API_AUDIT_LOG=false\n"}))
	if !strings.Contains(again, "wrote API_TIMEOUT_SECONDS=5") {
		t.Fatalf("the new default did not reach the starter's Unit:\n%s", again)
	}
	if v := h.values("orders-base")["API_AUDIT_LOG"]; v != "false" {
		t.Fatalf("orders' own API_AUDIT_LOG was changed to %q", v)
	}

	// The fleet, as data: which apps use the starter at which version, which
	// keys each sets itself, and which are behind the newest approved one.
	report := h.run("mini", "receipts", "orders", "--setup")
	for _, want := range []string{
		"Apps using team-api: orders at version 1",
		"orders sets API_AUDIT_LOG itself",
		"The newest version the hub approved is 2 (starters/team-api revision",
		"Behind it: orders",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("the setup report lacks %q:\n%s", want, report)
		}
	}
	if out := h.run("component", "list", "--where", "Annotations.confighub-mini.starter LIKE 'team-api@%'", "-o", "jq=.[].Component.Slug"); !strings.Contains(out, "orders") {
		t.Fatalf("the plain cub query does not find orders:\n%s", out)
	}
}

// A person who switches starters on is not asked for a folder: the package's
// starters are brought into the hub as version 1, behind the owner's
// approval, and from then on the hub is where adopt reads them. With the
// switch off, nothing is written.
func TestStartersComeFromTheHubNotAFolder(t *testing.T) {
	h := newBareStarterHub(t, "sseed")
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	was := packageStarters
	packageStarters = func() string { return filepath.Join(pkg, "starters") }
	t.Cleanup(func() { packageStarters = was })
	has := func(space string) bool {
		_, e := exec.Command(h.cub, "space", "get", space).CombinedOutput()
		return e == nil
	}

	// Off: no folder, no hub Space, no starter, and nothing written.
	said := h.adopt(h.app("plain", map[string]string{".env": "PORT=3000\n"}))
	if strings.Contains(said, "Starter") || has("starters-approved") {
		t.Fatalf("starters are off, and adopt wrote or said something about them:\n%s", said)
	}

	// An agent's session brings them in too, behind the approval the person
	// gives: the rule names the one who runs it, and the approval is left.
	for _, v := range []string{"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_THREAD_ID", "CUB_MINI_ARRIVAL_OWNER_CONFIG"} {
		t.Setenv(v, "")
	}
	t.Setenv("CUB_MINI_STARTERS", "on")
	t.Setenv("CLAUDECODE", "1")
	// The package's starters go into the hub, waiting for the owner.
	said = h.adopt(h.app("shop", map[string]string{".env": "PORT=3000\n"}))
	if !strings.Contains(said, "now in it, as version 1, waiting for your approval") || !strings.Contains(said, "cub variant approve starters-approved --all") {
		t.Fatalf("adopt did not bring the starters in and say how to approve them:\n%s", said)
	}
	units := h.run("unit", "list", "--space", "starters-approved", "--no-headers", "-o", "jq=.[].Unit.ToolchainType")
	if !strings.Contains(units, starter.HubToolchain) || strings.Contains(units, starter.LegacyToolchain) {
		t.Fatalf("the starters are not held as data:\n%s", units)
	}
	if strings.Contains(h.run("attestation", "list", "--space", "starters-approved"), "Approval") {
		t.Fatalf("something approved the starters but the owner")
	}
	// The one person on a mini seeds and approves, so the rule allows authors.
	if got := h.run("changeworkflow", "get", "--space", "workflows", "starters-approved-approval", "-o", "jq=.ChangeWorkflow.AttestationPrerequisites[0].AllowAuthors"); strings.TrimSpace(got) != "true" {
		t.Fatalf("the rule does not allow authors: %s", got)
	}
	if !strings.Contains(said, "Starter: web") {
		t.Fatalf("until the owner approves, adopt should use the package's web starter:\n%s", said)
	}

	// Approved, the hub is the source: the package's files are gone and the
	// next app is made from the hub's revision, with the setting empty too.
	h.run("variant", "approve", "starters-approved", "--all", "--note", "Read them")
	// Only the add-ons stay: they are programs, which the package carries.
	empty := t.TempDir()
	if err := os.Symlink(filepath.Join(pkg, "starters", "addons"), filepath.Join(empty, "addons")); err != nil {
		t.Fatal(err)
	}
	packageStarters = func() string { return empty }
	for _, setting := range []string{"on", ""} {
		t.Setenv("CUB_MINI_STARTERS", setting)
		said = h.adopt(h.app("blog"+setting, map[string]string{".env": "PORT=3001\n"}))
		if !strings.Contains(said, "starters-approved/web revision") {
			t.Fatalf("with setting %q adopt did not read the web starter from the hub:\n%s", setting, said)
		}
	}
	// Run again with the switch on, the hub is not seeded a second time.
	t.Setenv("CUB_MINI_STARTERS", "on")
	if again := h.adopt(h.app("blogon", map[string]string{".env": "PORT=3001\n"})); strings.Contains(again, "now in it") {
		t.Fatalf("the starters were brought in twice:\n%s", again)
	}
}

// A condition written in ConfigHub's own where language decides what the
// built-in tests decide, on the same folders, hostile ones among them.
// With the built-in refusals kept, a link that leaves the folder, a binary
// file, a file over 1 MiB and a key set to nothing do not fit either way.
func TestAWhereConditionDecidesWhatTheBuiltInTestsDecide(t *testing.T) {
	h := newBareStarterHub(t, "swhere")
	c, err := hubClient(h.cub)
	if err != nil {
		t.Fatal(err)
	}
	parse := func(body string) *starter.Manifest {
		m, err := starter.Parse("t.yaml", []byte("starter: api\nversion: 1\nabout: An API.\nowns: [API_]\ndefaults:\n  - {key: API_X, value: \"1\", reason: because}\nwires: {approval: live}\nlooks_for:\n"+body))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	pairs := []struct{ name, builtin, where string }{
		{"two files", "  files: [openapi.yaml, app.env]\n", "  where: \"files.* = 'openapi.yaml' AND files.* = 'app.env'\"\n"},
		{"a key", "  keys: [{file: app.env, key: API_PORT}]\n", "  where: \"keys.* = 'app.env:API_PORT'\"\n"},
		{"a file and a key", "  files: [openapi.yaml]\n  keys: [{file: app.env, key: API_PORT}]\n", "  where: \"files.* = 'openapi.yaml' AND keys.* = 'app.env:API_PORT'\"\n"},
		{"a nested key", "  keys: [{file: sub/cfg.json, key: db.host}]\n", "  where: \"keys.* = 'sub/cfg.json:db.host'\"\n"},
		{"a file the link leaves", "  files: [linked-openapi.yaml]\n", "  where: \"files.* = 'linked-openapi.yaml'\"\n"},
		{"a key in a binary file", "  keys: [{file: binary.env, key: API_PORT}]\n", "  where: \"keys.* = 'binary.env:API_PORT'\"\n"},
		{"a key in a file over 1 MiB", "  keys: [{file: big.env, key: API_PORT}]\n", "  where: \"keys.* = 'big.env:API_PORT'\"\n"},
		{"a key set to nothing", "  keys: [{file: app.env, key: EMPTY}]\n", "  where: \"keys.* = 'app.env:EMPTY'\"\n"},
	}
	folders := map[string]map[string]string{
		"empty":   {},
		"a match": {"openapi.yaml": "openapi: 3.0.0\n", "app.env": "API_PORT=80\n", "sub/cfg.json": `{"db":{"host":"x"}}`},
		"half":    {"openapi.yaml": "openapi: 3.0.0\n"},
		"hostile": {"app.env": "API_PORT=80\nEMPTY=\n", "binary.env": "API_PORT=80\x00\n", "big.env": "API_PORT=80\n" + strings.Repeat("A=1\n", 400000), "openapi.yaml": "x: 1\n"},
	}
	for fname, files := range folders {
		dir := h.app("w-"+strings.ReplaceAll(fname, " ", "-"), files)
		if fname == "hostile" {
			outside := filepath.Join(h.dir, "outside.env")
			os.WriteFile(outside, []byte("API_PORT=1\n"), 0o600)
			os.Symlink(outside, filepath.Join(dir, "linked-openapi.yaml"))
		}
		for _, p := range pairs {
			a := starter.Detect([]*starter.Manifest{parse(p.builtin)}, starter.Inputs{Dir: dir})[0]
			b := starter.Detect([]*starter.Manifest{parse(p.where)}, starter.Inputs{Dir: dir, Where: whereOnHub(c)})[0]
			if a.Matched != b.Matched {
				t.Errorf("%s on %q: the built-in test says %v (%v), the where condition says %v (%v)", p.name, fname, a.Matched, a.Missing, b.Matched, b.Missing)
			}
		}
	}
	// What was asked of the hub is not left in it.
	if out := h.run("unit", "list", "--space", "starters-facts", "-o", "jq=length"); strings.TrimSpace(out) != "0" {
		t.Errorf("facts were left in the hub: %s", out)
	}
	// A dry run shows the facts, and no hub object is left of it.
	t.Setenv("CUB_MINI_STARTERS", h.folder)
	os.MkdirAll(h.folder, 0o700)
	os.WriteFile(filepath.Join(h.folder, "api.yaml"), []byte("starter: api\nversion: 1\nabout: An API.\nowns: [API_]\ndefaults:\n  - {key: API_X, value: \"1\", reason: because}\nwires: {approval: live}\nlooks_for:\n  where: \"files.* = 'openapi.yaml' AND keys.* = 'app.env:API_PORT'\"\n"), 0o600)
	var e error
	said := capture(t, func() {
		e = Adopt(h.cub, []string{h.app("api", map[string]string{"openapi.yaml": "x: 1\n", "app.env": "API_PORT=80\n"}), "--name", "api", "--dry-run"})
	})
	if !strings.Contains(said, "Asking the hub made one temporary Unit in starters-facts and deleted it. Nothing of the app was written.") {
		t.Errorf("a dry run does not say it made and deleted a temporary Unit:\n%s", said)
	}
	if out := h.run("unit", "list", "--space", "starters-facts", "-o", "jq=length"); strings.TrimSpace(out) != "0" {
		t.Errorf("the dry run left the temporary Unit in the hub: %s", out)
	}
	if e != nil || !strings.Contains(said, "Starter api asks the hub") || !strings.Contains(said, "app.env:API_PORT") || !strings.Contains(said, "where \"files.* = 'openapi.yaml' AND keys.* = 'app.env:API_PORT'\" holds") {
		t.Fatalf("a dry run does not show the facts and the answer: %v\n%s", e, said)
	}
}

// A new approved version of a starter goes to every app that uses it as one
// set of changes: staging at once, each app's production behind its own
// approval, with one command and no loop the person runs.
func TestAStarterVersionGoesToEveryAppInOneCommand(t *testing.T) {
	h := newBareStarterHub(t, "sfleet")
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CUB_MINI_STARTERS", "on")
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	was := packageStarters
	packageStarters = func() string { return filepath.Join(pkg, "starters") }
	t.Cleanup(func() { packageStarters = was })
	h.adopt(h.app("shop", map[string]string{".env": "PORT=3000\nREPLICAS=5\n"}))
	h.run("variant", "approve", "starters-approved", "--all", "--note", "Read them")
	h.adopt(h.app("blog", map[string]string{".env": "PORT=3001\n"}))
	h.adopt(h.app("cart", map[string]string{".env": "PORT=3002\n"}))

	why := "Three instances: two went down together in an outage"
	h.run("function", "set", "--space", "starters-base", "--unit", "web", "--toolchain", starter.HubToolchain, "--change-desc", why,
		"--", "set-yq", `.version = 2 | (.defaults[] | select(.key == "REPLICAS") | .value) = "3"`)
	h.run("changeorder", "create", "--space", "starters-base", "web-v2", "--in-scope-space", "starters-approved", "--change-workflow", "workflows/starters-approved-approval", "--description", why)
	h.run("mini", "approve", "starters-base/web-v2", "--yes", "--note", "read it")
	h.adopt(h.app("cart", map[string]string{".env": "PORT=3002\n"})) // writes version 2 into the starter's Unit

	var upErr error
	said := capture(t, func() { upErr = Upgrade(h.cub, []string{"pattern-web/web-service", "--change-desc", why, "--fleet"}) })
	if upErr != nil {
		t.Fatalf("cub mini upgrade --fleet: %v\n%s", upErr, said)
	}
	for _, app := range []string{"blog", "cart", "shop"} {
		if got := h.values(app + "-staging")["REPLICAS"]; (app != "shop" && got != "3") || (app == "shop" && got != "5") {
			t.Errorf("%s-staging holds REPLICAS=%q after the fleet promotion\n%s", app, got, said)
		}
		if got := h.values(app + "-live")["REPLICAS"]; got != "2" {
			t.Errorf("%s-live took it without its approval: REPLICAS=%q\n%s", app, got, said)
		}
	}
	waiting := h.run("changeorder", "list", "--where", "Slug LIKE 'fleet-%'", "--no-headers")
	for _, app := range []string{"blog", "cart", "shop"} {
		if !strings.Contains(waiting, app+"-base") {
			t.Errorf("%s has no change order of its own for production:\n%s", app, waiting)
		}
	}
	// Approving one app's production reaches that app and no other.
	order := strings.Fields(strings.SplitN(waiting, "\n", 2)[0])
	h.run("mini", "approve", order[1]+"/"+order[0], "--yes", "--note", "read it")
	live := 0
	for _, app := range []string{"blog", "cart"} {
		if h.values(app + "-live")["REPLICAS"] == "3" {
			live++
		}
	}
	if live > 1 {
		t.Errorf("one approval reached %d apps' production", live)
	}
}

// A hub that kept its starters as Units of the Space starters gets the
// Component and its approved Variant made from their accepted versions,
// behind the owner's approval. Until the owner approves, the versions are
// read from where they were; after, from the Variant.
func TestStartersKeptAsUnitsMoveToTheComponentOnApproval(t *testing.T) {
	h := newStarterHub(t, "smove")
	t.Setenv("CLAUDECODE", "")
	h.publish("team-api", teamAPI)
	has := func(space string) bool {
		_, e := exec.Command(h.cub, "space", "get", space).CombinedOutput()
		return e == nil
	}
	said := h.adopt(h.app("orders", map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "API_AUDIT_LOG=false\n"}))
	if !has("starters-approved") || !strings.Contains(said, "now also made as the Component starters") {
		t.Fatalf("the starters were not made as a Component:\n%s", said)
	}
	if !strings.Contains(said, "starters/team-api revision") {
		t.Fatalf("until approved, the versions are read from where they were:\n%s", said)
	}
	h.run("variant", "approve", "starters-approved", "--all", "--note", "Read them")
	said = h.adopt(h.app("billing", map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "API_AUDIT_LOG=true\n"}))
	if !strings.Contains(said, "starters-approved/team-api revision") {
		t.Fatalf("after approval the versions are read from the Variant:\n%s", said)
	}
	if strings.Contains(said, "now also made") {
		t.Fatalf("moved twice:\n%s", said)
	}
}

// An approval by the one who wrote the starter counts for adopt only where
// the hub's own rule counts it: with authors not allowed, adopt does not use
// the starter and says how to allow it; once allowed, it uses it.
func TestAnAuthorsApprovalIsCountedAsTheHubsRuleCountsIt(t *testing.T) {
	h := newStarterHub(t, "sauthor")
	t.Setenv("CLAUDECODE", "")
	h.run("changeworkflow", "update", "--space", "workflows", "starters-approval", "--attestation-prerequisite-allow-authors", "approval=false")
	h.publish("team-api", teamAPI)
	app := map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "API_AUDIT_LOG=false\n"}
	said := h.adopt(h.app("orders", app))
	if strings.Contains(said, "Kept in the hub: version 1") || !strings.Contains(said, "who wrote it, and workflows/starters-approval does not count an author's approval") {
		t.Fatalf("adopt used a starter the hub's rule does not count, or did not say why:\n%s", said)
	}
	h.run("changeworkflow", "update", "--space", "workflows", "starters-approval", "--attestation-prerequisite-allow-authors", "approval=true")
	said = h.adopt(h.app("billing", app))
	if !strings.Contains(said, "Kept in the hub: version 1 is starters/team-api revision") {
		t.Fatalf("with authors allowed, adopt did not use the starter:\n%s", said)
	}
}
