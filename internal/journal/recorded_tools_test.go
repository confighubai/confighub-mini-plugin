package journal

import (
	"os"
	"strings"
	"testing"
)

// The page that lists what the recorder covers names every tool it reads
// commands of, and each verb it records as a change, so that the list people
// are given cannot fall behind the code.
func TestRecordedToolsPageNamesEveryTool(t *testing.T) {
	data, err := os.ReadFile("../../docs/reference/recorded-tools.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		for _, f := range strings.Split(cells[1], "`") {
			if f = strings.TrimSpace(f); f != "" && !strings.ContainsAny(f, ",( ") {
				rows[f] = line
			}
		}
	}
	for tool, verbs := range writes {
		row, ok := rows[tool]
		if !ok {
			t.Errorf("docs/reference/recorded-tools.md has no row for %s", tool)
			continue
		}
		for _, v := range verbs {
			words := strings.Fields(v)
			// A verb is named whole, or by its last word after the group it is
			// in, as unikraft's instance commands are.
			if !strings.Contains(row, "`"+v+"`") && !strings.Contains(row, "`"+words[len(words)-1]+"`") {
				t.Errorf("docs/reference/recorded-tools.md does not name %s %s", tool, v)
			}
		}
	}
}
