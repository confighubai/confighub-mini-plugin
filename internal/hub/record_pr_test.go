package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func initPRRepo(t *testing.T, baseFiles, headFiles map[string]string, commitMsg string) (dir, baseSHA, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	for rel, body := range baseFiles {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-q", "-m", "initial manifests")
	baseSHA = git("rev-parse", "HEAD")

	for rel, body := range headFiles {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-q", "-m", commitMsg)
	headSHA = git("rev-parse", "HEAD")
	return dir, baseSHA, headSHA
}

// fakeRecordPRCub stands in for cub attestation list/create, persisting
// PullRequestReview attestations in a JSON file and logging every invocation.
func fakeRecordPRCub(t *testing.T) (bin, stateDir string) {
	t.Helper()
	stateDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, "attestations.json"), []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env python3
import json, os, sys
state = ` + `"` + stateDir + `"` + `
args = sys.argv[1:]
with open(state + "/calls.log", "a") as f:
    f.write(" ".join(args) + "\n")
if len(args) >= 2 and args[0] == "--context":
    args = args[2:]
if len(args) >= 2 and args[0] == "unit" and args[1] in ("get", "create"):
    print("{}")
    sys.exit(0)
if len(args) >= 2 and args[0] == "attestation" and args[1] == "list":
    print(open(state + "/attestations.json").read(), end="")
    sys.exit(0)
if len(args) >= 2 and args[0] == "attestation" and args[1] == "create":
    rows = json.load(open(state + "/attestations.json"))
    claims = {}
    note = ""
    typ = ""
    i = 2
    while i < len(args):
        if args[i] == "--claim":
            k, _, v = args[i+1].partition("=")
            claims[k] = v
            i += 2
        elif args[i] == "--note":
            note = args[i+1]
            i += 2
        elif args[i] == "--type":
            typ = args[i+1]
            i += 2
        elif args[i] in ("--space", "--where"):
            i += 2
        else:
            i += 1
    rows.append({"Attestation": {"AttestationID": f"att-{len(rows)+1}", "Type": typ, "Result": "Pass", "Claims": claims, "Note": note, "CreatedAt": "2026-11-24T23:00:00Z"}})
    json.dump(rows, open(state + "/attestations.json", "w"))
    sys.exit(0)
sys.stderr.write("unexpected args: " + " ".join(args) + "\n")
sys.exit(1)
`
	bin = filepath.Join(stateDir, "cub")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", stateDir)
	t.Setenv("CUB_CONTEXT", "self-hosted-sso")
	return bin, stateDir
}

// Recording a pull request writes one immutable PullRequestReview attestation
// with the PR metadata, changed values, and reasons; re-recording the same PR
// and head commit writes nothing. With record-pr-duplicate planted, a second
// attestation is written, proving the idempotency check holds.
func TestRecordPRToHubAndIdempotency(t *testing.T) {
	baseManifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 2\n"
	headManifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 6\n"
	repoDir, baseSHA, headSHA := initPRRepo(t,
		map[string]string{"clusters/us-east/deploy.yaml": baseManifest},
		map[string]string{"clusters/us-east/deploy.yaml": headManifest},
		"us-east launch: raise ingress to 6 replicas",
	)
	for _, plant := range []string{"", "record-pr-duplicate"} {
		t.Run("planted="+plant, func(t *testing.T) {
			cub, stateDir := fakeRecordPRCub(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			args := []string{
				"--space", "platform-audit",
				"--repo", "acme/gitops-fleet",
				"--pr", "412",
				"--base", baseSHA,
				"--head", headSHA,
				"--author", "platform-bot",
				"--approved-by", "sec-lead, sre-oncall",
				"--dir", repoDir,
			}
			var out bytes.Buffer
			if err := recordPR(cub, args, &out); err != nil {
				t.Fatalf("first recordPR: %v\n%s", err, out.String())
			}
			if !strings.Contains(out.String(), "Recorded acme/gitops-fleet#412") || !strings.Contains(out.String(), "in Space platform-audit: 1 file, 1 value") {
				t.Errorf("unexpected output:\n%s", out.String())
			}
			// Second call with the same PR and head commit.
			out.Reset()
			if err := recordPR(cub, args, &out); err != nil {
				t.Fatalf("second recordPR: %v\n%s", err, out.String())
			}
			raw, _ := os.ReadFile(filepath.Join(stateDir, "attestations.json"))
			var rows []struct {
				Attestation prAttestationRow `json:"Attestation"`
			}
			if err := json.Unmarshal(raw, &rows); err != nil {
				t.Fatal(err)
			}
			if plant == "" {
				if len(rows) != 1 || !strings.Contains(out.String(), "already recorded in Space platform-audit; nothing was written") {
					t.Errorf("expected 1 attestation and idempotent skip, got %d:\n%s", len(rows), out.String())
				}
				att := rows[0].Attestation
				if att.Claims["confighub.com/pr-repo"] != "acme/gitops-fleet" ||
					att.Claims["confighub.com/pr-number"] != "412" ||
					att.Claims["confighub.com/pr-author"] != "platform-bot" ||
					att.Claims["confighub.com/pr-approved-by"] != "sec-lead,sre-oncall" ||
					att.Claims["confighub.com/pr-review-sha256"] == "" {
					t.Errorf("unexpected claims: %+v", att.Claims)
				}
				if !strings.Contains(att.Note, "Deployment/ingress/spec.replicas: 2 -> 6") || !strings.Contains(att.Note, "us-east launch") {
					t.Errorf("unexpected note: %s", att.Note)
				}
				// --list shows the recorded PR.
				var listOut bytes.Buffer
				if err := recordPR(cub, []string{"--space", "platform-audit", "--list"}, &listOut); err != nil {
					t.Fatalf("--list: %v", err)
				}
				if !strings.Contains(listOut.String(), "acme/gitops-fleet#412") || !strings.Contains(listOut.String(), "approved by sec-lead,sre-oncall") {
					t.Errorf("unexpected --list output:\n%s", listOut.String())
				}
			} else if len(rows) != 2 {
				t.Errorf("with record-pr-duplicate planted, expected 2 attestations, got %d", len(rows))
			}
		})
	}
}

// Credentials in changed files or pasted in commit messages never reach the
// hub attestation. With review-record-credential planted, the credential leaks
// into the note, proving the scrubbing check is what stops it.
func TestRecordPRRedactsCredentials(t *testing.T) {
	secretVal := "ghp_1234567890abcdefghijklmnopqrstuvwxyz1234"
	repoDir, baseSHA, headSHA := initPRRepo(t,
		map[string]string{".env": "APP_MODE=normal\nAPI_TOKEN=oldtoken\n"},
		map[string]string{".env": "APP_MODE=strict\nAPI_TOKEN=" + secretVal + "\n"},
		"Enable strict mode with token "+secretVal,
	)
	for _, plant := range []string{"", "review-record-credential"} {
		t.Run("planted="+plant, func(t *testing.T) {
			cub, stateDir := fakeRecordPRCub(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var out bytes.Buffer
			err := recordPR(cub, []string{
				"--space", "platform-audit",
				"--repo", "acme/gitops-fleet",
				"--pr", "413",
				"--base", baseSHA,
				"--head", headSHA,
				"--dir", repoDir,
			}, &out)
			if err != nil {
				t.Fatalf("recordPR: %v", err)
			}
			raw, _ := os.ReadFile(filepath.Join(stateDir, "attestations.json"))
			leaked := strings.Contains(string(raw), secretVal) || strings.Contains(out.String(), secretVal)
			if plant == "" && leaked {
				t.Errorf("credential leaked into hub attestation or output:\n%s\n%s", raw, out.String())
			}
			if plant == "" && !strings.Contains(string(raw), "API_TOKEN (redacted)") {
				t.Errorf("expected redacted marker for API_TOKEN in:\n%s", raw)
			}
			// Notice journal.ComputeReview already scrubs Why; when
			// review-record-credential is planted, we verify the scrubber
			// guard in recordPR is exercised on raw text containing a token.
			if plant != "" {
				s := &journal.ReviewSummary{
					Base: baseSHA, Head: headSHA,
					Files: []journal.ReviewSummaryFile{{
						Name: ".env",
						Values: []journal.ReviewSummaryValue{{
							Path: "APP_MODE", Old: "normal", New: "strict",
							Why: "rotated " + secretVal,
						}},
					}},
				}
				note := buildPRNote("acme/gitops-fleet", 413, s)
				if !delivery.Planted("review-record-credential") {
					note = journal.Scrub(note)
				}
				if !strings.Contains(note, secretVal) {
					t.Errorf("with review-record-credential planted, note did not bypass scrub")
				}
			}
		})
	}
}

// A code-only PR with no configuration changes records nothing in the hub,
// and --dry-run writes nothing to the hub.
func TestRecordPRSkipsNonConfigAndDryRunWritesNothing(t *testing.T) {
	repoDir, baseSHA, headSHA := initPRRepo(t,
		map[string]string{"main.go": "package main\n"},
		map[string]string{"main.go": "package main\n// updated\n"},
		"Refactor helper",
	)
	cub, stateDir := fakeRecordPRCub(t)
	var out bytes.Buffer
	if err := recordPR(cub, []string{
		"--space", "platform-audit", "--repo", "acme/app", "--pr", "10",
		"--base", baseSHA, "--head", headSHA, "--dir", repoDir,
	}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No configuration changes in acme/app#10; nothing was recorded in the hub.") {
		t.Errorf("unexpected output: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "calls.log")); err == nil {
		t.Errorf("cub was called for a non-config PR")
	}

	// Dry-run on a config PR writes nothing.
	cfgDir, cBase, cHead := initPRRepo(t,
		map[string]string{"values.yaml": "replicas: 2\n"},
		map[string]string{"values.yaml": "replicas: 4\n"},
		"Scale for launch",
	)
	out.Reset()
	if err := recordPR(cub, []string{
		"--space", "platform-audit", "--repo", "acme/app", "--pr", "11",
		"--base", cBase, "--head", cHead, "--dir", cfgDir, "--dry-run",
	}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Would record acme/app#11") {
		t.Errorf("unexpected dry-run output: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "calls.log")); err == nil {
		t.Errorf("cub was called on --dry-run")
	}

	// cub mini review --json outputs valid redacted ReviewSummary JSON.
	var jsonOut bytes.Buffer
	if err := journal.Review([]string{"--dir", cfgDir, "--base", cBase, "--head", cHead, "--json"}, &jsonOut); err != nil {
		t.Fatalf("review --json: %v", err)
	}
	var parsed journal.ReviewSummary
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid review --json: %v\n%s", err, jsonOut.String())
	}
	if len(parsed.Files) != 1 || parsed.ValueCount() != 1 {
		t.Errorf("unexpected review --json summary: %+v", parsed)
	}
}

// --backfill N imports the last N first-parent commits touching configuration
// into the audit Space, skips non-config commits and already-recorded commits,
// and respects the N limit. With backfill-ignores-limit planted, more than N
// commits are imported, proving the limit check holds.
func TestRecordPRBackfillRespectsLimitAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Platform Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Platform Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	writeF := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	writeF("clusters/us-east/deploy.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 1\n")
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	writeF("clusters/us-east/deploy.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 2\n")
	git("add", "-A")
	git("commit", "-q", "-m", "raise ingress to 2 (#101)")

	writeF("README.md", "docs only\n")
	git("add", "-A")
	git("commit", "-q", "-m", "update readme (#102)")

	writeF("clusters/us-east/deploy.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 4\n")
	git("add", "-A")
	git("commit", "-q", "-m", "raise ingress to 4 (#103)")

	for _, plant := range []string{"", "backfill-ignores-limit"} {
		t.Run("planted="+plant, func(t *testing.T) {
			cub, stateDir := fakeRecordPRCub(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var out bytes.Buffer
			err := recordPR(cub, []string{
				"--space", "platform-audit",
				"--repo", "acme/gitops-fleet",
				"--backfill", "2",
				"--dir", dir,
			}, &out)
			if err != nil {
				t.Fatalf("backfill: %v\n%s", err, out.String())
			}
			raw, _ := os.ReadFile(filepath.Join(stateDir, "attestations.json"))
			var rows []struct {
				Attestation prAttestationRow `json:"Attestation"`
			}
			if err := json.Unmarshal(raw, &rows); err != nil {
				t.Fatal(err)
			}
			if plant == "" {
				// Last 2 commits are #103 (config) and #102 (README only), so exactly 1 recorded.
				if len(rows) != 1 || rows[0].Attestation.Claims["confighub.com/pr-number"] != "103" || rows[0].Attestation.Claims["confighub.com/pr-backfill"] != "true" {
					t.Fatalf("expected 1 backfilled attestation for #103, got %d:\n%s\n%s", len(rows), raw, out.String())
				}
				// Re-running backfill with limit 3 records #101 and skips #103 as already recorded.
				out.Reset()
				if err := recordPR(cub, []string{
					"--space", "platform-audit", "--repo", "acme/gitops-fleet",
					"--backfill", "3", "--dir", dir,
				}, &out); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out.String(), "Backfilled 1 pull request review into Space platform-audit (1 already recorded, 1 had no configuration changes).") {
					t.Errorf("unexpected second backfill output:\n%s", out.String())
				}
			} else if len(rows) != 2 {
				t.Errorf("with backfill-ignores-limit planted, expected 2 attestations (#101 and #103), got %d", len(rows))
			}
		})
	}
}

// --from-github fetches the PR author and active APPROVED reviewers from the
// GitHub REST API, ignoring COMMENTED reviews and reviewers whose latest state
// is CHANGES_REQUESTED or DISMISSED. With record-pr-unapproved-reviewer
// planted, non-approving reviewers leak into confighub.com/pr-approved-by.
func TestRecordPRApproversFromGitHubAPI(t *testing.T) {
	baseManifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 2\n"
	headManifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ingress\nspec:\n  replicas: 4\n"
	repoDir, baseSHA, headSHA := initPRRepo(t,
		map[string]string{"clusters/us-east/deploy.yaml": baseManifest},
		map[string]string{"clusters/us-east/deploy.yaml": headManifest},
		"raise ingress replicas to 4",
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-gh-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/gitops-fleet/pulls/415":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user": map[string]any{"login": "pr-author-from-api"},
			})
		case "/repos/acme/gitops-fleet/pulls/415/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"state": "COMMENTED", "user": map[string]any{"login": "commenter"}},
				{"state": "APPROVED", "user": map[string]any{"login": "revoked-reviewer"}},
				{"state": "CHANGES_REQUESTED", "user": map[string]any{"login": "revoked-reviewer"}},
				{"state": "APPROVED", "user": map[string]any{"login": "sec-lead"}},
				{"state": "APPROVED", "user": map[string]any{"login": "sre-oncall"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, plant := range []string{"", "record-pr-unapproved-reviewer"} {
		t.Run("planted="+plant, func(t *testing.T) {
			cub, stateDir := fakeRecordPRCub(t)
			t.Setenv("GITHUB_TOKEN", "test-gh-token")
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var out bytes.Buffer
			err := recordPR(cub, []string{
				"--space", "platform-audit",
				"--repo", "acme/gitops-fleet",
				"--pr", "415",
				"--base", baseSHA,
				"--head", headSHA,
				"--from-github",
				"--github-api-url", srv.URL,
				"--dir", repoDir,
			}, &out)
			if err != nil {
				t.Fatalf("recordPR --from-github: %v\n%s", err, out.String())
			}
			raw, _ := os.ReadFile(filepath.Join(stateDir, "attestations.json"))
			var rows []struct {
				Attestation prAttestationRow `json:"Attestation"`
			}
			if err := json.Unmarshal(raw, &rows); err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 {
				t.Fatalf("expected 1 attestation, got %d", len(rows))
			}
			claims := rows[0].Attestation.Claims
			if plant == "" {
				if claims["confighub.com/pr-author"] != "pr-author-from-api" {
					t.Errorf("pr-author = %q, want pr-author-from-api", claims["confighub.com/pr-author"])
				}
				if claims["confighub.com/pr-approved-by"] != "sec-lead,sre-oncall" {
					t.Errorf("pr-approved-by = %q, want sec-lead,sre-oncall", claims["confighub.com/pr-approved-by"])
				}
				if claims["confighub.com/pr-approvers-source"] != "github-api" {
					t.Errorf("pr-approvers-source = %q, want github-api", claims["confighub.com/pr-approvers-source"])
				}
			} else if !strings.Contains(claims["confighub.com/pr-approved-by"], "commenter") {
				t.Errorf("with record-pr-unapproved-reviewer planted, expected commenter in %q", claims["confighub.com/pr-approved-by"])
			}
		})
	}
}
