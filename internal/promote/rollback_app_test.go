package promote

import (
	"strings"
	"testing"
)

// shopHub answers as a hub whose shop-live took shop-base/adopt and then
// shop-base/upload-3, each by an approved change order, and a later change
// on the copy itself. second is the revisions of a second Unit, or "".
func shopHub(t *testing.T, second string) (cub, log string) {
	t.Helper()
	units := `[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]`
	answers := map[string]string{
		"revision list app --space shop-live": `[{"Revision":{"RevisionNum":1}},{"Revision":{"RevisionNum":2,"ChangeOrders":{"o-adopt":{}}}},
			{"Revision":{"RevisionNum":3,"ChangeOrders":{"o-upload":{}}}},{"Revision":{"RevisionNum":4}}]`,
		"revision list app --space shop-live --change-order shop-base/upload-3": `[{"Revision":{"RevisionNum":3}}]`,
		"changeorder list": `[{"ChangeOrder":{"ChangeOrderID":"o-adopt","SpaceSlug":"shop-base","Slug":"adopt"}},
			{"ChangeOrder":{"ChangeOrderID":"o-upload","SpaceSlug":"shop-base","Slug":"upload-3"}},
			{"ChangeOrder":{"ChangeOrderID":"o-db","SpaceSlug":"shop-base","Slug":"upload-4"}}]`,
		"revision data app 2 --space shop-live":   "LIMIT=60\n",
		"revision data app 3 --space shop-live":   "LIMIT=90\n",
		"unit data --space shop-live app":         "LIMIT=90\n",
		"space get shop-live":                     `{"Space":{"Slug":"shop-live","ComponentID":"c-shop"}}`,
		"component get c-shop":                    `{"Component":{"Slug":"shop","AllowedChangeWorkflowIDs":["wf"]}}`,
		"changeworkflow get --space workflows wf": `{"ChangeWorkflow":{"Slug":"shop-live-approval","Stages":[{"Name":"live","Prerequisites":["approval"]}]}}`,
		"unit get --space shop-base app":          `{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}`,
		"unit data app --space shop-base":         "LIMIT=90\n",
	}
	if second != "" {
		units = `[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}},{"Unit":{"Slug":"db","ToolchainType":"AppConfig/Env"}}]`
		answers["revision list db --space shop-live"] = second
	}
	answers["unit list --space shop-live"] = units
	cub, log = fake(t, "cub", answers)
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

// cub mini rollback APP, with no change order named, proposes rolling back
// the last change approved into the app's production copy, as naming that
// order does: set back in the base, behind a change order the owner approves.
func TestRollbackByTheAppsName(t *testing.T) {
	cub, log := shopHub(t, "")
	var err error
	said := capture(t, func() { err = Rollback(cub, []string{"shop", "--reason", "Checkout slowed", "--dry-run"}) })
	t.Logf("$ cub mini rollback shop --reason \"Checkout slowed\" --dry-run\n%s", said)
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	for _, want := range []string{
		"The last change approved into shop-live is shop-base/upload-3.",
		"sets back in the shared settings (shop-base)",
		"LIMIT: 90 → 60",
		"until you approve the change",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("does not say %q:\n%s", want, said)
		}
	}
	if calls := logOf(t, log); strings.Contains(calls, "function set") || strings.Contains(calls, "changeorder create") {
		t.Errorf("a dry run wrote:\n%s", calls)
	}
}

// Where the copy's Units last took different orders, rollback does not
// guess: it names them and changes nothing; and a copy no order reached has
// nothing approved to roll back.
func TestRollbackByTheAppsNameDoesNotGuess(t *testing.T) {
	cub, log := shopHub(t, `[{"Revision":{"RevisionNum":2,"ChangeOrders":{"o-db":{}}}}]`)
	err := Rollback(cub, []string{"shop", "--reason", "Checkout slowed"})
	if err == nil || !strings.Contains(err.Error(), "it is not guessed which to roll back") ||
		!strings.Contains(err.Error(), "shop-base/upload-3, shop-base/upload-4") {
		t.Errorf("two last orders: %v", err)
	}
	if calls := logOf(t, log); strings.Contains(calls, "function set") || strings.Contains(calls, "changeorder create") {
		t.Errorf("wrote:\n%s", calls)
	}
	cub, _ = fake(t, "cub", map[string]string{
		"unit list --space shop-live":         `[{"Unit":{"Slug":"app"}}]`,
		"revision list app --space shop-live": `[{"Revision":{"RevisionNum":1}}]`,
	})
	if err := Rollback(cub, []string{"shop", "--reason", "x"}); err == nil || !strings.Contains(err.Error(), "nothing came to shop-live by a change order") {
		t.Errorf("no order: %v", err)
	}
}
