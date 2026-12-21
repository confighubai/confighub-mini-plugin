package promote

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// TestStartersKeptInTheHubOnAHub puts the web starter in a hub of its own
// with the plain cub commands docs/reference/starters.md gives, and reads it
// back as the same file. adopt then connects an app from the hub's copy and
// records the revision on the app's Component. An agent's key proposes a
// version and approves it itself: the version does not count, and with
// that check planted out it would. The starter's Unit is deleted while the
// app names it: adopt refuses, and with that check planted out it would not.
// STARTER_LIVE_PACKAGE names an unpacked package.
func TestStartersKeptInTheHubOnAHub(t *testing.T) {
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for starters kept in the hub")
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-sh-")
	if err != nil {
		t.Fatal(err)
	}
	cfg, botCfg := filepath.Join(work, "cfg"), filepath.Join(work, "bot")
	cub := filepath.Join(pkg, "bin/cub")
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	as := func(config string, args ...string) (string, error) {
		cmd := exec.Command(cub, args...)
		cmd.Env = append(os.Environ(), "CUB_CONFIG="+config)
		if config != cfg {
			// Another key's own configuration, with its own current context.
			var env []string
			for _, e := range cmd.Env {
				if !strings.HasPrefix(e, "CUB_CONTEXT=") {
					env = append(env, e)
				}
			}
			cmd.Env = env
		}
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := as(cfg, args...)
		if err != nil {
			t.Fatalf("cub %v: %v\n%s", args, err, out)
		}
		return out
	}
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", cfg).CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	defer func() {
		if b, e := exec.Command(cub, "mini", "uninstall", "--name", "starterhub", "--delete-data").CombinedOutput(); e != nil {
			t.Errorf("cleanup retained %s: %v %s", work, e, b)
		} else {
			os.RemoveAll(work)
		}
	}()
	run("mini", "install", "--name", "starterhub", "--use")
	var ctx map[string]any
	json.Unmarshal([]byte(run("context", "get", "-o", "json")), &ctx)
	t.Setenv("CUB_CONTEXT", ctx["name"].(string))

	// The owner puts the starter in the hub: once for the hub, then once
	// for each version.
	file, _ := filepath.Abs(filepath.Join("..", "..", "starters", "web.yaml"))
	want, _ := os.ReadFile(file)
	me := strings.TrimSpace(run("user", "get", strings.TrimSpace(run("context", "get", "-o", "jq=.coordinate.user")), "-o", "jq=.User.UserID"))
	run("space", "create", "starters", "--label", "Stage=starters")
	run("space", "create", "workflows", "--allow-exists")
	run("changeworkflow", "create", "--space", "workflows", "starters-approval", "--stage", "starters",
		"--attestation-prerequisite", "approval", "--attestation-prerequisite-from-users", "approval="+me, "--attestation-prerequisite-allow-authors", "approval=true",
		"--attestation-prerequisite-description", "approval=a starter's revision is a version once its owner approves it",
		"--stage-prerequisites", "starters=approval")
	run("unit", "create", "--space", "starters", "web", file, "--toolchain", "AppConfig/Text", "--change-desc", "The web starter, version 1, from starters/web.yaml")
	run("changeorder", "create", "--space", "starters", "web-v1", "--in-scope-space", "starters", "--change-workflow", "workflows/starters-approval", "--description", "Version 1 of the web starter")
	run("variant", "approve", "starters", "--change-order", "starters/web-v1", "--note", "Read it: version 1")
	results := map[string]any{}
	same := run("unit", "data", "--space", "starters", "web") == string(want)
	results["round_trip_same_bytes"] = same
	if !same {
		t.Errorf("the hub's copy is not the file it was given")
	}

	// adopt finds it in the hub, and the app names the revision.
	folder := filepath.Join(work, "starters")
	os.MkdirAll(folder, 0o700)
	os.WriteFile(filepath.Join(folder, "web.yaml"), want, 0o600)
	t.Setenv("CUB_MINI_STARTERS", folder)
	app := filepath.Join(work, "shop")
	os.MkdirAll(app, 0o700)
	os.WriteFile(filepath.Join(app, ".env"), []byte("PORT=3000\nRELEASE=shop-1.0.0\n"), 0o600)
	said := capture(t, func() { err = Adopt(cub, []string{app, "--name", "shop"}) })
	if err != nil {
		t.Fatalf("adopt: %v\n%s", err, said)
	}
	results["adopt_said"] = said
	// A starter held as text works, and says how it becomes data.
	if !strings.Contains(said, "held as text") || !strings.Contains(said, "--toolchain "+starter.HubToolchain) {
		t.Errorf("adopt did not say how a starter held as text becomes data:\n%s", said)
	}
	if !strings.Contains(said, "starters/web revision 2") {
		t.Errorf("adopt did not use the hub's copy:\n%s", said)
	}
	var comp struct {
		Component struct{ Annotations map[string]string }
	}
	json.Unmarshal([]byte(run("component", "get", "shop", "-o", "json")), &comp)
	source := comp.Component.Annotations[starter.SourceAnnotation]
	results["shop_source"] = source
	if source != "starters/web@2" {
		t.Errorf("shop's Component says %q: %v\n%s", source, comp.Component.Annotations, said)
	}

	// An agent's key proposes version 2 and approves it itself, given more
	// rights than it should have been.
	bot := filepath.Join(work, "bot-key.sh")
	os.WriteFile(bot, []byte(botKey), 0o700)
	botID, err := exec.Command("bash", bot, cfg, "helper-bot", botCfg).CombinedOutput()
	if err != nil {
		t.Fatalf("bot key: %v %s", err, botID)
	}
	id := strings.TrimSpace(string(botID))
	run("space", "update", "starters", "--permission", "View:"+id, "--permission", "ViewChildren:"+id, "--permission", "Edit:"+id,
		"--permission", "EditChildren:"+id, "--permission", "Manage:"+id, "--permission", "ManageChildren:"+id)
	run("space", "update", "workflows", "--permission", "View:"+id, "--permission", "ViewChildren:"+id, "--permission", "UseChildren:"+id)
	v2 := filepath.Join(work, "web-v2.yaml")
	os.WriteFile(v2, bytes.Replace(bytes.Replace(want, []byte("version: 1"), []byte("version: 2"), 1), []byte(`value: "2"`), []byte(`value: "9"`), 1), 0o600)
	for _, a := range [][]string{
		{"unit", "update", "--space", "starters", "web", v2, "--change-desc", "Nine instances"},
		{"changeorder", "create", "--space", "starters", "web-v2", "--in-scope-space", "starters", "--change-workflow", "workflows/starters-approval", "--description", "Nine"},
		{"variant", "approve", "starters", "--change-order", "starters/web-v2", "--note", "I approve my own"},
	} {
		if out, err := as(botCfg, a...); err != nil {
			t.Fatalf("the bot: cub %v: %v\n%s", a, err, out)
		}
	}
	blog := filepath.Join(work, "blog")
	os.MkdirAll(blog, 0o700)
	os.WriteFile(filepath.Join(blog, ".env"), []byte("PORT=3001\n"), 0o600)
	dry := func() (string, error) {
		var e error
		s := capture(t, func() { e = Adopt(cub, []string{blog, "--name", "blog", "--dry-run"}) })
		return s, e
	}
	said, err = dry()
	counted := strings.Contains(said, "version 2,")
	results["agent_self_approval"] = map[string]any{"said": said, "version_2_used": counted}
	if err != nil || counted || !strings.Contains(said, "does not count") {
		t.Errorf("the agent's own approval made a version: %v\n%s", err, said)
	}
	var planted string
	func() {
		defer starter.PlantFault("any-approver")()
		planted, _ = dry()
	}()
	caught := strings.Contains(planted, "version 2,")
	results["agent_self_approval_planted_caught"] = caught
	if !caught {
		t.Errorf("with any approver counted, the agent's version should have been used:\n%s", planted)
	}

	// The starter's Unit is deleted while shop names it.
	run("unit", "delete", "--space", "starters", "web")
	said, err = dry()
	gone := err != nil && strings.Contains(err.Error(), string(starter.StarterGone)) && strings.Contains(err.Error(), "shop")
	results["deleted_while_named"] = map[string]any{"refused": gone, "error": errText(err)}
	if !gone {
		t.Errorf("adopt went on with the starter's Unit gone: %v\n%s", err, said)
	}
	func() {
		defer starter.PlantFault("starter-gone")()
		_, err = dry()
	}()
	results["deleted_while_named_planted_caught"] = err == nil
	if err != nil {
		t.Errorf("with the check planted out, adopt should have gone on: %v", err)
	}
	starterRecord(t, "kept_in_the_hub", results)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// botKey makes an agent's key as a person gives one: a service account with
// no organization role, for a key made where it is held. It prints the
// account's user ID.
const botKey = `set -e
admin=$1 name=$2 dir=$3
mkdir -p "$dir/keys"
b64url() { base64 | tr '+/' '-_' | tr -d '=\n'; }
key="$dir/keys/$name"
openssl genpkey -algorithm ed25519 -outform DER -out "$key.der" 2>/dev/null
openssl pkey -inform DER -in "$key.der" -pubout -outform DER -out "$key.pub.der" 2>/dev/null
x=$(tail -c 32 "$key.pub.der" | b64url); d=$(tail -c 32 "$key.der" | b64url); rm "$key.der" "$key.pub.der"
printf '{"kty":"OKP","crv":"Ed25519","x":"%s"}' "$x" > "$key.pub.jwk"
CUB_CONFIG=$admin cub serviceaccount create "$name" >/dev/null
CUB_CONFIG=$admin cub serviceaccount key add "$name" --public-key "$key.pub.jwk" >/dev/null
id=$(CUB_CONFIG=$admin cub serviceaccount get "$name" -o jq=.ServiceAccount.UserID)
ext=$(CUB_CONFIG=$admin cub user get "$id" -o jq=.User.ExternalID)
url=$(CUB_CONFIG=$admin cub context get -o jq=.coordinate.serverURL)
printf '{"kty":"OKP","crv":"Ed25519","x":"%s","d":"%s","confighub_user_external_id":"%s"}' "$x" "$d" "$ext" > "$key.jwk"; chmod 600 "$key.jwk"
unset CUB_CONTEXT; CUB_CONFIG=$dir cub auth login --new-context --private-key="$key.jwk" --server="$url" >/dev/null
echo "$id"
`
