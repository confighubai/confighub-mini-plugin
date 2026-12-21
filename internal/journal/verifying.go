package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// A verdict on one record. pending is a record not signed yet that may still
// be: shown as "--", not as ok, and not as an alteration.
type verdict struct {
	where, what string
	ok, pending bool
}

// How long entries after the last signature can be a write or a turn still
// under way. The hook signs each entry as it writes it, so a minute is long;
// up to plugin 0.80.0 it signed at the end of each turn.
const (
	pendingSignature = time.Minute
	pendingOldTurn   = time.Hour
)

// notSignedBefore is the one unsigned record that is not a failure: it was
// made before there was anything to sign it with.
const notSignedBefore = "not signed: recorded before signing was turned on, or by an earlier version of the plugin"

// notSignedOff is a record not signed in a folder whose records were signed
// before it began. It is not a failure, since signing can be turned off; but
// it may also have been written in as a file.
const notSignedOff = "not signed, though records in this folder were signed before it began"

// folderList is a folder's list of signatures, read and checked.
type folderList struct {
	present bool
	lines   []signatureListLine
	digests map[string]bool
	broken  string // why the list is not as it was written, or ""
}

func readList(kept string) folderList {
	l := folderList{digests: map[string]bool{}}
	b, err := os.ReadFile(filepath.Join(kept, listFile))
	if err != nil {
		return l
	}
	l.present = true
	previous := ""
	n := 0
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		n++
		var ll signatureListLine
		if json.Unmarshal(line, &ll) != nil || ll.Session == "" {
			if l.broken == "" {
				l.broken = fmt.Sprintf("line %d is not a signature: the list was written to by something other than the hook", n)
			}
			continue
		}
		if ll.Previous != previous && l.broken == "" {
			l.broken = fmt.Sprintf("line %d does not follow the line before it: a line was taken out, put in or changed", n)
		}
		previous = "sha256:" + digest(line)
		l.digests[previous] = true
		l.lines = append(l.lines, ll)
	}
	return l
}

// The first time the list has, or the zero time.
func (l folderList) start() time.Time {
	if len(l.lines) == 0 {
		return time.Time{}
	}
	return l.lines[0].At
}

// verifyFolder checks every session's record kept for a folder on this
// machine, the folder's list of signatures, and every record in its repository.
func verifyFolder(project string, now time.Time) []verdict {
	var out []verdict
	canon := filepath.Join(Dir(), key(project))
	keptDirs := []string{canon}
	for _, d := range projectJournalDirs(project) {
		if d != canon {
			keptDirs = append(keptDirs, d)
		}
	}
	seenSessions := map[string]bool{}
	for _, kept := range keptDirs {
		out = append(out, verifyKeptDir(kept, project, kept == canon, now, seenSessions)...)
	}
	if root := gitRoot(project); root != "" {
		paths, _ := filepath.Glob(filepath.Join(root, RepoDir, "*"+RepoExt))
		for _, p := range paths {
			out = append(out, verifyRepoRecord(root, p))
		}
	}
	return out
}

func verifyKeptDir(kept, project string, checkOrigin bool, now time.Time, seenSessions map[string]bool) []verdict {
	var out []verdict
	if checkOrigin {
		if path := originPath(project); exists(path) || exists(path+repoSigExt) {
			out = append(out, verifyRepoRecord(kept, path))
		}
	} else if path := filepath.Join(kept, "origin.record"); exists(path) || exists(path+repoSigExt) {
		out = append(out, verifyRepoRecord(kept, path))
	}
	selected, _ := filepath.Glob(filepath.Join(kept, "source-*.record"))
	signatures, _ := filepath.Glob(filepath.Join(kept, "source-*.record"+repoSigExt))
	for _, signature := range signatures {
		path := strings.TrimSuffix(signature, repoSigExt)
		if !exists(path) {
			selected = append(selected, path)
		}
	}
	for _, path := range selected {
		out = append(out, verifyRepoRecord(kept, path))
	}
	list := readList(kept)
	if list.broken != "" {
		out = append(out, verdict{where: "the folder's list of signatures, " + listFile, what: list.broken})
	}
	listed := map[string]bool{}
	signed := map[string][]turnStatement{}
	at := map[string]int{}
	inList := 0
	for _, dir := range sessionsIn(kept) {
		id := filepath.Base(dir)
		if seenSessions[id] {
			continue
		}
		seenSessions[id] = true
		listed[dir] = true
		v, sts := verifySession(dir, list, now)
		signed[id] = sts
		for _, t := range sts {
			if t.List != "" {
				inList++
			}
		}
		at[id] = len(out)
		out = append(out, v)
	}
	gone := map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(kept, "*", signedFile))
	for _, f := range files {
		if dir := filepath.Dir(f); !listed[dir] && !seenSessions[filepath.Base(dir)] && len(signedLines(dir)) > 0 {
			gone[filepath.Base(dir)] = true
			out = append(out, verdict{where: "session " + short(filepath.Base(dir)),
				what: "its record is gone and its signatures are left: the record was emptied or taken away"})
		}
	}
	// A failure found from the list replaces a session's verdict, unless the
	// session already failed on its own.
	fail := func(id, what string) {
		if i, ok := at[id]; ok {
			if out[i].ok || out[i].pending || out[i].what == notSignedBefore || strings.HasPrefix(out[i].what, notSignedOff) {
				out[i] = verdict{where: out[i].where, what: what}
			}
			return
		}
		at[id] = len(out)
		out = append(out, verdict{where: "session " + short(id), what: what})
	}
	if !list.present && inList > 0 {
		out = append(out, verdict{where: "the folder's list of signatures, " + listFile,
			what: fmt.Sprintf("gone: removed or emptied, though %s in this folder %s it", words.Count(inList, "signature"), words.Agree(inList, "names", "name"))})
	}
	if list.present {
		for id, sts := range signed {
			for i, t := range sts {
				if t.List != "" && !list.digests[t.List] {
					fail(id, fmt.Sprintf("signature %d is not in the folder's list of signatures, %s: the list was cut back or rewritten, or the session was copied from another folder", i+1, listFile))
					break
				}
			}
		}
	}
	last := map[string]signatureListLine{}
	var order []string
	for _, ll := range list.lines {
		if _, seen := last[ll.Session]; !seen {
			order = append(order, ll.Session)
		}
		last[ll.Session] = ll
	}
	reported := map[string]bool{}
	for _, ll := range list.lines {
		sts, here := signed[ll.Session]
		if !here || gone[ll.Session] || reported[ll.Session] {
			continue
		}
		latest := last[ll.Session]
		switch {
		case len(sts) == 0:
			fail(ll.Session, fmt.Sprintf("its signatures are gone: the folder's list of signatures has %s of it, the last at %s, and %s has none",
				words.Count(latest.Signature, "signature"), latest.At.Local().Format("2 January 15:04"), signedFile))
			reported[ll.Session] = true
		case ll.Signature > len(sts):
			fail(ll.Session, fmt.Sprintf("cut back: the folder's list of signatures has %s of it, the last at %s, and its record has %d; the end of its record was taken out with its signatures",
				words.Count(latest.Signature, "signature"), latest.At.Local().Format("2 January 15:04"), len(sts)))
			reported[ll.Session] = true
		case sts[ll.Signature-1].Record.SHA256 != ll.SHA256:
			fail(ll.Session, fmt.Sprintf("signature %d is not the one the folder's list of signatures recorded at %s: the session's record was removed or cut back, and written again",
				ll.Signature, ll.At.Local().Format("2 January 15:04")))
			reported[ll.Session] = true
		}
	}
	for _, id := range order {
		ll := last[id]
		if _, here := signed[id]; here || gone[id] || seenSessions[id] {
			continue
		}
		if now.Sub(ll.At) > keptFor {
			continue // removed after 30 days, as the plugin does
		}
		fail(id, fmt.Sprintf("removed: the folder's list of signatures has %s of it, the last at %s, and its record is gone",
			words.Count(ll.Signature, "signature"), ll.At.Local().Format("2 January 15:04")))
	}
	return out
}

// describeEntry names one entry of a record, for a person.
func describeEntry(line []byte) string {
	var e Entry
	if json.Unmarshal(line, &e) != nil {
		return "a line that is not an entry"
	}
	clipped := func(s string) string {
		if len([]rune(s)) > 60 {
			return string([]rune(s)[:57]) + "..."
		}
		return s
	}
	switch e.What {
	case "prompt":
		return fmt.Sprintf("the request %q", clipped(e.Text))
	case "said":
		return fmt.Sprintf("the agent's answer %q", clipped(e.Text))
	case "change":
		var vs []string
		for _, v := range e.Values {
			if v.Hidden {
				vs = append(vs, v.Path)
			} else {
				vs = append(vs, fmt.Sprintf("%s %s to %s", v.Path, orNone(v.Old), orNone(v.New)))
			}
		}
		if len(vs) == 0 {
			return "a change to " + e.File
		}
		if len(vs) > 2 {
			vs = append(vs[:2], "...")
		}
		return fmt.Sprintf("a change to %s: %s", e.File, strings.Join(vs, ", "))
	case "command":
		if e.Command != nil {
			return fmt.Sprintf("the command %q", clipped(e.Command.Command))
		}
	}
	return "a " + e.What + " entry"
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// entryAt says where an entry is: its number in entries.jsonl, the turn it is
// in, and what it is.
func entryAt(data []byte, line int) string {
	lines := bytes.Split(data, []byte("\n"))
	if line >= len(lines) {
		return fmt.Sprintf("entry %d of entries.jsonl, past its end", line+1)
	}
	turn := 0
	for _, l := range lines[:line+1] {
		if bytes.Contains(l, []byte(`"what":"prompt"`)) {
			turn++
		}
	}
	where := "before the first request"
	if turn > 0 {
		where = fmt.Sprintf("turn %d", turn)
	}
	return fmt.Sprintf("entry %d of entries.jsonl, %s (%s)", line+1, where, describeEntry(lines[line]))
}

func verifySession(dir string, list folderList, now time.Time) (verdict, []turnStatement) {
	id := filepath.Base(dir)
	v := verdict{where: "session " + short(id)}
	path := filepath.Join(dir, "entries.jsonl")
	data, _ := os.ReadFile(path)
	lines := signedLines(dir)
	if len(lines) == 0 {
		v.what = notSignedBefore
		if es := readEntries(path); list.present && len(es) > 0 && !es[0].At.Before(list.start()) {
			v.what = notSignedOff + ": made with CUB_MINI_SIGN=0, or written in as a file"
		}
		return v, nil
	}
	previous, who, first := "", "", ""
	mine := machineKeyID()
	var gap *unsigned
	var sts []turnStatement
	for _, line := range lines {
		if m, marked := unsignedMark(line); marked {
			if gap == nil {
				gap = &m
			}
			continue
		}
		i := len(sts)
		st, err := openEnvelope(line)
		if err != nil {
			v.what = fmt.Sprintf("signature %d in %s: %v", i+1, signedFile, err)
			return v, sts
		}
		var t turnStatement
		if json.Unmarshal(st.Predicate, &t) != nil || st.PredicateType != turnPredicate {
			v.what = fmt.Sprintf("signature %d in %s is not of a turn of this record", i+1, signedFile)
			return v, sts
		}
		if t.Session != "" && t.Session != id {
			v.what = fmt.Sprintf("signature %d in %s was made for session %s, not this one: put in from another session", i+1, signedFile, short(t.Session))
			return v, sts
		}
		if t.Previous != previous {
			v.what = fmt.Sprintf("signature %d in %s does not follow the one signed before it: a signature was taken out, put in or changed", i+1, signedFile)
			return v, sts
		}
		if why := checkIdentity(t.Signer, t.At); why != "" {
			v.what = fmt.Sprintf("signature %d %s", i+1, why)
			return v, sts
		}
		signer := t.Signer.Identity
		if signer == "" {
			signer = t.Signer.KeyID
		}
		switch {
		case first == "":
			first = signer
			if t.Signer.Certificate == "" && mine != "" && t.Signer.KeyID != mine {
				v.what = fmt.Sprintf("signed with key %s, not this machine's key %s: the record was made, or signed again, somewhere else", shortKey(t.Signer.KeyID), shortKey(mine))
				return v, sts
			}
		case signer != first:
			before := "by " + first
			if strings.HasPrefix(first, "sha256:") {
				before = "with key " + shortKey(first)
			}
			v.what = fmt.Sprintf("turn %d (signature %d) was signed %s, not %s as the ones before it", turnOf(t, i), i+1, signedBy(t.Signer), before)
			return v, sts
		}
		if gap != nil && gap.Bytes <= t.Record.Bytes {
			gap = nil // signed again since, the gap included
		}
		sts = append(sts, t)
		previous, who = "sha256:"+digest(line), signedBy(t.Signer)
	}
	if len(sts) == 0 && gap != nil {
		v.what = fmt.Sprintf("not signed since %s: %s", gap.At.Local().Format("2 January 15:04"), gap.Unsigned)
		return v, sts
	}
	// What each signature covers, from the last time the plugin rewrote the
	// record to take credentials out: what came before was signed as it was,
	// and the rewrite was signed as the plugin's.
	from := 0
	for i, t := range sts {
		if t.Redacted != nil {
			if i == 0 || *t.Redacted != sts[i-1].Record {
				v.what = fmt.Sprintf("signature %d says the plugin took credentials out of a record that is not the one signed before it", i+1)
				return v, sts
			}
			from = i
		}
	}
	h := sha256.New()
	var fed int64
	for i := from; i < len(sts); i++ {
		t := sts[i]
		ok := t.Record.Bytes <= int64(len(data))
		if ok {
			sum := ""
			if t.Record.Bytes >= fed {
				h.Write(data[fed:t.Record.Bytes])
				fed = t.Record.Bytes
				sum = hex.EncodeToString(h.Sum(nil))
			} else {
				sum = digest(data[:t.Record.Bytes])
			}
			ok = sum == t.Record.SHA256
		}
		if !ok {
			var signedTo int64
			if i > from {
				signedTo = sts[i-1].Record.Bytes
			}
			v.what = fmt.Sprintf("changed after it was signed: the record no longer has what was signed at %s, signature %d; the first entry that may differ is %s",
				turnName(t, i), i+1, entryAt(data, lineAt(data, signedTo)))
			if int64(len(data)) < t.Record.Bytes && bytes.Equal(data, data[:min(len(data), int(signedTo))]) {
				v.what = fmt.Sprintf("changed after it was signed: entries.jsonl was cut short, and no longer has what was signed at %s, signature %d", turnName(t, i), i+1)
			}
			return v, sts
		}
	}
	lastSt := sts[len(sts)-1]
	covered := lastSt.Record.Bytes
	if len(lastSt.NotWritten) > 0 {
		var named []string
		n := 0
		for _, r := range lastSt.NotWritten {
			for l := r.From; l < r.To; l++ {
				if n < 3 {
					named = append(named, entryAt(data, l))
				}
				n++
			}
		}
		if n > 3 {
			named = append(named, fmt.Sprintf("and %d more", n-3))
		}
		v.what = fmt.Sprintf("%s written in between two signatures, not by the hook: %s", words.Count(n, "entry"), strings.Join(named, "; "))
		v.what = strings.Replace(v.what, "entrys", "entries", 1)
		return v, sts
	}
	if gap == nil {
		if what, pending, found := unsignedTail(data, covered, lastSt.List != "", path, now); found {
			v.what, v.pending = what, pending
			return v, sts
		}
	}
	v.ok = gap == nil
	asked := bytes.Count(data[:covered], []byte(`"what":"prompt"`))
	if asked > 0 {
		v.what = fmt.Sprintf("%s signed, unchanged since, %s", words.Count(asked, "turn"), who)
	} else {
		v.what = fmt.Sprintf("signed, unchanged since, %s", who)
	}
	if sts[from].Redacted != nil {
		v.what += fmt.Sprintf("; credentials taken out of it by the plugin at %s, and signed", sts[from].At.Local().Format("2 January 15:04"))
	}
	if gap != nil {
		v.what += fmt.Sprintf("; not signed since %s: %s", gap.At.Local().Format("2 January 15:04"), gap.Unsigned)
	}
	return v, sts
}

// turnOf is the turn a signature closed: the requests it covers, or for a
// record signed at the end of each turn, its number.
func turnOf(t turnStatement, i int) int {
	if t.List != "" || t.Asked > 0 {
		return t.Asked
	}
	return i + 1
}

func turnName(t turnStatement, i int) string {
	if n := turnOf(t, i); n > 0 {
		return fmt.Sprintf("turn %d", n)
	}
	return "the start of the session"
}

// unsignedTail says what the entries after the last signature are: none; a
// write, or for an older record a turn, still under way, for a short while; or
// entries never signed.
func unsignedTail(data []byte, covered int64, eachWrite bool, path string, now time.Time) (what string, pending, found bool) {
	if covered >= int64(len(data)) {
		return "", false, false
	}
	tail := data[covered:]
	var entries [][]byte
	newest := time.Time{}
	for _, l := range bytes.Split(tail, []byte("\n")) {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		entries = append(entries, l)
		var e Entry
		if json.Unmarshal(l, &e) == nil && e.At.After(newest) {
			newest = e.At
		}
	}
	if len(entries) == 0 {
		return "", false, false
	}
	n := len(entries)
	count := words.Count(n, "entry")
	count = strings.Replace(count, "entrys", "entries", 1)
	firstLine := lineAt(data, covered)
	limit := pendingSignature
	if !eachWrite {
		limit = pendingOldTurn
		if ended := endedUnsigned(tail); ended > 0 {
			return fmt.Sprintf("%s ended after the last signature and %s not signed: a signature was taken out, or the record written to after it; the first is %s",
				words.Count(ended, "turn"), words.Agree(ended, "was", "were"), entryAt(data, firstLine)), false, true
		}
	}
	// Under way only while both the file and its newest entry are that recent,
	// and neither is dated ahead of now.
	fresh := !newest.IsZero() && now.Sub(newest) <= limit && newest.Sub(now) < time.Minute
	if info, err := os.Stat(path); err != nil || now.Sub(info.ModTime()) > limit || info.ModTime().Sub(now) > time.Minute {
		fresh = false
	}
	if fresh {
		if eachWrite {
			return fmt.Sprintf("an unfinished write, not yet signed: %s from the last minute, the first %s. Each entry is signed as it is written; one still unsigned after a minute was written in", count, entryAt(data, firstLine)), true, true
		}
		return fmt.Sprintf("an unfinished turn, not yet signed: %s since its last signature, the first %s. Recorded by plugin 0.80.0 or earlier, which signed at the end of each turn; a turn still unsigned after an hour is reported as never signed", count, entryAt(data, firstLine)), true, true
	}
	why := "written in after the record was signed, or left by a hook stopped before it could sign"
	if !eachWrite {
		why = "written in after the record was signed, or a turn that never ended; a record made by plugin 0.80.0 or earlier cannot tell which"
	}
	return fmt.Sprintf("%s after the last signature %s never signed: the first is %s; %s", count, words.Agree(n, "was", "were"), entryAt(data, firstLine), why), false, true
}

// endedUnsigned counts the turns in an unsigned stretch of the record that came
// to an end: the main agent's answer, which up to plugin 0.80.0 was signed as
// soon as it was written, unless the plugin asked for reasons and the turn went on.
func endedUnsigned(tail []byte) int {
	n := 0
	for _, line := range bytes.Split(tail, []byte("\n")) {
		var e Entry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.What == "said" && e.Agent == "":
			n++
		case e.What == "asked" && n > 0:
			n--
		}
	}
	return n
}

// signedEntries are a session's entries as the plugin shows them: those its
// signatures cover. Entries after the last signature, or written in between two
// of them, are left out and named, so that nothing the plugin shows a person or
// an agent rests on an entry nobody signed. A record never signed, or signed
// no longer, is shown whole: --verify says what it is.
func signedEntries(dir string) (shown []Entry, left []string) {
	data, err := os.ReadFile(filepath.Join(dir, "entries.jsonl"))
	if err != nil {
		return nil, nil
	}
	cs := readChainState(dir)
	covered := int64(len(data))
	skip := map[int]bool{}
	if cs.last != nil && cs.markEnd == 0 && cs.last.Record.Bytes <= int64(len(data)) {
		covered = cs.last.Record.Bytes
		for _, r := range cs.last.NotWritten {
			for i := r.From; i < r.To; i++ {
				skip[i] = true
			}
		}
	}
	at := 0
	var offset int64
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		end := offset + int64(len(line))
		if len(bytes.TrimSpace(line)) > 0 {
			var e Entry
			parsed := json.Unmarshal(line, &e) == nil
			switch {
			case skip[at] || end > covered:
				left = append(left, describeEntry(line))
			case parsed:
				shown = append(shown, e)
			}
		}
		offset = end
		at++
	}
	return shown, left
}

// writeLeftOut says, before what the record shows, which entries it leaves
// out because no signature covers them.
func writeLeftOut(w io.Writer, project string, markdown bool) {
	kept := filepath.Join(Dir(), key(project))
	list := readList(kept)
	for _, dir := range sessionsIn(kept) {
		_, left := signedEntries(dir)
		if list.present && !exists(filepath.Join(dir, signedFile)) {
			if es := readEntries(filepath.Join(dir, "entries.jsonl")); len(es) > 0 && !es[0].At.Before(list.start()) {
				line := fmt.Sprintf("Not signed: session %s, though records in this folder were signed before it began: made with CUB_MINI_SIGN=0, or written in as a file. Run cub mini changes --verify.", short(filepath.Base(dir)))
				if markdown {
					line = "**" + line + "**"
				}
				fmt.Fprintln(w, line)
				fmt.Fprintln(w)
			}
		}
		if len(left) == 0 {
			continue
		}
		n := strings.Replace(words.Count(len(left), "entry"), "entrys", "entries", 1)
		named := left
		if len(named) > 3 {
			named = append(named[:3:3], fmt.Sprintf("and %d more", len(left)-3))
		}
		line := fmt.Sprintf("Not shown: %s of session %s that no signature covers, written after its last signature or in between two: %s. Run cub mini changes --verify.",
			n, short(filepath.Base(dir)), strings.Join(named, "; "))
		if markdown {
			line = "**" + line + "**"
		}
		fmt.Fprintln(w, line)
		fmt.Fprintln(w)
	}
}
