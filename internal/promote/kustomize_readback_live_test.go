package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The read-back is the check that holds whatever an overlay does. Here the
// named refusals are taken out: each input they would have refused goes on
// to be written to a hub. The read-back, or the hub part way through, has to
// refuse every one, and nothing of it may be left in the hub.
func TestTheReadBackRefusesWhatTheNamedRefusalsWould(t *testing.T) {
	pkg, output := os.Getenv("PRD_LIVE_PACKAGE"), os.Getenv("PRD_KUSTOMIZE_READBACK_RESULT")
	if pkg == "" || output == "" {
		t.Skip("set PRD_LIVE_PACKAGE and PRD_KUSTOMIZE_READBACK_RESULT for the read-back against a hub")
	}
	cub, w, has := inputsHub(t, pkg, "kustomize-readback")
	var rows []map[string]any
	counts := map[string]int{}
	for i, in := range kustomizeInputs() {
		dir := filepath.Join(w, "inputs", in.Name)
		writeInput(t, dir, in)
		k, err := readKustomize(dir, false)
		if err != nil || k == nil {
			// Refused while it is read.
			continue
		}
		app := fmt.Sprintf("rb%d", i+1)
		var named string
		switch live := k.own["live"]; {
		case len(k.unheld) > 0:
			named = k.unheld[0].refusal()
			k.unheld = nil
		case in.Want == "carried" && len(live.Fields) > 1:
			// A carry that goes wrong: one of live's own fields is not set,
			// as if the function that sets it had not taken. Only the
			// read-back stands between that and an adopted app.
			named = "a wrong carry: live's own " + k.fieldLabel(live.Fields[0]) + " is not set"
			live.Fields = live.Fields[1:]
			k.own["live"] = live
		default:
			continue
		}
		var adoptErr error
		said := capture(t, func() { adoptErr = adoptKustomize(cub, app, dir, k, false, "", "", false, false, false) })
		row := map[string]any{"input": in.Name, "field": in.Field, "named_refusal_taken_out": strings.ReplaceAll(named, w, "$WORK")}
		rows = append(rows, row)
		outcome := "accepted"
		switch {
		case adoptErr == nil:
			row["said"] = strings.ReplaceAll(said, w, "$WORK")
			if d := copiesAgainstRenders(cub, app, dir, w, plainCopies); d != "" {
				outcome = "accepted, and the copy is not what the overlay renders"
				row["difference"] = d
			}
		case strings.Contains(adoptErr.Error(), "did not come to hold what"):
			outcome = "refused by the read-back"
		default:
			outcome = "refused part way, by the hub"
		}
		if adoptErr != nil {
			row["refusal"] = strings.ReplaceAll(adoptErr.Error(), w, "$WORK")
			if left := leftBehind(has, app, dir); len(left) > 0 {
				outcome += ", and left behind"
				row["left_behind"] = left
			}
		}
		takeOut(cub, has, app)
		row["outcome"] = outcome
		row["pass"] = adoptErr != nil && row["left_behind"] == nil && strings.Contains(adoptErr.Error(), "nothing was adopted")
		counts[outcome]++
		if row["pass"] != true {
			t.Errorf("%s: with its named refusal taken out, %s: %v%v", in.Name, outcome, row["refusal"], row["difference"])
		}
	}
	passed := 0
	for _, r := range rows {
		if r["pass"] == true {
			passed++
		}
	}
	if len(rows) < 10 {
		t.Errorf("only %d inputs are refused by name or carried with a wrong carry planted; the read-back was tried on too few", len(rows))
	}
	record := map[string]any{"what": "each input adopt refuses by name, adopted on a hub with that refusal taken out: the read-back, or the hub part way through, has to refuse it and leave nothing behind",
		"inputs": len(rows), "passed": passed, "outcomes": counts, "results": rows,
		"limits": []string{"The named refusals are taken out in the test, not in a build of the product.", "One small synthetic app for each input, on a local hub."}}
	b, _ := json.MarshalIndent(record, "", "  ")
	if err := os.WriteFile(output, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
