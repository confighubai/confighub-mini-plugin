package promote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func tarEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = data
	}
	return out
}

// Legacy tar.gz archives that contain only copy.json and units/... (no
// history.json) must continue to load cleanly with empty History.
func TestCopyHistoryLegacyArchiveBackwardsCompatible(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	add := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	unitYAML := []byte("PORT=8080\n")
	add("units/web-base/app.yaml", unitYAML)
	manifest, _ := json.Marshal(copyBundle{
		Format:       copyFormat,
		Source:       "laptop",
		Server:       "http://127.0.0.1:9090",
		Organization: "org-local",
		Components:   []copyComponent{{Slug: "web"}},
		Spaces: []copySpace{{
			Slug:      "web-base",
			ID:        "sp-1",
			Component: "web",
			Units:     []copyUnit{{Slug: "app", ID: "u-1", Revision: 2, Reason: "set port", File: "units/web-base/app.yaml"}},
		}},
	})
	add("copy.json", manifest)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := readCopyFile(path)
	if err != nil {
		t.Fatalf("readCopyFile legacy archive: %v", err)
	}
	if len(got.Spaces) != 1 || len(got.Spaces[0].Units) != 1 {
		t.Fatalf("unexpected bundle: %+v", got)
	}
	u := got.Spaces[0].Units[0]
	if string(u.Data) != string(unitYAML) || len(u.History) != 0 {
		t.Fatalf("unexpected legacy unit: data=%q history=%v", u.Data, u.History)
	}
	if anns := unitAnnotations(u); len(anns) != 0 {
		t.Fatalf("legacy unit without history should not gain history annotations: %v", anns)
	}
}

// writeCopyFile writes history.json alongside copy.json without altering
// copy.json's schema, and readCopyFile restores per-unit History cleanly.
func TestCopyHistoryArchiveRoundTrip(t *testing.T) {
	in := copyBundle{
		Source:       "local-hub",
		Server:       "http://127.0.0.1:9090",
		Organization: "org-local",
		Components:   []copyComponent{{Slug: "api"}},
		Spaces: []copySpace{
			{
				Slug:      "api-base",
				ID:        "sp-base",
				Component: "api",
				Units: []copyUnit{{
					Slug:     "app",
					ID:       "u-base-app",
					Revision: 2,
					Reason:   "enable metrics",
					Data:     []byte("METRICS=true\n"),
					History: []copyRevision{
						{Revision: 2, Description: "enable metrics", CreatedAt: "2026-11-28T10:05:00Z", Creator: "sam"},
						{Revision: 1, Description: "initial setup", CreatedAt: "2026-11-28T10:00:00Z", Creator: "alex"},
					},
				}},
			},
			{
				Slug:      "api-live",
				ID:        "sp-live",
				Component: "api",
				Upstream:  "sp-base",
				Units: []copyUnit{{
					Slug:     "app",
					ID:       "u-live-app",
					Revision: 1,
					Data:     []byte("METRICS=true\n"),
					History: []copyRevision{
						{Revision: 1, Description: "promote initial", CreatedAt: "2026-11-28T10:10:00Z", Creator: "ci-bot", Approver: "sam"},
					},
				}},
			},
		},
	}

	path := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if _, err := writeCopyFile(path, in); err != nil {
		t.Fatalf("writeCopyFile: %v", err)
	}

	entries := tarEntries(t, path)
	if _, ok := entries["copy.json"]; !ok {
		t.Fatal("missing copy.json in archive")
	}
	histRaw, ok := entries[copyHistoryFileName]
	if !ok {
		t.Fatalf("missing %s in archive", copyHistoryFileName)
	}
	if bytes.Contains(entries["copy.json"], []byte(`"history"`)) {
		t.Fatalf("copy.json should stay backwards compatible without inline history:\n%s", entries["copy.json"])
	}

	var doc copyHistoryFile
	if err := json.Unmarshal(histRaw, &doc); err != nil {
		t.Fatalf("decode %s: %v", copyHistoryFileName, err)
	}
	if doc.Format != copyHistoryFormat || len(doc.Units) != 2 {
		t.Fatalf("unexpected history doc: %+v", doc)
	}

	out, err := readCopyFile(path)
	if err != nil {
		t.Fatalf("readCopyFile: %v", err)
	}
	gotBase := out.Spaces[0].Units[0].History
	if len(gotBase) != 2 || gotBase[0].Revision != 1 || gotBase[1].Revision != 2 || gotBase[1].Creator != "sam" {
		t.Fatalf("restored base history mismatch: %+v", gotBase)
	}
	if doc.Units[0].SHA256 != historySHA256(gotBase) {
		t.Fatalf("sha256 mismatch: doc=%s computed=%s", doc.Units[0].SHA256, historySHA256(gotBase))
	}
	gotLive := out.Spaces[1].Units[0].History
	if len(gotLive) != 1 || gotLive[0].Approver != "sam" {
		t.Fatalf("restored live history mismatch: %+v", gotLive)
	}

	// Renaming the app via --name must preserve the restored history.
	if err := renameApp(&out, "orders"); err != nil {
		t.Fatalf("renameApp: %v", err)
	}
	if len(out.Spaces[0].Units[0].History) != 2 || out.Spaces[0].Slug != "orders-base" {
		t.Fatalf("renameApp dropped history: %+v", out.Spaces[0])
	}
}

func TestCopyHistoryNormalizeCompactsAndBounds(t *testing.T) {
	longDesc := strings.Repeat("x", maxCopyHistoryDescLen+50)
	var input []copyRevision
	for i := maxCopyHistoryPerUnit + 15; i >= 1; i-- {
		desc := fmt.Sprintf("change\n\t#%d", i)
		if i == maxCopyHistoryPerUnit+15 {
			desc = longDesc
		}
		input = append(input, copyRevision{
			Revision:    i,
			Description: desc,
			CreatedAt:   " 2026-11-28T10:00:00Z ",
			Creator:     " agent ",
		})
	}
	// Duplicate revision 20 with missing description should not wipe existing fields.
	input = append(input, copyRevision{Revision: 20, Approver: "owner"})

	norm := normalizeCopyHistory(input)
	if len(norm) != maxCopyHistoryPerUnit {
		t.Fatalf("len(norm) = %d, want %d", len(norm), maxCopyHistoryPerUnit)
	}
	if norm[0].Revision != 16 || norm[len(norm)-1].Revision != maxCopyHistoryPerUnit+15 {
		t.Fatalf("unexpected bounded range: first=%d last=%d", norm[0].Revision, norm[len(norm)-1].Revision)
	}
	last := norm[len(norm)-1]
	if len([]rune(last.Description)) != maxCopyHistoryDescLen || !strings.HasSuffix(last.Description, "...") {
		t.Fatalf("long description not bounded cleanly: len=%d %q", len([]rune(last.Description)), last.Description)
	}
	if norm[4].Revision != 20 || norm[4].Description != "change #20" || norm[4].Approver != "owner" {
		t.Fatalf("duplicate revision merge failed: %+v", norm[4])
	}
	// SHA-256 must be deterministic regardless of input ordering.
	reversed := slices.Clone(input)
	slices.Reverse(reversed)
	if a, b := historySHA256(input), historySHA256(reversed); a == "" || a != b {
		t.Fatalf("non-deterministic history sha256: %q vs %q", a, b)
	}
}

// loadSpace captures compact revision history across revision list, api GET
// revisions fallback, and unit rev list fallback, resolving user and approver
// identities when present and degrading gracefully when unavailable.
func TestLoadSpaceCapturesRevisionHistoryAndFallbacks(t *testing.T) {
	tests := []struct {
		name    string
		handler string
		wantLen int
		check   func(*testing.T, []copyRevision)
	}{
		{
			name: "revision list with user and approval resolution",
			handler: `
  *"revision list --space api-live app"*) cat <<'EOF'
[{"Revision":{"RevisionNum":2,"Description":"raise replicas\nfor traffic","CreatedAt":"2026-11-28T12:00:00Z","UserID":"sa-1","Attestations":{"att-good":"","att-revoked":"","att-fail":""}}},
 {"Revision":{"RevisionNum":1,"Description":"init","CreatedAt":"2026-11-28T11:00:00Z","UserID":"u-1"}}]
EOF
;;
  *"user list"*) echo '[{"User":{"UserID":"u-1","Username":"maya"}}]' ;;
  *"serviceaccount list"*) echo '[{"ServiceAccount":{"Slug":"deploy-agent","UserID":"sa-1"}}]' ;;
  *"attestation list --space api-live"*) cat <<'EOF'
[{"Attestation":{"AttestationID":"att-good","Type":"Approval","Result":"Pass","UserID":"u-1"}},
 {"Attestation":{"AttestationID":"att-revoked","Type":"Approval","Result":"Pass","UserID":"u-2"}},
 {"Attestation":{"AttestationID":"att-revoke-rec","Type":"Approval","Result":"Pass","UserID":"u-2","RevokedAttestationID":"att-revoked"}},
 {"Attestation":{"AttestationID":"att-fail","Type":"Approval","Result":"Fail","UserID":"u-3"}}]
EOF
;;`,
			wantLen: 2,
			check: func(t *testing.T, hist []copyRevision) {
				if hist[0].Revision != 1 || hist[0].Creator != "maya" || hist[0].Approver != "" {
					t.Fatalf("rev 1 = %+v", hist[0])
				}
				if hist[1].Revision != 2 || hist[1].Description != "raise replicas for traffic" || hist[1].Creator != "deploy-agent" || hist[1].Approver != "maya" {
					t.Fatalf("rev 2 = %+v", hist[1])
				}
			},
		},
		{
			name: "api GET space/unit/revisions fallback",
			handler: `
  *"revision list"*) echo '[]' ;;
  *"api GET space/sp-live/unit/u-app/revisions"*) echo '{"revisions":[{"revisionNum":3,"changeDescription":"enable cache","createdAt":"2026-11-28T13:00:00Z","creator":"alex","approver":"pat"}]}' ;;`,
			wantLen: 1,
			check: func(t *testing.T, hist []copyRevision) {
				if hist[0].Revision != 3 || hist[0].Description != "enable cache" || hist[0].Creator != "alex" || hist[0].Approver != "pat" {
					t.Fatalf("rev 3 = %+v", hist[0])
				}
			},
		},
		{
			name: "unit rev list fallback",
			handler: `
  *"revision list"*) exit 1 ;;
  *"api GET space/sp-live/unit/u-app/revisions"*) exit 1 ;;
  *"unit rev list --space api-live app"*) echo '[{"RevisionNum":4,"Description":"tune timeout","CreatedAt":"2026-11-28T14:00:00Z","Creator":"ops"}]' ;;`,
			wantLen: 1,
			check: func(t *testing.T, hist []copyRevision) {
				if hist[0].Revision != 4 || hist[0].Description != "tune timeout" || hist[0].Creator != "ops" {
					t.Fatalf("rev 4 = %+v", hist[0])
				}
			},
		},
		{
			name: "unavailable history does not fail loadSpace",
			handler: `
  *"revision list"*) exit 1 ;;
  *"api GET space/sp-live/unit/u-app/revisions"*) exit 1 ;;
  *"unit rev list"*) exit 1 ;;`,
			wantLen: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cub := filepath.Join(dir, "cub")
			script := fmt.Sprintf(`#!/bin/sh
shift 2
case "$*" in
  *"unit list --space api-live"*) echo '[{"Unit":{"Slug":"app","UnitID":"u-app","ToolchainType":"AppConfig/Env","HeadRevisionNum":2,"LastChangeDescription":"latest"}}]' ;;
  *"unit data app --space api-live"*) echo 'PORT=8080' ;;
  *"api GET space/sp-live/unit/u-app/mutation_sources"*) echo '{"MutationSources":[]}' ;;
  *"link list --space api-live"*) echo '[]' ;;
  *"trigger list --space api-live"*) echo '[]' ;;
  *"space list --where"*) echo '[{"Space":{"Slug":"api-live","SpaceID":"sp-live"}}]' ;;
%s
  *) echo '[]' ;;
esac
`, tc.handler)
			if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			src := cubclient.Client{Cub: cub, Config: dir, Context: "local"}
			sp := copySpace{Slug: "api-live", ID: "sp-live"}
			if err := loadSpace(src, &sp); err != nil {
				t.Fatalf("loadSpace: %v", err)
			}
			if len(sp.Units) != 1 {
				t.Fatalf("units = %d, want 1", len(sp.Units))
			}
			if len(sp.Units[0].History) != tc.wantLen {
				t.Fatalf("history len = %d, want %d: %+v", len(sp.Units[0].History), tc.wantLen, sp.Units[0].History)
			}
			if tc.check != nil {
				tc.check(t, sp.Units[0].History)
			}
		})
	}
}

// Graduating from local hub to shared hub (both direct and via --to-file ->
// --from-file) automatically writes confighub-mini.history-count and
// confighub-mini.history-sha256 annotations on the destination Units without
// breaking existing annotations/labels, and clears stale history annotations
// on cloned variants that carry a different or empty history.
func TestGraduationRecordsHistoryAttestationAnnotations(t *testing.T) {
	dir := t.TempDir()
	dstLog := filepath.Join(dir, "dst.log")
	cub := filepath.Join(dir, "cub")
	script := fmt.Sprintf(`#!/bin/sh
ctx=""
if [ "$1" = "--context" ]; then
  ctx="$2"
  shift 2
fi
if [ "$ctx" = "shared" ]; then
  echo "$*" >> %q
fi
case "$ctx:$*" in
  *:context\ list*)
    echo '[{"name":"local","coordinate":{"serverURL":"http://127.0.0.1:9090","organizationID":"org-local"}},{"name":"shared","coordinate":{"serverURL":"https://hub.example.com","organizationID":"org-shared"}}]' ;;
  local:component\ list*)
    echo '[{"Component":{"Slug":"api","ComponentID":"c-api"}}]' ;;
  local:space\ list*)
    echo '[{"Space":{"Slug":"api-base","SpaceID":"sp-base","ComponentID":"c-api","Annotations":{}},"Component":{"Slug":"api"}},{"Space":{"Slug":"api-live","SpaceID":"sp-live","ComponentID":"c-api","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"sp-base"}},"Component":{"Slug":"api"}}]' ;;
  local:unit\ list\ --space\ api-base*)
    echo '[{"Unit":{"Slug":"app","UnitID":"u-base","ToolchainType":"AppConfig/Env","HeadRevisionNum":2,"LastChangeDescription":"base rev 2","Labels":{"Team":"core"},"Annotations":{"OwnerNote":"keep,me","Existing":"ok"}}}]' ;;
  local:unit\ list\ --space\ api-live*)
    echo '[{"Unit":{"Slug":"app","UnitID":"u-live","ToolchainType":"AppConfig/Env","HeadRevisionNum":1,"LastChangeDescription":"live rev 1"}}]' ;;
  local:unit\ data\ app\ --space\ api-base*)
    echo 'LOG_LEVEL=info' ;;
  local:unit\ data\ app\ --space\ api-live*)
    echo 'LOG_LEVEL=info' ;;
  local:api\ GET\ */mutation_sources*)
    echo '{"MutationSources":[]}' ;;
  local:revision\ list\ --space\ api-base\ app*)
    echo '[{"Revision":{"RevisionNum":1,"Description":"init","CreatedAt":"2026-11-28T09:00:00Z","UserID":"u-1"}},{"Revision":{"RevisionNum":2,"Description":"base rev 2","CreatedAt":"2026-11-28T09:30:00Z","UserID":"u-1"}}]' ;;
  local:revision\ list\ --space\ api-live\ app*)
    echo '[]' ;;
  local:user\ list*)
    echo '[{"User":{"UserID":"u-1","Username":"alex"}}]' ;;
  shared:component\ list*)
    echo '[]' ;;
  shared:space\ list*)
    echo '[]' ;;
  shared:unit\ list\ --space\ api-live*)
    # variant create clones api-base/app annotations into api-live/app
    echo '[{"Unit":{"Slug":"app","Annotations":{"Existing":"ok","confighub-mini.history-count":"2","confighub-mini.history-sha256":"stale-sha"}}}]' ;;
  shared:unit\ data\ app\ --space\ api-live*)
    echo 'LOG_LEVEL=info' ;;
  *:\ *\ list*|*:link\ list*|*:trigger\ list*|*:attestation\ list*|*:serviceaccount\ list*)
    echo '[]' ;;
  *)
    ;;
esac
`, dstLog)
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	src := cubclient.Client{Cub: cub, Config: dir, Context: "local"}
	dst := cubclient.Client{Cub: cub, Config: dir, Context: "shared"}

	b, ok, err := readHub(src, "local", "", []string{"api"}, nil)
	if err != nil || !ok {
		t.Fatalf("readHub: ok=%v err=%v", ok, err)
	}
	wantSHA := historySHA256(b.Spaces[0].Units[0].History)
	if wantSHA == "" || len(b.Spaces[0].Units[0].History) != 2 {
		t.Fatalf("unexpected base history: %+v", b.Spaces[0].Units[0].History)
	}

	// Round-trip through writeCopyFile -> readCopyFile just like --to-file / --from-file.
	bundlePath := filepath.Join(dir, "grad.tar.gz")
	if _, err := writeCopyFile(bundlePath, b); err != nil {
		t.Fatalf("writeCopyFile: %v", err)
	}
	reloaded, err := readCopyFile(bundlePath)
	if err != nil {
		t.Fatalf("readCopyFile: %v", err)
	}

	out := capture(t, func() {
		err = writeHub(dst, reloaded, "grad.tar.gz", "", false, true, false, time.Now())
	})
	if err != nil {
		t.Fatalf("writeHub: %v\n%s", err, out)
	}

	loggedBytes, err := os.ReadFile(dstLog)
	if err != nil {
		t.Fatal(err)
	}
	logged := string(loggedBytes)

	// Base unit create must carry both history attestation annotations and existing flags, skipping comma annotation.
	var baseCreate string
	var liveUpdate string
	for _, line := range strings.Split(logged, "\n") {
		if strings.HasPrefix(line, "unit create --space api-base app ") {
			baseCreate = line
		}
		if strings.HasPrefix(line, "unit update --space api-live app ") {
			liveUpdate = line
		}
	}
	if baseCreate == "" {
		t.Fatalf("missing unit create for api-base/app in:\n%s", logged)
	}
	for _, want := range []string{
		"--label Team=core",
		"--annotation Existing=ok",
		"--annotation " + copyHistoryCountKey + "=2",
		"--annotation " + copyHistorySHA256Key + "=" + wantSHA,
	} {
		if !strings.Contains(baseCreate, want) {
			t.Errorf("base unit create missing %q:\n%s", want, baseCreate)
		}
	}
	if strings.Contains(baseCreate, "OwnerNote=") {
		t.Errorf("comma-containing annotation must be skipped:\n%s", baseCreate)
	}
	// Cloned variant had no history of its own, so stale inherited history annotations must be cleared.
	for _, want := range []string{
		"--annotation " + copyHistoryCountKey + "=",
		"--annotation " + copyHistorySHA256Key + "=",
	} {
		if !strings.Contains(liveUpdate, want) {
			t.Errorf("variant unit update missing stale cleanup %q:\n%s", want, liveUpdate)
		}
	}
}

func writeFakeCub(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCopyHistoryNativeReplayAndGracefulFallback(t *testing.T) {
	dir := t.TempDir()

	// 1. Server supports POST space/<space>/unit/<unit>/revisions/import
	okLog := filepath.Join(dir, "ok.log")
	okCub := writeFakeCub(t, dir, "ok-cub", `#!/bin/sh
echo "$*" >> "`+okLog+`"
case "$*" in
  *"api POST space/shop-base/unit/app/revisions/import"*)
    exit 0
    ;;
esac
echo "unexpected: $*" >&2
exit 1
`)
	revs := []copyRevision{
		{Revision: 1, Description: "Initial adoption", CreatedAt: "2026-11-28T10:00:00Z", Creator: "alexis"},
		{Revision: 2, Description: "Enable cache", CreatedAt: "2026-11-29T12:00:00Z", Creator: "agent", Approver: "alexis"},
	}
	if !replayUnitHistory(cubclient.Client{Cub: okCub, Context: "dst"}, "shop-base", "app", revs, dir) {
		t.Fatalf("expected replayUnitHistory to return true when server accepts /revisions/import")
	}
	logRaw, err := os.ReadFile(okLog)
	if err != nil || !strings.Contains(string(logRaw), "--context dst api POST space/shop-base/unit/app/revisions/import") {
		t.Fatalf("expected cub api POST invocation in log, got %q (err=%v)", string(logRaw), err)
	}
	payloadRaw, err := os.ReadFile(filepath.Join(dir, "revisions-app.json"))
	if err != nil {
		t.Fatalf("expected revisions-app.json payload file: %v", err)
	}
	if !strings.Contains(string(payloadRaw), `"description":"Enable cache"`) || !strings.Contains(string(payloadRaw), `"approver":"alexis"`) {
		t.Fatalf("revisions payload missing expected metadata: %s", payloadRaw)
	}

	// 2. Older server returns 404/exit 1 -> falls back gracefully (returns false, no panic/fatal)
	failCub := writeFakeCub(t, dir, "fail-cub", `#!/bin/sh
echo "404 Not Found" >&2
exit 1
`)
	if replayUnitHistory(cubclient.Client{Cub: failCub, Context: "dst"}, "shop-base", "app", revs, dir) {
		t.Fatalf("expected replayUnitHistory to return false on unsupported endpoint")
	}
}
