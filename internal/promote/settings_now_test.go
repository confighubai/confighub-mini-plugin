package promote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// What a copy holds now is read only from a settings file of one key a
// line. A JSON file, a sectioned one and a nested YAML one are not read as
// holding no values, which would show each value the copy has as "(none)":
// the hub's own preview value is kept for them.
func TestSettingsNowReadsOnlyWhatItCanReadReliably(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte("#!/bin/sh\ncat "+data+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
	for text, unreadable := range map[string]bool{
		"PORT=3001\nLOG_LEVEL=info\n": false,
		"{\"port\": 3001}\n":          true,
		"[server]\nport = 3001\n":     true,
		"server:\n  port: 3001\n":     true,
		"port: 3001\nname: api\n":     false,
	} {
		if err := os.WriteFile(data, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		got := settingsNow(c, "api-live", "app")
		if unreadable && got != nil {
			t.Errorf("%q read as %v; it cannot be read one key a line", text, got)
		} else if !unreadable && len(got) == 0 {
			t.Errorf("%q read as nothing", text)
		}
	}
}
