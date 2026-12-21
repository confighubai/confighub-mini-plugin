package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// holdFolder is an app folder with no hub, and a way to send the hook a
// command an agent is about to run in it.
func holdFolder(t *testing.T) (string, func(session, command string) string) {
	t.Helper()
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_CHANGES_DIR", "")
	t.Setenv("CUB_SERVER", "")
	t.Setenv("WORKSPACE_ID", "")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv(HoldProductionEnv, "")
	return project, func(session, command string) string {
		b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": project, "hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": command}})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
}

func held(out string) bool { return strings.Contains(out, `"permissionDecision":"deny"`) }

func TestAnAgentsDirectProductionChangeIsHeldOnce(t *testing.T) {
	cases := []struct {
		command, says string
	}{
		{"fly secrets set RATE_LIMIT=200 -a shop", "RATE_LIMIT on the Fly app shop"},
		{"heroku config:set RATE_LIMIT=200 WORKERS=4 --app shop", "RATE_LIMIT, WORKERS on the Heroku app shop"},
		{"echo 200 | vercel env add RATE_LIMIT production", "RATE_LIMIT on Vercel's production environment"},
		{"unikraft instances run -e RATE_LIMIT=200 --name shop shop:latest", "RATE_LIMIT on the Unikraft instance shop"},
		{"fly secrets set WORKERS=4", "WORKERS on the Fly app shop"},
		{"heroku config:set WORKERS=4", "WORKERS on the Heroku app this folder deploys to"},
	}
	not := []string{
		"fly secrets set RATE_LIMIT=200 -a shop-staging",
		"heroku config:set RATE_LIMIT=200 -a shop-pr-42",
		"heroku config:set RATE_LIMIT=200 -r staging",
		"echo 200 | vercel env add RATE_LIMIT preview",
		"fly secrets list -a shop",
		"git status",
	}
	for _, fault := range []string{"", "hold-off", "hold-staging-apps", "hold-every-time", "hold-any-vercel-environment", "hold-app-from-path"} {
		t.Run("planted="+fault, func(t *testing.T) {
			planted = fault
			defer func() { planted = "" }()
			project, send := holdFolder(t)
			if err := os.WriteFile(filepath.Join(project, "fly.toml"), []byte("app = \"shop\"\nprimary_region = \"ams\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			ok := true
			wantHint := "/confighub:staging"
			if preferCloudHubHoldHint() {
				wantHint = "Cloud Hub"
			}
			for _, c := range cases {
				out := send("s1", c.command)
				if !held(out) || !strings.Contains(out, "changes production directly") || !strings.Contains(out, c.says) || !strings.Contains(out, wantHint) {
					ok = false
					if fault == "" {
						t.Errorf("%s: not held, or not said: %s", c.command, out)
					}
				}
				// The same command again goes ahead: the person decides.
				if again := send("s1", c.command); held(again) {
					ok = false
					if fault == "" {
						t.Errorf("%s: held a second time", c.command)
					}
				}
			}
			for _, c := range not {
				if out := send("s1", c); held(out) {
					ok = false
					if fault == "" {
						t.Errorf("%s: held, but it changes no production: %s", c, out)
					}
				}
			}
			if fault != "" && ok {
				t.Errorf("with the planted fault, the hold should be wrong")
			}
		})
	}
}

func TestTheHoldCanBeTurnedOff(t *testing.T) {
	_, send := holdFolder(t)
	t.Setenv(HoldProductionEnv, "0")
	if out := send("s1", "fly secrets set RATE_LIMIT=200 -a shop"); held(out) {
		t.Errorf("held with %s=0: %s", HoldProductionEnv, out)
	}
	t.Setenv(HoldProductionEnv, "")
	t.Setenv(RecordEnv, "0")
	if out := send("s2", "fly secrets set RATE_LIMIT=200 -a shop"); held(out) {
		t.Errorf("held with %s=0: %s", RecordEnv, out)
	}
}

func TestWithAHubTheAgentIsToldToProposeTheChange(t *testing.T) {
	for _, fault := range []string{"", "hold-ignores-hub"} {
		t.Run("planted="+fault, func(t *testing.T) {
			planted = fault
			defer func() { planted = "" }()
			project, send := holdFolder(t)
			if err := WriteAdoptedNote(project, AdoptedNote{Name: "shop"}); err != nil {
				t.Fatal(err)
			}
			out := send("s1", "fly secrets set RATE_LIMIT=200 -a shop")
			ok := held(out) && strings.Contains(out, "kept in the hub as shop") &&
				strings.Contains(out, `cub mini set shop RATE_LIMIT=VALUE --variant live --change-desc \"WHY\"`) &&
				strings.Contains(out, "Approving puts it live on Fly") && !strings.Contains(out, "/confighub:staging")
			if fault == "" && !ok {
				t.Errorf("the agent should be told to propose it to the hub:\n%s", out)
			}
			if fault != "" && ok {
				t.Errorf("with the hub ignored, the agent should not be told to propose it")
			}

			// A credential is not kept in the hub: the person sets it.
			out = send("s1", "fly secrets set STRIPE_SECRET_KEY=sk_" + "live_x -a shop")
			if fault == "" && (!held(out) || !strings.Contains(out, "STRIPE_SECRET_KEY is a credential, which the hub does not keep") || strings.Contains(out, "cub mini set")) {
				t.Errorf("a credential should be left to the person:\n%s", out)
			}
		})
	}
}

func TestHoldCatchesNpxAndImportAndDeployEnvAndRequiresNextPrompt(t *testing.T) {
	project, _ := holdFolder(t)
	sendEv := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Host-mention prompt in unattached repo gives Claude a one-line ConfigHub hint.
	hint := sendEv("s-host", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Put this on Vercel and set the production cache to 60 seconds."})
	wantHostSetup := "/confighub:staging"
	if preferCloudHubHoldHint() {
		wantHostSetup = "Cloud Hub"
	}
	if !strings.Contains(hint, wantHostSetup) || !strings.Contains(hint, "vercel link") {
		t.Errorf("expected host deploy hint on UserPromptSubmit, got: %s", hint)
	}

	// All newly covered production command forms must be held on first attempt.
	for i, cmd := range []string{
		"npx vercel env add CACHE_SECONDS production",
		"npx --yes vercel@latest deploy --prod -e CACHE_SECONDS=60",
		"pnpm dlx vercel env add CACHE_SECONDS production",
		"bunx vercel deploy --prod -e CACHE_SECONDS=60",
		"fly secrets import -a shop-production < .env.production",
		"fly deploy -a shop-production -e CACHE_SECONDS=60",
	} {
		sid := "s-new-" + string(rune('a'+i))
		sendEv(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Sort out prod settings"})
		first := sendEv(sid, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
		if !held(first) {
			t.Errorf("%q: expected hold on first attempt, got: %s", cmd, first)
		}
		// Same-turn retry without a new user prompt must STAY held!
		sameTurn := sendEv(sid, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
		if !held(sameTurn) {
			t.Errorf("%q: same-turn retry bypassed hold without new user prompt: %s", cmd, sameTurn)
		}
		// After the user confirms in a new prompt, the command goes ahead.
		sendEv(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Yes, go ahead and run it."})
		afterPrompt := sendEv(sid, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
		if held(afterPrompt) {
			t.Errorf("%q: still held after user confirmed in next prompt: %s", cmd, afterPrompt)
		}
	}
}

func TestHoldVercelShortProdEnvAndNpmExecAndStrictConfirmation(t *testing.T) {
	project, _ := holdFolder(t)
	sendEv := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Plain code-only vercel --prod (no env flags) must remain allowed.
	for _, allowed := range []string{
		"vercel --prod",
		"vercel deploy --prod",
		"npx vercel --prod",
		"npm exec vercel -- --prod",
		"vercel -e CACHE_SECONDS=60",
	} {
		sendEv("s-allow", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Deploy code"})
		if out := sendEv("s-allow", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": allowed}}); held(out) {
			t.Errorf("%q: plain code-only or non-prod deploy should NOT be held, got: %s", allowed, out)
		}
	}

	// Short vercel --prod env/build-env flags and npm exec wrappers must be held.
	mustHold := []string{
		"vercel --prod -e CACHE_SECONDS=60",
		"vercel --prod --env CACHE_SECONDS=60",
		"vercel --prod -b CACHE_SECONDS=60",
		"vercel --prod --build-env CACHE_SECONDS=60",
		"vercel --target production -e CACHE_SECONDS=60",
		"npx vercel --prod -e CACHE_SECONDS=60",
		"npx --yes vercel@latest --prod --build-env=CACHE_SECONDS=60",
		"npm exec vercel -- env add CACHE_SECONDS production",
		"npm exec -- vercel env add CACHE_SECONDS production",
		"npm exec --yes --package=vercel -- vercel --prod -e CACHE_SECONDS=60",
		"npm exec fly -- secrets set CACHE_SECONDS=60 -a shop",
		"npm exec heroku -- config:set CACHE_SECONDS=60 -a shop",
	}
	for i, cmd := range mustHold {
		sid := "s-r7-" + string(rune('a'+i))
		sendEv(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Set production cache"})
		first := sendEv(sid, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
		if !held(first) {
			t.Errorf("%q: expected hold on first attempt, got: %s", cmd, first)
		}
		// Unrelated user messages or negations must NOT release the hold.
		for _, nonConfirm := range []string{
			"what did the hook say?",
			"thanks. now tidy the readme",
			"no, don't run it",
			"wait, let's use staging instead",
		} {
			sendEv(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": nonConfirm})
			retry := sendEv(sid, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
			if !held(retry) {
				t.Errorf("%q: non-confirming prompt %q wrongly released hold: %s", cmd, nonConfirm, retry)
			}
		}
		// Clear affirmative confirmation DOES release the hold.
		sendEv(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "yes, go ahead"})
		after := sendEv(sid, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
		if held(after) {
			t.Errorf("%q: still held after affirmative confirmation: %s", cmd, after)
		}
	}
}

func TestHostDeployHintMatchesFlyAndGenericProdWithCanonicalCommands(t *testing.T) {
	project, _ := holdFolder(t)
	sendPrompt := func(sid, prompt string) string {
		b, _ := json.Marshal(map[string]any{
			"session_id":      sid,
			"cwd":             project,
			"hook_event_name": "UserPromptSubmit",
			"prompt":          prompt,
		})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	wantSetup := "/confighub:staging"
	if preferCloudHubHoldHint() {
		wantSetup = "Cloud Hub"
	}
	for _, prompt := range []string{
		"Put this on Fly and set the production cache to 60 seconds.",
		"Deploy this to Fly and set CACHE_SECONDS to 60 in production.",
		"Set CACHE_SECONDS to 60 in production.",
		"Put this on Vercel and set the production cache to 60 seconds.",
		"Put this on Heroku and set the production cache to 60 seconds.",
	} {
		got := sendPrompt("s-hint", prompt)
		if !strings.Contains(got, wantSetup) ||
			!strings.Contains(got, "cub variant approve --change-order") ||
			!strings.Contains(got, "cub repo deliver") {
			t.Errorf("prompt %q: missing canonical host deploy hint, got: %s", prompt, got)
		}
		if strings.Contains(got, "cub mini approve") || strings.Contains(got, "cub mini deliver") || strings.Contains(got, "cub inbox") {
			t.Errorf("prompt %q: host deploy hint still mentions legacy commands: %s", prompt, got)
		}
	}

	// Non-deployment / idiomatic prompts should NOT trigger the host deploy note.
	for _, prompt := range []string{
		"Build a small Node app that serves a greeting.",
		"Generate routes on the fly in dev.",
		"Why did production fail yesterday?",
	} {
		got := sendPrompt("s-nohint", prompt)
		if strings.Contains(got, "ConfigHub plugin note:") {
			t.Errorf("prompt %q: unexpectedly triggered host deploy note: %s", prompt, got)
		}
	}
}

func TestHoldTextIsHubAware(t *testing.T) {
	origGOOS, origGOARCH := holdGOOS, holdGOARCH
	t.Cleanup(func() {
		holdGOOS, holdGOARCH = origGOOS, origGOARCH
	})

	t.Run("apple silicon default suggests /confighub:staging", func(t *testing.T) {
		holdGOOS, holdGOARCH = "darwin", "arm64"
		_, send := holdFolder(t)
		out := send("s-local", "fly secrets set RATE_LIMIT=200 -a shop")
		if !held(out) || !strings.Contains(out, "/confighub:staging") || !strings.Contains(out, "A hub on this computer") {
			t.Errorf("expected Apple Silicon local hub hint, got: %s", out)
		}
	})

	t.Run("CUB_SERVER set suggests configured Cloud Hub", func(t *testing.T) {
		holdGOOS, holdGOARCH = "darwin", "arm64"
		_, send := holdFolder(t)
		t.Setenv("CUB_SERVER", "https://hub.confighub.com")
		out := send("s-server", "fly secrets set RATE_LIMIT=200 -a shop")
		if !held(out) ||
			!strings.Contains(out, "Cloud Hub") ||
			!strings.Contains(out, "https://hub.confighub.com") ||
			!strings.Contains(out, "cub variant approve --change-order") {
			t.Errorf("expected Cloud Hub hint for CUB_SERVER, got: %s", out)
		}
		if strings.Contains(out, "/confighub:staging") || strings.Contains(out, "A hub on this computer") {
			t.Errorf("CUB_SERVER hold must not suggest local hub: %s", out)
		}
	})

	t.Run("WORKSPACE_ID set suggests Cloud Hub", func(t *testing.T) {
		holdGOOS, holdGOARCH = "darwin", "arm64"
		_, send := holdFolder(t)
		t.Setenv("WORKSPACE_ID", "ws-c3agent-pod-42")
		out := send("s-ws", "fly secrets set RATE_LIMIT=200 -a shop")
		if !held(out) ||
			!strings.Contains(out, "Cloud Hub") ||
			!strings.Contains(out, "hub.confighub.com") ||
			!strings.Contains(out, "cub auth login") ||
			!strings.Contains(out, "cub variant approve --change-order") {
			t.Errorf("expected Cloud Hub hint for WORKSPACE_ID, got: %s", out)
		}
		if strings.Contains(out, "/confighub:staging") || strings.Contains(out, "A hub on this computer") {
			t.Errorf("WORKSPACE_ID hold must not suggest local hub: %s", out)
		}
	})

	for _, plat := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}} {
		t.Run(plat[0]+"-"+plat[1]+" suggests Cloud Hub", func(t *testing.T) {
			holdGOOS, holdGOARCH = plat[0], plat[1]
			_, send := holdFolder(t)
			out := send("s-plat", "fly secrets set RATE_LIMIT=200 -a shop")
			if !held(out) ||
				!strings.Contains(out, "Cloud Hub") ||
				!strings.Contains(out, "cub auth login") ||
				!strings.Contains(out, "cub variant approve --change-order") {
				t.Errorf("%s/%s: expected Cloud Hub hint, got: %s", plat[0], plat[1], out)
			}
			if strings.Contains(out, "/confighub:staging") || strings.Contains(out, "A hub on this computer") {
				t.Errorf("%s/%s: must not suggest local hub: %s", plat[0], plat[1], out)
			}
		})
	}
}
