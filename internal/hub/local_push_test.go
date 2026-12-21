package hub

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestResolveLocalPushContexts(t *testing.T) {
	ctxs := []hubContextInfo{
		{Name: "default", ServerURL: "https://hub.confighub.com", Description: "Default context created by cub CLI on first run"},
		{Name: "local", ServerURL: "http://127.0.0.1:9090", User: "admin@localhost"},
		{Name: "acme-cloud", ServerURL: "https://hub.confighub.com", User: "alice@acme.com"},
	}

	from, to, err := resolveLocalPushContexts(ctxs, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if from.Name != "local" || to.Name != "acme-cloud" {
		t.Fatalf("got from=%q to=%q, want local -> acme-cloud", from.Name, to.Name)
	}

	// Fails closed when multiple cloud contexts exist and --to-context is omitted.
	ctxsMulti := append(ctxs, hubContextInfo{Name: "other-cloud", ServerURL: "https://hub.confighub.com", User: "bob@acme.com"})
	_, _, err = resolveLocalPushContexts(ctxsMulti, "", "")
	if err == nil || !strings.Contains(err.Error(), "multiple Cloud Hub contexts") || !strings.Contains(err.Error(), "--to-context") {
		t.Fatalf("expected ambiguity error, got: %v", err)
	}

	// Explicit --to-context resolves ambiguity cleanly.
	from, to, err = resolveLocalPushContexts(ctxsMulti, "", "other-cloud")
	if err != nil || from.Name != "local" || to.Name != "other-cloud" {
		t.Fatalf("explicit --to-context failed: from=%q to=%q err=%v", from.Name, to.Name, err)
	}

	// Fails cleanly with cub auth login guidance when no signed-in cloud context exists.
	_, _, err = resolveLocalPushContexts(ctxs[:2], "", "")
	if err == nil || !strings.Contains(err.Error(), "cub auth login") {
		t.Fatalf("expected cub auth login error, got: %v", err)
	}
}

func TestRunLocalPushCopiesConnectsAndRestoresEnv(t *testing.T) {
	t.Setenv("CUB_CONFIG", "/tmp/orig-cfg")
	t.Setenv("CUB_CONTEXT", "orig-ctx")

	prevList := localPushListContexts
	prevCopy := localPushCopy
	prevConnect := localPushConnect
	prevFind := localPushFindCub
	t.Cleanup(func() {
		localPushListContexts = prevList
		localPushCopy = prevCopy
		localPushConnect = prevConnect
		localPushFindCub = prevFind
	})

	localPushFindCub = func(string) string { return "/usr/local/bin/cub" }
	localPushListContexts = func(string, string) ([]hubContextInfo, error) {
		return []hubContextInfo{
			{Name: "local", ServerURL: "http://127.0.0.1:9090", User: "admin@localhost"},
			{Name: "acme-cloud", ServerURL: "https://hub.confighub.com", User: "alice@acme.com"},
		}, nil
	}

	var gotCopyArgs, gotConnectArgs []string
	var seenCtxDuringCopy string
	localPushCopy = func(cub string, args []string) error {
		seenCtxDuringCopy = os.Getenv("CUB_CONTEXT")
		gotCopyArgs = append([]string(nil), args...)
		return nil
	}
	localPushConnect = func(cub string, args []string) error {
		gotConnectArgs = append([]string(nil), args...)
		return nil
	}

	var out bytes.Buffer
	if err := RunLocalPush([]string{"checkout-api"}, &out); err != nil {
		t.Fatalf("RunLocalPush error: %v", err)
	}
	if seenCtxDuringCopy != "local" {
		t.Fatalf("CUB_CONTEXT during copy = %q, want local", seenCtxDuringCopy)
	}
	if os.Getenv("CUB_CONTEXT") != "orig-ctx" {
		t.Fatalf("CUB_CONTEXT not restored: got %q", os.Getenv("CUB_CONTEXT"))
	}
	if strings.Join(gotCopyArgs, " ") != "--to-context acme-cloud checkout-api" {
		t.Fatalf("copy args = %v", gotCopyArgs)
	}
	if strings.Join(gotConnectArgs, " ") != "--to-context acme-cloud checkout-api" {
		t.Fatalf("connect args = %v", gotConnectArgs)
	}
	if !strings.Contains(out.String(), "https://hub.confighub.com") || !strings.Contains(out.String(), "cub local offer") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}

func TestRunLocalPushDryRunDoesNotMutate(t *testing.T) {
	prevList := localPushListContexts
	prevCopy := localPushCopy
	prevConnect := localPushConnect
	prevFind := localPushFindCub
	t.Cleanup(func() {
		localPushListContexts = prevList
		localPushCopy = prevCopy
		localPushConnect = prevConnect
		localPushFindCub = prevFind
	})

	localPushFindCub = func(string) string { return "/usr/local/bin/cub" }
	localPushListContexts = func(string, string) ([]hubContextInfo, error) {
		return []hubContextInfo{
			{Name: "local", ServerURL: "http://localhost:9090", User: "admin@localhost"},
			{Name: "acme-cloud", ServerURL: "https://hub.confighub.com", User: "alice@acme.com"},
		}, nil
	}
	localPushCopy = func(string, []string) error {
		t.Fatal("copy must not run during --dry-run")
		return nil
	}
	localPushConnect = func(string, []string) error {
		t.Fatal("connect must not run during --dry-run")
		return nil
	}

	var out bytes.Buffer
	if err := RunLocalPush([]string{"--dry-run", "checkout-api"}, &out); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !strings.Contains(out.String(), "Dry run") || !strings.Contains(out.String(), "acme-cloud") {
		t.Fatalf("unexpected dry-run output:\n%s", out.String())
	}
}
