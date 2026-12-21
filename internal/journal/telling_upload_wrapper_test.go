package journal

import (
	"strings"
	"testing"
)

// What cub mini upload prints when production waits for the person, as the
// Daytona starter's propose script prints it from inside its sandbox.
const wrappedUpload = "Changed the shared settings (batch-base), with the reason: Increase the batch size after a queue spike.\n  DAYTONA_BATCH_LIMIT: 120 → 240\nStaging has DAYTONA_BATCH_LIMIT=240 now, from app.env.\n\nProduction keeps its current settings until you approve this change. To see the change and approve it:\n  ~/.confighub/mini/cub mini approve batch-base/upload-20261114-101500-ab12\nProposal returned; sandbox production remains at 120.\n"

// An upload run by a script, or an app with the hub inside, is told as an
// upload run by hand is: the plugin cannot read the script's cub command, so
// the hub's own sentences in what it printed are enough. Before, the change
// that waited for the person was told of only when "mini upload" was on the
// command line.
func TestToldOfTheChangeAnUploadThroughAScriptProposed(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Double the batch size"})
	send("one", bashSaid(`./examples/daytona-starter/propose ./batch ./returned`, wrappedUpload))
	line := systemMessage(t, send("one", stop("Proposed.")))
	if !strings.Contains(line, "Production") || !strings.Contains(line, "waits for your yes") || !strings.Contains(line, "cub variant approve --change-order batch-base/upload-20261114-101500-ab12") || !strings.Contains(line, "DAYTONA_BATCH_LIMIT to 240") {
		t.Errorf("the change that waits was not told:\n%s", line)
	}
}

// The same sentences read from a page the agent shows, as cat prints it,
// are not the hub's: nothing is told.
func TestAnUploadQuotedInAFileIsNotTold(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "What does the walkthrough say?"})
	send("one", bashSaid(`cat returned/proposal.txt`, wrappedUpload))
	if out := send("one", stop("It proposed a change.")); strings.Contains(out, "waits for your yes") {
		t.Errorf("told of a change from a file the agent read: %s", out)
	}
}

// What an upload kept in the shared settings, with its reason, is read from
// its own sentence, wherever it is printed: by cub, or by a script that runs it.
func TestTheHubKeptWhatAnUploadChanged(t *testing.T) {
	for _, line := range []string{`cub mini upload batch --change-desc "Increase the batch size after a queue spike."`, `./propose ./batch ./returned`} {
		kept := keptIn(line, wrappedUpload)
		if len(kept) != 1 || kept[0].Text != "batch-base" || len(kept[0].Values) != 1 {
			t.Fatalf("%s: kept %+v", line, kept)
		}
		v := kept[0].Values[0]
		if v.Path != "DAYTONA_BATCH_LIMIT" || v.Old != "120" || v.New != "240" || v.Reason != "Increase the batch size after a queue spike." {
			t.Errorf("%s: kept %+v", line, v)
		}
	}
	if kept := keptIn(`cat returned/proposal.txt`, wrappedUpload); len(kept) != 0 {
		t.Errorf("kept read from a file: %+v", kept)
	}
}
