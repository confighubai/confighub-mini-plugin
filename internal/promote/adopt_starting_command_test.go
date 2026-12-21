package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An agent wrote api's .env.production and ran cub mini adopt. Production's
// copy is marked as starting values, and adopt leaves the order api-base/adopt
// for production. The one command adopt hands the person names that order:
// approving it brings the shared settings to production and approves the
// starting values it showed. cub mini approve api-live would approve the
// starting values alone, and leave the order waiting.
func TestAdoptWithStartingValuesNamesItsOrder(t *testing.T) {
	checkAdoptStartingCommand(t, "New", "api-base/adopt", "api-live", false)
}

func TestAdoptWithReleasedOrderNamesStandingApproval(t *testing.T) {
	checkAdoptStartingCommand(t, "Released", "api-live", "api-base/adopt", false)
}

func TestLocalAgentAdoptHoldsFirstDeliveryWithoutARecordedEdit(t *testing.T) {
	checkAdoptStartingCommand(t, "Released", "api-live", "api-base/adopt", true)
}

func checkAdoptStartingCommand(t *testing.T, state, target, wrong string, withoutRecord bool) {
	t.Helper()
	r := newAdoptRecord(t)
	if withoutRecord {
		if err := os.WriteFile(filepath.Join(r.project, ".env"), []byte("PORT=8080\n"), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		r.agentWrites("adoptstart1", ".env", "PORT=8080\n")
		r.agentWrites("adoptstart1", ".env.production", "PORT=9191\n")
	}
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
while [ "${1#--}" != "$1" ]; do shift 2; done
case "$*" in
  "changeorder get adopt --space api-base"*) echo '{"ChangeOrder":{"State":"` + state + `"}}'; exit 0 ;;
  "changeworkflow get api-live-approval"*) echo '{"ChangeWorkflow":{"AttestationPrerequisites":[{"Type":"Approval","FromUserIDs":["owner"]}]}}'; exit 0 ;;
  "unit get app --space api-live"*) echo '{"Unit":{"Slug":"app","HeadRevisionNum":2}}'; exit 0 ;;
esac
case "$1 $2" in
  "space get"|"unit data"|"unit get"|"component get") exit 1 ;;
  "unit list"|"changeorder list"|"trigger list"|"space list") echo '[]' ;;
esac
exit 0
`
	if err := os.WriteFile(cub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", "fake")
	t.Setenv("CUB_MINI_STARTERS", "")
	var err error
	said := capture(t, func() {
		args := []string{r.project, "--name", "api"}
		if withoutRecord {
			prepare := func(app, dir string) error {
				_, err := os.Stat(filepath.Join(dir, ".confighub-app"))
				return err
			}
			err = AdoptWithAgent(cub, args, false, "Codex", nil, prepare)
		} else {
			err = Adopt(cub, args)
		}
	})
	if err != nil {
		t.Fatalf("adopt: %v\n%s", err, said)
	}
	if !strings.Contains(said, StartingSaid) {
		t.Fatalf("adopt did not mark production's starting values:\n%s", said)
	}
	if !strings.Contains(said, "in a terminal of your own: cub mini approve "+target+"\n") {
		t.Errorf("adopt does not hand over the order it left for production:\n%s", said)
	}
	if strings.Contains(said, "mini approve "+wrong) {
		t.Errorf("adopt handed over the wrong target:\n%s", said)
	}
}
