package journal

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"strings"
)

// reviewUndo is what merging a change would undo: a value put back to what
// it was before a commit set it, or a value in a file that differs from what
// an agent set directly on the cluster, which deploying the file puts back.
type reviewUndo struct {
	file, path string
	git        *earlier     // the commit whose change goes
	cluster    *clusterUndo // the agent's change on the cluster that goes
	to         string
	// recordedIn is the commit that added the record of the agent's change,
	// whose subject says why when the record does not.
	recordedIn string
}

// clusterUndos are the values of the files a change reaches that differ from
// what an agent set on the cluster, from the records on this machine and in
// the repository. A value the change does not touch counts too: deploying
// the file puts it back all the same.
func clusterUndos(project string, files []reviewedFile, read func(string) ([]byte, bool), git func(...string) ([]byte, error)) []reviewUndo {
	var ids []string
	var sets [][]Entry
	for _, r := range append(records(project, false), clusterRecords(project)...) {
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	if len(ids) == 0 {
		return nil
	}
	var out []reviewUndo
	for _, f := range files {
		if f.removed || f.kind != "Kubernetes" {
			continue
		}
		b, ok := read(f.name)
		if !ok {
			continue
		}
		values, ok := Flat(f.name, b)
		if !ok {
			continue
		}
		for _, u := range undosOnCluster(values, ids, sets) {
			u := u
			ru := reviewUndo{file: f.name, path: u.path, cluster: &u, to: u.value}
			id, _, _ := strings.Cut(u.last.session, ",")
			if out, err := git("log", "-1", "--diff-filter=A", "--format=%h, %s", "--", RepoDir+"/"+id+"*"); err == nil {
				ru.recordedIn = strings.TrimSpace(string(out))
			}
			out = append(out, ru)
		}
	}
	return out
}

// gitUndos are the values a change puts back to what they were before the
// commit that set them.
func gitUndos(files []reviewedFile) []reviewUndo {
	var out []reviewUndo
	for _, f := range files {
		for _, v := range f.values {
			if v.was != nil && v.was.undone {
				out = append(out, reviewUndo{file: f.name, path: v.Path, git: v.was, to: v.New})
			}
		}
	}
	return out
}

func (u reviewUndo) text(markdown bool) string {
	code := func(s string) string {
		if markdown {
			return "`" + s + "`"
		}
		return s
	}
	if u.git != nil {
		return fmt.Sprintf("%s %s goes back to %s, undoing %s (%s, %s): %s", code(u.file), code(u.path), show(u.to), u.git.commit, u.git.author, u.git.date, u.git.reason)
	}
	c := u.cluster
	why := c.why
	if why == "" && !markdown && c.last.asked != "" {
		why = "asked: " + clipLine(wholeLine(c.last.asked), 200)
	}
	if why == "" && u.recordedIn != "" {
		why = "the commit with its record, " + u.recordedIn
	}
	if why == "" {
		why = "no reason recorded"
	}
	return fmt.Sprintf("%s has %s at %s; an agent set it to %s on the cluster with %s, %s. Deploying this puts it back. Why it was set: %s",
		code(u.file), code(u.path), show(u.to), show(c.set), code(c.last.command.Command), c.last.at.Local().Format("2 January 15:04"), why)
}

func writeUndos(w io.Writer, undos []reviewUndo, markdown bool) {
	if len(undos) == 0 {
		return
	}
	if markdown {
		fmt.Fprintf(w, "\n**This change undoes %s:**\n\n", words.Count(len(undos), "earlier change"))
		for _, u := range undos {
			fmt.Fprintf(w, "- %s\n", strings.ReplaceAll(u.text(true), "\n", " "))
		}
		if line := hubLine(true); line != "" {
			fmt.Fprintf(w, "\n%s\n", line)
		}
		return
	}
	fmt.Fprintf(w, "This change undoes %s:\n", words.Count(len(undos), "earlier change"))
	for _, u := range undos {
		fmt.Fprintf(w, "  %s\n", u.text(false))
	}
	if line := hubLine(false); line != "" {
		fmt.Fprintf(w, "  %s\n", line)
	}
	fmt.Fprintln(w)
}
