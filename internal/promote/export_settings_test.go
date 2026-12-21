package promote

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// Leaving a hub must produce files the original non-Kubernetes service can
// read, with no ConfigHub bookkeeping, while preserving Kubernetes YAML.
func TestExportUsesTheSettingsFormat(t *testing.T) {
	cub, _ := fake(t, "cub", map[string]string{"unit blame": "[]"})
	for _, tc := range []struct{ toolchain, input, extension, want string }{
		{"AppConfig/Env", "PORT=3001\nconfigHub.configName=app\n", ".env", "PORT=3001\n"},
		{"AppConfig/TOML", "port = 3001\n[configHub]\nconfigName = 'app'\n", ".toml", "port = 3001\n"},
		{"AppConfig/INI", "[app]\nport=3001\n[configHub]\nconfigName=app\n", ".ini", "[app]\nport=3001\n"},
		{"AppConfig/Properties", "port=3001\nconfigHub.configName=app\n", ".properties", "port=3001\n"},
		{"AppConfig/JSON", "{\"port\":3001,\"configHub\":{\"configName\":\"app\"}}", ".json", "{\n  \"port\": 3001\n}\n"},
		{"AppConfig/YAML", "port: 3001\nconfigHub:\n  configName: app\n", ".yaml", "port: 3001\n"},
		{"Kubernetes/YAML", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: app}\n", ".yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: app}\n"},
	} {
		t.Run(tc.toolchain, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "export")
			bundle := copyBundle{Spaces: []copySpace{{Slug: "notes-live", Units: []copyUnit{{Slug: "app", Toolchain: tc.toolchain, Data: []byte(tc.input)}}}}}
			if err := writeDir(&bytes.Buffer{}, cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "test"}, bundle, dir, "test", false); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "notes-live", "app"+tc.extension))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("export = %q, want %q", got, tc.want)
			}
		})
	}
}
