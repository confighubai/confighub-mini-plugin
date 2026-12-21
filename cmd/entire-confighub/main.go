// entire-confighub is the ConfigHub plugin's record, as a plugin for Entire's
// CLI: Entire runs it as "entire confighub ...". Entire keeps each agent
// session with the commit it made; the record keeps why each configuration
// value is what it is. Both name the same Claude Code session, so why also
// says which of Entire's checkpoints holds that session.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const usage = `entire confighub: why each configuration value is what it is, from the
record the ConfigHub plugin keeps of what agents change.

  entire confighub why VALUE      every recorded change to a value, and why, such as
                                  replicas; with the Entire checkpoint of each session
  entire confighub changes        what an agent changed in its latest session (--all for
                                  every session)
  entire confighub review         each configuration value this branch changes, and why

The record is kept by the ConfigHub plugin for Claude Code and Codex:
` + journal.PluginURL + `
`

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(usage)
		return
	}
	var err error
	switch args[0] {
	case "why":
		if len(args) < 2 {
			err = fmt.Errorf("name the value: entire confighub why replicas")
			break
		}
		var out bytes.Buffer
		err = journal.Changes(append([]string{"--why"}, args[1:]...), &out)
		os.Stdout.Write(out.Bytes())
		if err == nil {
			checkpoints(out.String(), os.Stdout)
		}
	case "changes":
		err = journal.Changes(args[1:], os.Stdout)
	case "review":
		err = journal.Review(args[1:], os.Stdout)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "entire confighub:", err)
		os.Exit(1)
	}
}

var (
	sessionWord = regexp.MustCompile(`\bsession ([0-9a-f]{8})\b`)
	trailer     = regexp.MustCompile(`(?m)^Entire-Checkpoint:\s*(\S+)`)
)

// checkpoints says, for each session the answer names, which Entire
// checkpoint holds it: the checkpoint of the commit that brought the session's
// record into the repository.
func checkpoints(answer string, w io.Writer) {
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return
	}
	dir := strings.TrimSpace(string(root))
	records, _ := filepath.Glob(filepath.Join(dir, journal.RepoDir, "*"+journal.RepoExt))
	found := map[string]string{}
	for _, m := range sessionWord.FindAllStringSubmatch(answer, -1) {
		short := m[1]
		if _, done := found[short]; done {
			continue
		}
		found[short] = ""
		for _, r := range records {
			if !strings.HasPrefix(filepath.Base(r), short) {
				continue
			}
			rel, _ := filepath.Rel(dir, r)
			msgs, err := exec.Command("git", "-C", dir, "log", "--format=%B%x00", "--", rel).Output()
			if err != nil {
				continue
			}
			for _, msg := range strings.Split(string(msgs), "\x00") {
				// The newest commit that carried the record names the checkpoint.
				if t := trailer.FindStringSubmatch(msg); t != nil && found[short] == "" {
					found[short] = t[1]
				}
			}
		}
	}
	var shorts []string
	for s, c := range found {
		if c != "" {
			shorts = append(shorts, s)
		}
	}
	if len(shorts) == 0 {
		return
	}
	sort.Strings(shorts)
	fmt.Fprintln(w, "\nEach session, in Entire:")
	for _, s := range shorts {
		fmt.Fprintf(w, "  session %s   entire checkpoint explain %s\n", s, found[s])
	}
}
