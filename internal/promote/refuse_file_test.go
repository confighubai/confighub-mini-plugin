package promote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// fileOrderRow is a file proposal as cub changeorder list gives it: an order
// of type Invoke in the app's file-proposals Space, whose one parameter is
// the settings it sets.
func fileOrderRow(slug, state, reason, updated string, settings map[string]string) map[string]any {
	var attrs []map[string]any
	for k, v := range settings {
		attrs = append(attrs, map[string]any{"ResourceType": "*", "AttributeName": k, "Path": k, "DataType": "string", "Value": v})
	}
	b, _ := json.Marshal(attrs)
	return map[string]any{"ChangeOrder": map[string]any{"SpaceSlug": "greeter-file-proposals", "Slug": slug, "ChangeOrderID": "co-" + slug, "State": state,
		"UpdateType": "Invoke", "AbortedReason": reason, "UpdatedAt": updated, "CreatedAt": updated,
		"Description": "The app is slow. Turn on debug logging so we can see what is happening.",
		"InScopeSpaceIDs": []any{"sp-draft", "sp-live"}, "Parameters": map[string]any{"attributes": string(b)}}}
}

// A refused file proposal is named "refused before" when a later file
// proposal asks for the same value again, as an upload's is.
func TestARefusedFileProposalIsNamedWhenItComesBack(t *testing.T) {
	orders := []map[string]any{fileOrderRow("file-1", "Aborted", "Debug logs leak customer emails", "2026-11-11T18:30:00Z", map[string]string{"LOG_LEVEL": "debug"})}
	w := waitingOrder{base: "greeter-file-proposals", name: "file-2", scope: []string{"greeter-file-proposals", "greeter-live"}, fileOrder: map[string]any{},
		changes: [][]string{nil, {"app: LOG_LEVEL=info → LOG_LEVEL=debug", "app: REQUEST_TIMEOUT_SECONDS= → REQUEST_TIMEOUT_SECONDS=60"}},
		heads:   []string{"", ""}, gates: []string{"", ""}, after: []string{"", ""}}
	waiting := []waitingOrder{w}
	noteRefusals(waiting, orders)
	said := stdoutOfPrint(t, waiting[0].show)
	want := "    LOG_LEVEL: info → debug (refused before, in greeter-file-proposals/file-1: Debug logs leak customer emails)\n"
	if !strings.Contains(said, want) {
		t.Errorf("said\n%s\nwant\n%s", said, want)
	}
	if strings.Contains(said, "60 (refused") {
		t.Errorf("named a value never refused:\n%s", said)
	}
}

// cub mini refuse of a file proposal says what refusing it does, with the
// Spaces it is about: nothing reached the app's live copy, and nothing stays
// in the proposals' Space for a later order to carry. It leaves the refusal
// for the plugin and says, then, that the next agent is told the reason.
func TestRefuseOfAFileProposalNamesTheRightSpace(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "orders.json")
	rows := []map[string]any{fileOrderRow("file-1", "New", "", "2026-11-11T18:30:00Z", map[string]string{"LOG_LEVEL": "debug"})}
	b, _ := json.Marshal(rows)
	if err := os.WriteFile(state, b, 0o600); err != nil {
		t.Fatal(err)
	}
	spaces := `[{"Space":{"SpaceID":"sp-draft","Slug":"greeter-file-proposals"}},{"Space":{"SpaceID":"sp-live","Slug":"greeter-live"}}]`
	cub := filepath.Join(dir, "cub")
	script := "#!/bin/sh\nwhile [ \"${1#--}\" != \"$1\" ]; do shift 2; done\ncase \"$1 $2\" in\n" +
		"  \"changeorder list\") cat '" + state + "' ;;\n" +
		"  \"space list\") echo '" + spaces + "' ;;\n" +
		"  \"changeorder update\") echo \"$*\" >> '" + filepath.Join(dir, "updated") + "' ;;\n" +
		"  *) exit 1 ;;\nesac\nexit 0\n"
	if err := os.WriteFile(cub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(dir, "cfg"))
	t.Setenv("CUB_CONTEXT", "greeter-owner")
	var err error
	said := stdoutOfPrint(t, func() { err = Refuse(cub, []string{"greeter-file-proposals/file-1", "--reason", "Debug logs leak customer emails"}) })
	if err != nil {
		t.Fatal(err)
	}
	want := "Refused greeter-file-proposals/file-1, with your reason: Debug logs leak customer emails\n" +
		"Production (greeter-live) does not get it, and the next production change proposed from the app's files starts again from what production holds. If the value is proposed again, cub mini waiting and cub mini approve will show it as a value you refused, with your reason.\n" +
		"With the ConfigHub plugin, the next agent on this machine that finds or sets LOG_LEVEL=debug where production would take it is told your reason.\n"
	if !strings.HasSuffix(said, want) {
		t.Errorf("said\n%s\nwant it to end\n%s", said, want)
	}
	if strings.Contains(said, "stays in") {
		t.Errorf("named the proposals' Space as keeping the change:\n%s", said)
	}
	note, _ := os.ReadFile(filepath.Join(dir, "cfg", "agent-changes", "refusals.jsonl"))
	var r journal.Refusal
	if json.Unmarshal(note, &r) != nil || r.App != "greeter" || !r.Production || !r.File || len(r.Values) != 1 || r.Values[0] != (journal.RefusedValue{Key: "LOG_LEVEL", Value: "debug"}) || r.Reason != "Debug logs leak customer emails" {
		t.Errorf("left for the plugin: %s", note)
	}
}

// An upload's refusal is left for the plugin too, and the sentence is said;
// an order made with plain cub, whose values cannot be read, is refused
// without either.
func TestRefusalIsLeftOnlyWhereItsValuesAreKnown(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	upload := waitingOrder{base: "greeter-base", name: "upload-1", scope: []string{"greeter-live"}, proposes: []string{"app: LOG_LEVEL=info → LOG_LEVEL=debug"}}
	r, ok := refusalOf(upload.base, upload.name, "Debug logs leak customer emails", time.Now(), upload.scope, upload.refusable(), false)
	if !ok || !r.Production || r.App != "greeter" || len(r.Values) != 1 || r.Values[0].Value != "debug" {
		t.Fatalf("upload's refusal: %+v %v", r, ok)
	}
	want := "Refused greeter-base/upload-1, with your reason: Debug logs leak customer emails\n" +
		"The refused value stays in the shared settings (greeter-base) until someone changes it back, so the next change proposed from them includes it too. cub mini waiting and cub mini approve will show it as a value you refused, with your reason.\n" +
		"With the ConfigHub plugin, the next agent on this machine that finds or sets LOG_LEVEL=debug where production would take it is told your reason.\n"
	if got := refusedSaid(upload, "Debug logs leak customer emails", &r); got != want {
		t.Errorf("said\n%q\nwant\n%q", got, want)
	}
	plain := waitingOrder{base: "greeter-base", name: "fix-1", scope: []string{"greeter-live"}, invoke: true}
	if _, ok := refusalOf(plain.base, plain.name, "No", time.Now(), plain.scope, plain.refusable(), false); ok {
		t.Error("an order made with plain cub was taken as having known values")
	}
	stagingOnly := waitingOrder{base: "greeter-base", name: "upload-2", scope: []string{"greeter-staging"}, proposes: []string{"app: LOG_LEVEL=info → LOG_LEVEL=debug"}}
	if r, _ := refusalOf(stagingOnly.base, stagingOnly.name, "No", time.Now(), stagingOnly.scope, stagingOnly.refusable(), false); r.Production {
		t.Error("an order for staging taken as refused for production")
	}
}
