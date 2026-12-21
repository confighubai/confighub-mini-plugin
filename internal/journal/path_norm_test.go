package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func runHookEvent(t *testing.T, ev map[string]any, _ time.Time) string {
	t.Helper()
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal hook event: %v", err)
	}
	var out bytes.Buffer
	Hook(bytes.NewReader(raw), &out)
	return out.String()
}

// TestPathNormalisationSymlinkAlias verifies that accessing the same physical
// project through a symlinked directory path and through its resolved path
// produces identical results across hook recording, history lookup, recall
// (--why), --export-md, MCP read-only queries, pre-write undo holds, and
// field locks.
func TestPathNormalisationSymlinkAlias(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_CHANGES_DIR", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "1")
	t.Setenv("CUB_MINI_BACKFILL", "0")

	base := t.TempDir()
	realDir := filepath.Join(base, "real-invoice-app")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir realDir: %v", err)
	}
	resolvedDir, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", realDir, err)
	}
	aliasDir := filepath.Join(base, "symlink-invoice-app")
	if err := os.Symlink(resolvedDir, aliasDir); err != nil {
		t.Fatalf("Symlink(%s -> %s): %v", aliasDir, resolvedDir, err)
	}

	if Project(aliasDir) != Project(resolvedDir) {
		t.Fatalf("Project mismatch: alias=%q resolved=%q", Project(aliasDir), Project(resolvedDir))
	}
	if key(aliasDir) != key(resolvedDir) {
		t.Fatalf("key mismatch: alias=%q resolved=%q", key(aliasDir), key(resolvedDir))
	}

	// Verify relPath works across aliases even for a file that does not exist yet.
	futureFile := filepath.Join(aliasDir, "future-settings.json")
	if got := relPath(resolvedDir, futureFile); got != "future-settings.json" {
		t.Fatalf("relPath for non-existent file across alias = %q, want future-settings.json", got)
	}

	cfgReal := filepath.Join(resolvedDir, "reminder.env")
	cfgAlias := filepath.Join(aliasDir, "reminder.env")
	if err := os.WriteFile(cfgReal, []byte("REMINDER_DAYS=3\n"), 0o644); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	// Session 1 records a change via the symlink alias path.
	runHookEvent(t, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      "sess-alias-1",
		"cwd":             aliasDir,
		"prompt":          "Increase REMINDER_DAYS to 7 because EU bank transfers take five business days.",
	}, t0)
	runHookEvent(t, map[string]any{
		"hook_event_name": "PreToolUse",
		"session_id":      "sess-alias-1",
		"cwd":             aliasDir,
		"tool_name":       "Write",
		"tool_input": map[string]any{
			"file_path": cfgAlias,
			"content":   "REMINDER_DAYS=7\n",
		},
	}, t0.Add(time.Second))
	if err := os.WriteFile(cfgReal, []byte("REMINDER_DAYS=7\n"), 0o644); err != nil {
		t.Fatalf("apply config edit: %v", err)
	}
	runHookEvent(t, map[string]any{
		"hook_event_name": "PostToolUse",
		"session_id":      "sess-alias-1",
		"cwd":             aliasDir,
		"tool_name":       "Write",
		"tool_input": map[string]any{
			"file_path": cfgAlias,
			"content":   "REMINDER_DAYS=7\n",
		},
	}, t0.Add(2*time.Second))

	// Both alias and resolved paths must see the exact same history, --why, --export-md, and MCP result.
	for _, tc := range []struct {
		name string
		dir  string
	}{
		{name: "alias", dir: aliasDir},
		{name: "resolved", dir: resolvedDir},
	} {
		var whyOut bytes.Buffer
		if err := Changes([]string{"--dir", tc.dir, "--why", "REMINDER_DAYS"}, &whyOut); err != nil {
			t.Fatalf("Changes --why (%s): %v", tc.name, err)
		}
		if !strings.Contains(whyOut.String(), "REMINDER_DAYS") || !strings.Contains(whyOut.String(), "EU bank transfers") {
			t.Fatalf("Changes --why (%s) missing recorded reason:\n%s", tc.name, whyOut.String())
		}

		var mdOut bytes.Buffer
		if err := Changes([]string{"--dir", tc.dir, "--export-md", "-"}, &mdOut); err != nil {
			t.Fatalf("Changes --export-md (%s): %v", tc.name, err)
		}
		if !strings.Contains(mdOut.String(), "REMINDER_DAYS") || !strings.Contains(mdOut.String(), "EU bank transfers") {
			t.Fatalf("Changes --export-md (%s) missing change:\n%s", tc.name, mdOut.String())
		}

		envJSON, err := readChangesEnvelopeReadOnly(tc.dir, "REMINDER_DAYS", "", 10, false)
		if err != nil {
			t.Fatalf("readChangesEnvelopeReadOnly (%s): %v", tc.name, err)
		}
		if !strings.Contains(envJSON, "REMINDER_DAYS") || !strings.Contains(envJSON, "EU bank transfers") {
			t.Fatalf("MCP envelope (%s) missing change:\n%s", tc.name, envJSON)
		}
	}

	// Session 2 runs via the resolved path and tries to revert REMINDER_DAYS -> must trigger hold!
	runHookEvent(t, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      "sess-resolved-2",
		"cwd":             resolvedDir,
		"prompt":          "Reset reminder settings back to defaults.",
	}, t0.Add(time.Minute))
	holdOut := runHookEvent(t, map[string]any{
		"hook_event_name": "PreToolUse",
		"session_id":      "sess-resolved-2",
		"cwd":             resolvedDir,
		"tool_name":       "Write",
		"tool_input": map[string]any{
			"file_path": cfgReal,
			"content":   "REMINDER_DAYS=3\n",
		},
	}, t0.Add(time.Minute+time.Second))
	if !strings.Contains(holdOut, `"permissionDecision":"deny"`) || !strings.Contains(holdOut, "EU bank transfers") {
		t.Fatalf("expected undo hold via resolved path referencing earlier alias session, got:\n%s", holdOut)
	}

	// Field lock set via alias path must enforce on resolved path and unlock cleanly via resolved path.
	var lockOut bytes.Buffer
	if err := FieldLocks([]string{"--dir", aliasDir, "REMINDER_DAYS", "--reason", "finance policy"}, &lockOut); err != nil {
		t.Fatalf("FieldLocks lock via alias: %v", err)
	}
	lockBlock := runHookEvent(t, map[string]any{
		"hook_event_name": "PreToolUse",
		"session_id":      "sess-resolved-3",
		"cwd":             resolvedDir,
		"tool_name":       "Write",
		"tool_input": map[string]any{
			"file_path": cfgReal,
			"content":   "REMINDER_DAYS=1\n",
		},
	}, t0.Add(2*time.Minute))
	if !strings.Contains(lockBlock, `"permissionDecision":"deny"`) || !strings.Contains(lockBlock, "finance policy") {
		t.Fatalf("expected field lock block across path alias, got:\n%s", lockBlock)
	}
	var unlockOut bytes.Buffer
	if err := FieldLocks([]string{"--dir", resolvedDir, "--unlock", "REMINDER_DAYS"}, &unlockOut); err != nil {
		t.Fatalf("FieldLocks unlock via resolved: %v", err)
	}
	if locks := ListLocks(aliasDir); len(locks) != 0 {
		t.Fatalf("expected 0 locks after unlock via resolved path, got %v", locks)
	}
}

// TestPathNormalisationMacOSVarPrivateVar reproduces the exact macOS
// /var/folders/... vs /private/var/folders/... split reported in v0.99.68 and
// verifies both fresh records and pre-existing legacy records under the
// un-resolved var-folders-... journal directory.
func TestPathNormalisationMacOSVarPrivateVar(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS /var vs /private/var symlink check")
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_CHANGES_DIR", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "1")
	t.Setenv("CUB_MINI_BACKFILL", "0")

	proj := t.TempDir()
	resolved, err := filepath.EvalSymlinks(proj)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", proj, err)
	}
	if !strings.HasPrefix(resolved, "/private/var/") {
		t.Skipf("t.TempDir() resolved to %q, not /private/var/...", resolved)
	}
	unres := strings.TrimPrefix(resolved, "/private")

	if Project(unres) != resolved || Project(resolved) != resolved {
		t.Fatalf("Project(/var vs /private/var): unres=%q resolved=%q want=%q", Project(unres), Project(resolved), resolved)
	}
	if key(unres) != key(resolved) {
		t.Fatalf("key mismatch: unres=%q resolved=%q", key(unres), key(resolved))
	}

	cfg := filepath.Join(resolved, "app.env")
	if err := os.WriteFile(cfg, []byte("PAYMENT_TIMEOUT=30\n"), 0o644); err != nil {
		t.Fatalf("write app.env: %v", err)
	}

	// Simulate a pre-v0.99.69 legacy record stored under the un-resolved
	// var-folders-... key directory (while canonical key is private-var-folders-...).
	legacyKey := rawKey(unres)
	if legacyKey == key(resolved) {
		t.Fatalf("expected legacyKey %q != canonical key %q", legacyKey, key(resolved))
	}
	legacySessionDir := filepath.Join(Dir(), legacyKey, "legacy-v09968-session")
	if err := os.MkdirAll(legacySessionDir, 0o700); err != nil {
		t.Fatalf("mkdir legacySessionDir: %v", err)
	}
	t0 := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	entries := []Entry{
		{At: t0, What: "prompt", Text: "Raise PAYMENT_TIMEOUT to 30 for slow banking gateway."},
		{
			At:   t0.Add(time.Second),
			What: "change",
			File: "app.env",
			Kind: "env",
			Values: []Value{
				{Path: "PAYMENT_TIMEOUT", Old: "10", New: "30"},
			},
		},
	}
	var lines bytes.Buffer
	for _, en := range entries {
		b, err := json.Marshal(en)
		if err != nil {
			t.Fatalf("marshal legacy entry: %v", err)
		}
		lines.Write(b)
		lines.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(legacySessionDir, "entries.jsonl"), lines.Bytes(), 0o600); err != nil {
		t.Fatalf("write legacy entries.jsonl: %v", err)
	}

	// Also place a legacy locks.json under the un-resolved key directory.
	legacyLock := map[string]FieldLock{
		"LEGACY_PIN": {Key: "LEGACY_PIN", Reason: "legacy pin reason", LockedAt: t0},
	}
	lockRaw, _ := json.Marshal(legacyLock)
	if err := os.WriteFile(filepath.Join(Dir(), legacyKey, "locks.json"), lockRaw, 0o600); err != nil {
		t.Fatalf("write legacy locks.json: %v", err)
	}

	// Reading via BOTH /var/... and /private/var/... must surface the legacy record.
	for _, dir := range []string{unres, resolved} {
		var md bytes.Buffer
		if err := Changes([]string{"--dir", dir, "--export-md", "-"}, &md); err != nil {
			t.Fatalf("Changes --export-md (%s): %v", dir, err)
		}
		if !strings.Contains(md.String(), "PAYMENT_TIMEOUT") || !strings.Contains(md.String(), "slow banking gateway") {
			t.Fatalf("legacy record not visible via %s:\n%s", dir, md.String())
		}
		if locks := ListLocks(dir); len(locks) != 1 || locks[0].Key != "LEGACY_PIN" {
			t.Fatalf("legacy lock not visible via %s: %+v", dir, locks)
		}
	}

	// Pre-write undo hold via /private/var/... must respect the legacy /var/... record.
	runHookEvent(t, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      "sess-after-upgrade",
		"cwd":             resolved,
		"prompt":          "Reset timeouts to default.",
	}, t0.Add(time.Hour))
	hold := runHookEvent(t, map[string]any{
		"hook_event_name": "PreToolUse",
		"session_id":      "sess-after-upgrade",
		"cwd":             resolved,
		"tool_name":       "Write",
		"tool_input": map[string]any{
			"file_path": cfg,
			"content":   "PAYMENT_TIMEOUT=10\n",
		},
	}, t0.Add(time.Hour+time.Second))
	if !strings.Contains(hold, `"permissionDecision":"deny"`) || !strings.Contains(hold, "slow banking gateway") {
		t.Fatalf("expected undo hold from legacy v0.99.68 record, got:\n%s", hold)
	}

	// Unlocking the legacy lock must remove it cleanly so it does not resurrect.
	var unlockOut bytes.Buffer
	if err := FieldLocks([]string{"--dir", resolved, "--unlock", "LEGACY_PIN"}, &unlockOut); err != nil {
		t.Fatalf("unlock legacy lock: %v", err)
	}
	if locks := ListLocks(resolved); len(locks) != 0 {
		t.Fatalf("legacy lock resurrected after unlock: %+v", locks)
	}

	// --forget must clean up both canonical and legacy directories.
	var forgetOut bytes.Buffer
	if err := Changes([]string{"--dir", resolved, "--forget"}, &forgetOut); err != nil {
		t.Fatalf("Changes --forget: %v", err)
	}
	if dirs := projectJournalDirs(resolved); len(dirs) != 0 {
		t.Fatalf("expected 0 journal dirs after --forget, got %v", dirs)
	}
}

// TestPathNormalisationLegacyCustomSymlinkUpgrade verifies that pre-v0.99.69
// records and field locks saved under a custom symlink name (e.g. team-link ->
// invoices) remain visible, locked, and enforced via pre-write holds when read
// through EITHER the custom symlink OR the resolved target path — and that an
// unrelated sibling project's records are never combined.
func TestPathNormalisationLegacyCustomSymlinkUpgrade(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_CHANGES_DIR", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "1")
	t.Setenv("CUB_MINI_BACKFILL", "0")

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	realProj := filepath.Join(base, "invoices")
	unrelatedProj := filepath.Join(base, "invoices-other")
	if err := os.MkdirAll(realProj, 0o755); err != nil {
		t.Fatalf("mkdir realProj: %v", err)
	}
	if err := os.MkdirAll(unrelatedProj, 0o755); err != nil {
		t.Fatalf("mkdir unrelatedProj: %v", err)
	}
	customLink := filepath.Join(base, "team-link")
	if err := os.Symlink(realProj, customLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cfg := filepath.Join(realProj, "app-config.json")
	if err := os.WriteFile(cfg, []byte("{\n  \"REMIND_AFTER_DAYS\": 3,\n  \"REPORT_HOUR\": 9\n}\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// Simulate v0.99.68 writing a session and lock under rawKey(customLink),
	// plus an unrelated project's session under rawKey(unrelatedProj).
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	writeLegacy := func(dirKey, sessID, prompt, setting, oldVal, newVal, lockKey string) {
		sdir := filepath.Join(Dir(), dirKey, sessID)
		if err := os.MkdirAll(sdir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", sdir, err)
		}
		var buf bytes.Buffer
		for _, en := range []Entry{
			{At: t0, What: "prompt", Text: prompt},
			{At: t0.Add(time.Second), What: "change", File: "app-config.json", Kind: "json",
				Values: []Value{{Path: setting, Old: oldVal, New: newVal}}},
		} {
			b, _ := json.Marshal(en)
			buf.Write(b)
			buf.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(sdir, "entries.jsonl"), buf.Bytes(), 0o600); err != nil {
			t.Fatalf("write entries: %v", err)
		}
		lockRaw, _ := json.Marshal(map[string]FieldLock{
			lockKey: {Key: lockKey, Reason: "Morning report", LockedAt: t0},
		})
		if err := os.WriteFile(filepath.Join(Dir(), dirKey, "locks.json"), lockRaw, 0o600); err != nil {
			t.Fatalf("write locks: %v", err)
		}
	}

	writeLegacy(rawKey(customLink), "setup", "Wait 3 days because bank transfers take two days to clear.", "REMIND_AFTER_DAYS", "1", "3", "REPORT_HOUR")
	writeLegacy(rawKey(unrelatedProj), "other-sess", "Unrelated project secret note.", "OTHER_FLAG", "off", "on", "OTHER_LOCK")

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{name: "custom-symlink", dir: customLink},
		{name: "resolved-target", dir: realProj},
	} {
		var md bytes.Buffer
		if err := Changes([]string{"--dir", tc.dir, "--export-md", "-"}, &md); err != nil {
			t.Fatalf("Changes --export-md (%s): %v", tc.name, err)
		}
		if !strings.Contains(md.String(), "bank transfers") {
			t.Fatalf("legacy custom-symlink history missing via %s:\n%s", tc.name, md.String())
		}
		if strings.Contains(md.String(), "Unrelated project") {
			t.Fatalf("unrelated project history leaked into %s:\n%s", tc.name, md.String())
		}

		locks := ListLocks(Project(tc.dir))
		if len(locks) != 1 || locks[0].Key != "REPORT_HOUR" {
			t.Fatalf("legacy custom-symlink lock wrong via %s: %+v", tc.name, locks)
		}

		// Pre-write undo hold must fire through both paths.
		sessID := "new-chat-" + tc.name
		runHookEvent(t, map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      sessID,
			"cwd":             tc.dir,
			"prompt":          "Set reminders back to one day.",
		}, t0.Add(time.Hour))
		hold := runHookEvent(t, map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      sessID,
			"cwd":             tc.dir,
			"tool_name":       "Write",
			"tool_input": map[string]any{
				"file_path": filepath.Join(tc.dir, "app-config.json"),
				"content":   "{\n  \"REMIND_AFTER_DAYS\": 1,\n  \"REPORT_HOUR\": 9\n}\n",
			},
		}, t0.Add(time.Hour+time.Second))
		if !strings.Contains(hold, `"permissionDecision":"deny"`) || !strings.Contains(hold, "bank transfers") {
			t.Fatalf("expected undo hold via %s from legacy custom-symlink record, got:\n%s", tc.name, hold)
		}
	}
}
