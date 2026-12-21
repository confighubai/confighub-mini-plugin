package promote

import (
	"encoding/json"
	"os"
	"testing"
)

// The field that makes a Component take changes only by change order was
// renamed in ConfigHub v0.11, and a server refuses the other name. It is set
// by the name the server takes, and read by either.
func TestTheRequirementIsSetByTheServersName(t *testing.T) {
	for _, version := range []string{"v0.11.1", "v0.10.7"} {
		_, dst, read := newCopyFake(t, "v0.11.1", version)
		st := read()
		st.Hubs["dst"].Components["api"] = &copyFakeComponent{ID: "c-api"}
		b, _ := json.Marshal(st)
		if err := os.WriteFile(os.Getenv("MINI_FAKE_COPY"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := requireWorkflow(dst, "api", []string{"workflows/api-live"}); err != nil {
			t.Fatalf("%s: %v", version, err)
		}
		c := read().Hubs["dst"].Components["api"]
		if !c.Required || len(c.Allowed) != 1 {
			t.Errorf("%s: the Component is %+v", version, c)
		}
	}
	for _, comp := range []map[string]any{{"ChangeWorkflowRequired": true}, {"RequireChangeWorkflow": true}} {
		if !workflowRequired(comp) {
			t.Errorf("%v: read as not required", comp)
		}
	}
}
