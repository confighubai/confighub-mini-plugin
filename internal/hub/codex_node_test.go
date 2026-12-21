package hub

import "testing"

func TestHomebrewNodeRuntimeIsLimitedToSystemInstallations(t *testing.T) {
	for path, want := range map[string]string{
		"/opt/homebrew/Cellar/node/25.9.0/bin/node":    "/opt/homebrew",
		"/usr/local/Cellar/node@22/22.1.0/bin/node":    "/usr/local",
		"/Users/a/.nvm/versions/node/bin/node":         "",
		"/opt/homebrew/Cellar-lookalike/bin/node":      "",
		"/opt/homebrew-somewhere/Cellar/node/bin/node": "",
	} {
		if got := homebrewNodePrefix(path); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}
