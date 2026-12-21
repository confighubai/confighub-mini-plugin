package promote

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestLargeDeliveryRecordRoundTrip(t *testing.T) {
	rec := deployRecord{
		Controller: "argocd", GitURL: "https://git.example.invalid/acme/app",
		Source:  map[string]any{"repoURL": "https://git.example.invalid/acme/app", "path": strings.Repeat("ø/", 650)},
		PutBack: strings.Repeat("long-checkout/", 80),
	}
	body, err := json.Marshal(rec)
	if err != nil || len(body) <= recordValueLimit {
		t.Fatalf("expected a record above the server limit, got %d bytes: %v", len(body), err)
	}
	annotations := map[string]any{"unrelated": "keep"}
	space := map[string]any{"Annotations": annotations}
	apply := func(values map[string]any) {
		t.Helper()
		patch, err := deliveryRecordPatch(space, values)
		if err != nil {
			t.Fatal(err)
		}
		for key, value := range patch {
			if value == nil {
				delete(annotations, key)
			} else {
				if len(value.(string)) > recordValueLimit {
					t.Fatalf("%s exceeds the server limit", key)
				}
				annotations[key] = value
			}
		}
	}
	// The old single annotation could not be sent to this server.
	apply(map[string]any{deployedKey: string(body)})
	var got deployRecord
	if !readRecord(space, deployedKey, &got) || got.Source["path"] != rec.Source["path"] || got.PutBack != rec.PutBack {
		t.Fatal("chunked record lost data")
	}
	part := annotations[recordPart(deployedKey, 1)]
	delete(annotations, recordPart(deployedKey, 1))
	if readRecord(space, deployedKey, &got) {
		t.Fatal("incomplete record was accepted")
	}
	annotations[recordPart(deployedKey, 1)] = part
	apply(map[string]any{deployedKey: nil, backKey: `{"commit":"abc"}`})
	var back backRecord
	if len(annotations) != 2 || annotations["unrelated"] != "keep" || !readRecord(space, backKey, &back) || back.Commit != "abc" {
		t.Fatalf("return did not remove only the old record: %v", annotations)
	}
}

func TestDeliveryRecordRefusesToExceedSpaceCapacity(t *testing.T) {
	annotations := map[string]any{}
	for i := 0; i < recordEntryLimit-1; i++ {
		annotations[fmt.Sprint(i)] = "unrelated"
	}
	_, err := deliveryRecordPatch(map[string]any{"Annotations": annotations}, map[string]any{deployedKey: strings.Repeat("x", recordValueLimit+1)})
	if err == nil {
		t.Fatal("oversized annotation set accepted")
	}
}
