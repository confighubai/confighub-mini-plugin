package promote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestOverrideGuardsRecognizedAlongsideLegacyProtected(t *testing.T) {
	if !isFieldProtected(true, nil) {
		t.Fatal("legacy Protected=true must be recognized")
	}
	if !isFieldProtected(false, map[string]string{"Override": "Upstream"}) {
		t.Fatal("Override=Upstream guard must be recognized")
	}
	if !isFieldProtected(false, map[string]string{"Override": "External"}) {
		t.Fatal("Override=External guard must be recognized")
	}
	if isFieldProtected(false, map[string]string{"Trigger": "policy"}) {
		t.Fatal("non-Override Trigger guard must not count as local override protection")
	}

	if !isBlameMapProtected(map[string]any{"Protected": true}) {
		t.Fatal("map Protected=true must be recognized")
	}
	if !isBlameMapProtected(map[string]any{"Guards": map[string]any{"Override": "Upstream"}}) {
		t.Fatal("map Guards.Override must be recognized")
	}
	if isBlameMapProtected(map[string]any{"Guards": map[string]any{"Link": "NeedsProvides"}}) {
		t.Fatal("map non-Override guard must not count as local override protection")
	}
}

func TestUnitProtectedEntriesReadsPathAnnotationsAndLegacySources(t *testing.T) {
	dir := t.TempDir()
	fakeCub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
case "$*" in
  *"api GET space/sp-1/unit/u-1/mutation_sources"*)
    echo '{"MutationSources":[{"Resource":{"ResourceType":"NoSchema","ResourceName":"app"},"PathMutationMap":{"LEGACY_KEY":{"Protected":true}}}]}'
    exit 0
    ;;
  *"unit mutation-sources app --space shop-live -o json"*)
    echo '[{"Resource":{"ResourceType":"apps/v1/Deployment","ResourceName":"default/web","ResourceNameWithoutScope":"web"},"PathMutationMap":{}}]'
    exit 0
    ;;
  *"unit get --space shop-live app -o json"*)
    echo '{"Unit":{"PathAnnotations":[{"Resource":{"ResourceType":"apps/v1/Deployment","ResourceName":"default/web","ResourceNameWithoutScope":"web"},"PathAnnotationMap":{"spec.replicas":{"Guard":{"Override":"Upstream"}},"spec.paused":{"Guard":{"Trigger":"check"}}}}]}}'
    exit 0
    ;;
esac
echo "unexpected: $*" >&2
exit 1
`
	if err := os.WriteFile(fakeCub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	client := cubclient.Client{Cub: fakeCub, Context: "fake"}

	unitWithAnnotations := map[string]any{
		"PathAnnotations": []any{
			map[string]any{
				"Resource": map[string]any{"ResourceType": "NoSchema", "ResourceName": "app"},
				"PathAnnotationMap": map[string]any{
					"GUARDED_KEY": map[string]any{"Guard": map[string]any{"Override": "Upstream"}},
				},
			},
		},
	}
	entries, _, err := unitProtectedEntries(client, "sp-1", "shop-staging", "u-1", "app", unitWithAnnotations)
	if err != nil {
		t.Fatalf("unitProtectedEntries(unitObj) failed: %v", err)
	}
	if len(entries) != 2 || entries[0].Path != "GUARDED_KEY" || entries[1].Path != "LEGACY_KEY" {
		t.Fatalf("expected GUARDED_KEY and LEGACY_KEY, got %+v", entries)
	}

	paths, err := unitProtectedPaths(client, "", "shop-live", "", "app", nil)
	if err != nil {
		t.Fatalf("unitProtectedPaths(nil) failed: %v", err)
	}
	if !paths["spec.replicas"] || paths["spec.paused"] {
		t.Fatalf("expected only spec.replicas from PathAnnotations Override guard, got %+v", paths)
	}
}
