package promote

import (
	"strings"
	"testing"
)

func TestWithoutMarkerLeavesOutTheHubsOwnMarker(t *testing.T) {
	cases := []struct{ ext, in, want string }{
		{".env", "MODEL=small\nTIMEOUT_SECONDS=30\nconfigHub.configName=api\n", "MODEL=small\nTIMEOUT_SECONDS=30\n"},
		{".properties", "a=1\nconfigHub.configName=app\nb=2\n", "a=1\nb=2\n"},
		{".toml", "[configHub]\n  configName = \"config\"\n\n[server]\n  port = 8080\n", "[server]\n  port = 8080\n"},
		{".ini", "[server]\nport=1\n[configHub]\nconfigName=x\n", "[server]\nport=1\n"},
		{".yaml", "configHub:\n  configName: app\nmodel: small\n", "model: small\n"},
		{".json", "{\"configHub\": {\"configName\": \"app\"}, \"model\": \"small\"}\n", "{\n  \"model\": \"small\"\n}\n"},
		{".env", "MODEL=small\n", "MODEL=small\n"},
	}
	for _, c := range cases {
		if got := string(withoutMarker([]byte(c.in), c.ext)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.ext, got, c.want)
		}
	}
}

func TestDifferingNamesWhatAHandEditChanged(t *testing.T) {
	onDisk := []byte("MODEL=small\nTIMEOUT_SECONDS=5\nLOG_LEVEL=info\n")
	hub := []byte("MODEL=small\nTIMEOUT_SECONDS=30\nLOG_LEVEL=info\n")
	got := strings.Join(differing(onDisk, hub), "\n")
	want := "here:    TIMEOUT_SECONDS=5\nthe hub: TIMEOUT_SECONDS=30"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if d := differing(hub, hub); len(d) != 0 {
		t.Errorf("the same file differs: %v", d)
	}
}
