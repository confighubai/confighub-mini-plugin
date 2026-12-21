package promote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func gitForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestParseProposalSnapshotIDValidatesKindAndValue(t *testing.T) {
	for _, tc := range []struct{ raw, kind, value string }{
		{"daytona:sbx_123-abc", "daytona", "sbx_123-abc"},
		{"tar-sha256:" + strings.Repeat("a", 64), "tar-sha256", strings.Repeat("a", 64)},
		{"image-sha256:" + strings.Repeat("b", 64), "image-sha256", strings.Repeat("b", 64)},
	} {
		got, err := parseProposalSnapshotID(tc.raw)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.raw, err)
		}
		if got.Kind != tc.kind || got.Value != tc.value {
			t.Errorf("parse %q = %#v, want kind %q value %q", tc.raw, got, tc.kind, tc.value)
		}
	}
	for _, raw := range []string{
		"daytona:bad id", "daytona:line\nbreak", "daytona:",
		"tar-sha256:" + strings.Repeat("a", 63),
		"tar-sha256:" + strings.Repeat("a", 65),
		"tar-sha256:" + strings.Repeat("g", 64),
		"image-sha256:" + strings.Repeat("0", 65),
		"arbitrary:/private/path",
	} {
		if _, err := parseProposalSnapshotID(raw); err == nil {
			t.Errorf("parseProposalSnapshotID(%q) accepted an invalid snapshot", raw)
		}
	}
}

func TestProposalSourceCapturesCommitAndDirtyStatus(t *testing.T) {
	repo := t.TempDir()
	gitForTest(t, repo, "init", "-q")
	gitForTest(t, repo, "config", "user.name", "Test")
	gitForTest(t, repo, "config", "user.email", "test@example.invalid")
	app := filepath.Join(repo, "app")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(app, "app.env")
	if err := os.WriteFile(settings, []byte("LIMIT=120\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitForTest(t, repo, "add", "app/app.env")
	gitForTest(t, repo, "commit", "-qm", "baseline")
	commit := gitForTest(t, repo, "rev-parse", "HEAD")

	clean, err := proposalSourceForPaths([]string{settings}, "")
	if err != nil {
		t.Fatal(err)
	}
	if clean.Commit != commit || clean.TreeState != proposalTreeClean {
		t.Fatalf("clean source = %#v, want commit %s and clean tree", clean, commit)
	}

	if err := os.WriteFile(settings, []byte("LIMIT=240\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirty, err := proposalSourceForPaths([]string{settings}, "")
	if err != nil {
		t.Fatal(err)
	}
	if dirty.Commit != commit || dirty.TreeState != proposalTreeDirty {
		t.Fatalf("dirty source = %#v, want HEAD %s explicitly marked dirty", dirty, commit)
	}
}

func TestProposalSourceCaptureIsOptIn(t *testing.T) {
	got, err := proposalSourceForUpload([]string{"https://example.invalid/settings"}, false, "")
	if err != nil || got != nil {
		t.Fatalf("ordinary upload source = %#v, err=%v; want no capture", got, err)
	}
	got, err = proposalSourceForUpload([]string{"https://example.invalid/settings"}, false, "daytona:sbx_123")
	if err != nil || got == nil || got.Snapshot == nil || got.TreeState != proposalTreeNoGit {
		t.Fatalf("snapshot must opt into source capture: %#v, err=%v", got, err)
	}
}

func TestProposalSourceDoesNotAttributeMixedGitAndRemoteInputsToHEAD(t *testing.T) {
	repo := t.TempDir()
	gitForTest(t, repo, "init", "-q")
	gitForTest(t, repo, "config", "user.name", "Test")
	gitForTest(t, repo, "config", "user.email", "test@example.invalid")
	file := filepath.Join(repo, "app.env")
	if err := os.WriteFile(file, []byte("LIMIT=120\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitForTest(t, repo, "add", "app.env")
	gitForTest(t, repo, "commit", "-qm", "baseline")
	got, err := proposalSourceForPaths([]string{file, "oci://registry.example/app"}, "")
	if err != nil || got.TreeState != proposalTreeMixedRepos || got.Commit != "" {
		t.Fatalf("mixed local and remote inputs attributed to Git: %#v, err=%v", got, err)
	}
}

func TestProposalSourceCapturesSnapshotWithoutInventingGit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app.env")
	if err := os.WriteFile(file, []byte("LIMIT=240\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := proposalSourceForPaths([]string{file}, "daytona:sbx_123")
	if err != nil {
		t.Fatal(err)
	}
	if source.Commit != "" || source.TreeState != proposalTreeNoGit {
		t.Fatalf("non-Git source invented repository state: %#v", source)
	}
	if source.Snapshot == nil || source.Snapshot.Kind != "daytona" || source.Snapshot.Value != "sbx_123" {
		t.Fatalf("snapshot = %#v, want Daytona sandbox ID", source.Snapshot)
	}
	_, decoded, found, err := splitProposalSource(appendProposalSource("A test change.", source))
	if err != nil || !found || decoded.TreeState != proposalTreeNoGit || decoded.Snapshot == nil {
		t.Fatalf("no-Git state was not retained: source=%#v found=%v err=%v", decoded, found, err)
	}
}

func TestProposalSourceTrailerRoundTripsWithoutChangingReasonOrProposal(t *testing.T) {
	source := proposalSource{Commit: strings.Repeat("c", 40), TreeState: proposalTreeDirty,
		Snapshot: &proposalSnapshot{Kind: "tar-sha256", Value: strings.Repeat("a", 64)}}
	if !source.valid() {
		t.Fatalf("test source is invalid: %#v", source)
	}
	raw, _ := json.Marshal(source)
	var decoded proposalSource
	if err := json.Unmarshal(raw, &decoded); err != nil || !decoded.valid() {
		t.Fatalf("test source JSON roundtrip failed: %s %#v err=%v", raw, decoded, err)
	}
	description := "Increase the batch size after a queue spike." + proposesMarker + "app: DAYTONA_BATCH_LIMIT=120 → DAYTONA_BATCH_LIMIT=240" + wroteMarker + "app-base/app: DAYTONA_BATCH_LIMIT (not set) → 240"
	encoded := appendProposalSource(description, &source)
	clean, got, found, err := splitProposalSource(encoded)
	if err != nil || !found {
		t.Fatalf("split proposal source: found=%v err=%v", found, err)
	}
	if clean != description {
		t.Fatalf("stripped description = %q, want original %q", clean, description)
	}
	if got.Commit != source.Commit || got.TreeState != proposalTreeDirty || got.Snapshot == nil || *got.Snapshot != *source.Snapshot {
		t.Fatalf("decoded provenance = %#v, want %#v", got, source)
	}
	reason, proposed := splitProposes(clean)
	if reason != "Increase the batch size after a queue spike." || len(proposed) != 1 || !strings.Contains(proposed[0], "DAYTONA_BATCH_LIMIT=120") {
		t.Fatalf("provenance corrupted the approval reason or proposal: reason=%q proposed=%q", reason, proposed)
	}
	if _, recorded := splitWrote(clean); !recorded {
		t.Fatal("provenance trailer hid the existing written-values record")
	}
}

func TestProposalSourceInvalidTrailerIsReported(t *testing.T) {
	_, _, found, err := splitProposalSource("A reason\n\n" + proposalSourceMarker + "not-base64!")
	if !found || err == nil {
		t.Fatalf("malformed source trailer = found %v, err %v; want found and rejected", found, err)
	}
}

func TestProposalSourceTrailerLengthIsBoundedBeforeDecode(t *testing.T) {
	_, _, found, err := splitProposalSource("Reason\n\n" + proposalSourceMarker + strings.Repeat("A", 1025))
	if !found || err == nil {
		t.Fatalf("oversized trailer = found %v, err %v; want rejected", found, err)
	}
}

func TestProposeUploadStoresSourceTrailerAfterExistingOrderData(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "cub.log")
	cub := filepath.Join(dir, "cub")
	script := "#!/bin/sh\nprintf '%s' \"$*\" > " + log + "\nprintf '{}\\n'\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(dir, "config"))
	t.Setenv("CUB_CONTEXT", "hub")
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	source := &proposalSource{Commit: strings.Repeat("d", 40), TreeState: proposalTreeDirty,
		Snapshot: &proposalSnapshot{Kind: "tar-sha256", Value: strings.Repeat("e", 64)}}
	quiet := proposeQuietly
	proposeQuietly = true
	defer func() { proposeQuietly = quiet }()
	if _, err := proposeUploadWithSource(c, "batch", "batch-live", "batch-live-approval", "Increase the batch size.",
		[]string{"app: DAYTONA_BATCH_LIMIT=120 → DAYTONA_BATCH_LIMIT=240"}, "", nil, source); err != nil {
		t.Fatal(err)
	}
	call, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	joined := string(call)
	if !strings.Contains(joined, "changeorder create --space batch-base") {
		t.Fatalf("change order write = %q", joined)
	}
	description := joined
	if !strings.Contains(description, proposalSourceMarker) {
		t.Fatalf("change order did not store proposal source: %s", description)
	}
	if strings.Index(description, wroteMarker) > strings.Index(description, proposalSourceMarker) || strings.Index(description, proposesMarker) > strings.Index(description, proposalSourceMarker) {
		t.Fatalf("source trailer must follow the existing proposal/wrote markers: %q", description)
	}
	_, got, found, err := splitProposalSource(description)
	if err != nil || !found || got.Commit != source.Commit || got.TreeState != proposalTreeDirty || !reflect.DeepEqual(got.Snapshot, source.Snapshot) {
		t.Fatalf("stored source roundtrip: got %#v found=%v err=%v", got, found, err)
	}
}

func TestWaitingAndApprovalShowProposalSourceOnceAsAssertion(t *testing.T) {
	source := &proposalSource{Commit: strings.Repeat("a", 40), TreeState: proposalTreeDirty}
	w := waitingOrder{base: "app-base", name: "upload-1", scope: []string{"app-live"},
		provenance: source, changes: [][]string{{"app: COLOR=blue → COLOR=green"}}}
	for name, render := range map[string]func(){"waiting": w.print, "approve": w.show} {
		out := capture(t, render)
		if got := strings.Count(out, "Proposal source:"); got != 1 {
			t.Errorf("%s printed source %d times:\n%s", name, got, out)
		}
		if !strings.Contains(out, "working tree dirty") || !strings.Contains(out, "Reported by the proposer, not independently verified") {
			t.Errorf("%s overstates or omits source limits:\n%s", name, out)
		}
	}
}
