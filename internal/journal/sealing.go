package journal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

// Each entry is signed as the hook writes it, under a lock on the folder's
// record, so that the record never has an unsigned stretch the hook made: an
// entry after the last signature was written by something else, or is being
// written this moment. An entry that something else wrote is never signed as
// the hook's: the next signature names it as not written by the hook, and
// signs over it, so that taking it out again shows too.
//
// Each signature also has a line in the folder's list of signatures, beside
// the folder's sessions, and the signature names its line. A session removed,
// cut back to an earlier signature, or removed and made again, no longer has
// what the list says it had.

const listFile = "signatures.jsonl"

// signatureListLine is one signature of one session, in the folder's list.
type signatureListLine struct {
	Session   string    `json:"session"`
	Signature int       `json:"signature"`
	Bytes     int64     `json:"bytes"`
	SHA256    string    `json:"sha256"`
	At        time.Time `json:"at"`
	Previous  string    `json:"previous,omitempty"`
}

// lockFolder holds the folder's record for one write and its signature, so
// that two hooks at once, of one session or two, do not sign over each other.
// A lock not had in two seconds is given up on: the write goes ahead, and at
// worst --verify names an entry that was not signed.
func lockFolder(dir string) func() {
	if os.MkdirAll(dir, 0o700) != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	for start := time.Now(); ; {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }
		}
		if time.Since(start) > 2*time.Second {
			f.Close()
			return func() {}
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// tailLines are the last lines of a file, read from its end: at least the last
// whole line, and every line after the last that holds wanted, when one does.
func tailLines(path string, wanted []byte) [][]byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	for chunk := int64(8 << 10); ; chunk *= 4 {
		from := size - chunk
		if from < 0 {
			from = 0
		}
		buf := make([]byte, size-from)
		if _, err := f.ReadAt(buf, from); err != nil && err != io.EOF {
			return nil
		}
		parts := bytes.Split(buf, []byte("\n"))
		if from > 0 {
			parts = parts[1:] // the first may be part of a line
		}
		var out [][]byte
		for _, p := range parts {
			if len(bytes.TrimSpace(p)) > 0 {
				out = append(out, p)
			}
		}
		if from == 0 || wanted == nil && len(out) > 0 {
			return out
		}
		for _, l := range out {
			if bytes.Contains(l, wanted) {
				return out
			}
		}
	}
}

// chainState is where a session's signatures stand: the last signature, and
// what was written unsigned since, as the hook marks it.
type chainState struct {
	any      bool           // anything signed or marked unsigned
	last     *turnStatement // the last signature's statement
	lastLine []byte
	markEnd  int64 // the end of the last unsigned stretch the hook marked after it, or 0
}

func readChainState(dir string) chainState {
	lines := tailLines(filepath.Join(dir, signedFile), []byte(`"payloadType"`))
	cs := chainState{any: len(lines) > 0}
	for i := len(lines) - 1; i >= 0; i-- {
		if m, ok := unsignedMark(lines[i]); ok {
			if m.Bytes > cs.markEnd {
				cs.markEnd = m.Bytes
			}
			continue
		}
		if st, err := decodeEnvelope(lines[i]); err == nil {
			var t turnStatement
			if json.Unmarshal(st.Predicate, &t) == nil {
				cs.last, cs.lastLine = &t, lines[i]
			}
		}
		break
	}
	return cs
}

// decodeEnvelope reads an envelope's statement without checking its signature.
func decodeEnvelope(line []byte) (statement, error) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		return statement{}, fmt.Errorf("not an envelope")
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil || env.PayloadType != payloadType {
		return statement{}, fmt.Errorf("not an in-toto envelope")
	}
	var st statement
	if err := json.Unmarshal(payload, &st); err != nil || st.Type != statementType {
		return statement{}, fmt.Errorf("not an in-toto statement")
	}
	return st, nil
}

// lineAt is the number of whole lines before a byte offset.
func lineAt(data []byte, off int64) int {
	if off > int64(len(data)) {
		off = int64(len(data))
	}
	return bytes.Count(data[:off], []byte("\n"))
}

// write appends one entry to the session's record and signs it, at once.
func (s session) write(line []byte) error {
	unlock := lockFolder(filepath.Dir(s.dir))
	defer unlock()
	path := filepath.Join(s.dir, "entries.jsonl")
	before, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// A signature that cannot be made does not lose the entry: --verify then
	// names it as not signed.
	if err := s.signLocked(before, line, nil); err != nil {
		logError(err)
	}
	return nil
}

// signTurn signs whatever the record holds that is not signed yet. The hook
// signs each entry as it writes it, so this finds something only when another
// program wrote to the record: that is signed over as not written by the hook.
func (s session) signTurn() error {
	unlock := lockFolder(filepath.Dir(s.dir))
	defer unlock()
	data, err := os.ReadFile(filepath.Join(s.dir, "entries.jsonl"))
	if err != nil || len(data) == 0 {
		return nil
	}
	return s.signLocked(data, nil, nil)
}

// rewrite replaces the record with what fn makes of it, and signs that the
// plugin did so: credentials taken out after they were written. Without the
// signature, --verify would take the plugin's own change for an alteration.
func (s session) rewrite(fn func([]byte) []byte) error {
	unlock := lockFolder(filepath.Dir(s.dir))
	defer unlock()
	path := filepath.Join(s.dir, "entries.jsonl")
	old, err := os.ReadFile(path)
	if err != nil || len(old) == 0 {
		return nil
	}
	// Anything written by another program is named first, as it was.
	if err := s.signLocked(old, nil, nil); err != nil {
		logError(err)
	}
	now := fn(old)
	if bytes.Equal(now, old) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, now, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if !readChainState(s.dir).any {
		return nil
	}
	return s.signLocked(now, nil, &recordRef{Bytes: int64(len(old)), SHA256: digest(old)})
}

// signLocked signs the record: before, as it was found, then the entry just
// written. With redacted, the record was rewritten from that by the plugin.
// The caller holds the folder's lock.
func (s session) signLocked(before, entry []byte, redacted *recordRef) error {
	data := append(before[:len(before):len(before)], entry...)
	if len(data) == 0 {
		return nil
	}
	cs := readChainState(s.dir)
	var signedEnd int64
	var notWritten []lineRange
	previous, n := "", 0
	if cs.last != nil {
		signedEnd, notWritten, n = cs.last.Record.Bytes, cs.last.NotWritten, cs.last.Turn
		previous = "sha256:" + digest(cs.lastLine)
	}
	if redacted == nil {
		if signedEnd >= int64(len(data)) {
			return nil
		}
		if signedEnd > int64(len(before)) {
			// The record is shorter than what was signed: cut, by someone
			// else. Signing on top would hide it; --verify names it.
			return nil
		}
	}
	var id signingIdentity
	err := fmt.Errorf("signing was turned off, with CUB_MINI_SIGN=0")
	if signingOn() {
		id, err = currentIdentity()
	}
	if err != nil {
		if !cs.any && !signingOn() {
			// Never signed: the record shows as made with signing off.
			return nil
		}
		// Unsigned, and said so for each write, so that what the hook wrote
		// unsigned is told from what was written in after.
		mark, _ := json.Marshal(unsigned{Unsigned: err.Error(), At: time.Now().UTC(), Bytes: int64(len(data))})
		return appendSigned(s.dir, mark)
	}
	// What the hook did not write: entries after the last signature, or after
	// the hook's last unsigned write, and before this one. A record never
	// signed is taken as it is, as when signing was first turned on.
	from := signedEnd
	if cs.markEnd > from {
		from = cs.markEnd
	}
	if redacted == nil && cs.any && int64(len(before)) > from {
		notWritten = append(append([]lineRange(nil), notWritten...), lineRange{From: lineAt(data, from), To: lineAt(data, int64(len(before)))})
	}
	now := time.Now().UTC()
	t := turnStatement{Session: filepath.Base(s.dir), Folder: s.project, Turn: n + 1, At: now, Signer: id.signer,
		Record: recordRef{Bytes: int64(len(data)), SHA256: digest(data)}, Previous: previous,
		Asked: bytes.Count(data, []byte(`"what":"prompt"`)), NotWritten: notWritten, Redacted: redacted}
	if cs.last != nil {
		t.Model = cs.last.Model
	}
	files := map[string]bool{}
	asked := false
	if redacted == nil {
		skip := map[int]bool{}
		for _, r := range notWritten {
			for i := r.From; i < r.To; i++ {
				skip[i] = true
			}
		}
		at := lineAt(data, signedEnd)
		for i, line := range bytes.Split(data[signedEnd:], []byte("\n")) {
			var e Entry
			if skip[at+i] || json.Unmarshal(line, &e) != nil {
				continue
			}
			switch e.What {
			case "model":
				t.Model = e.Text
			case "prompt":
				asked = true
			case "change":
				files[e.File] = true
				for _, v := range e.Values {
					sv := signedValue{File: e.File, Path: v.Path, Hidden: v.Hidden, Reason: v.Reason}
					if !v.Hidden {
						sv.Old, sv.New = v.Old, v.New
					}
					t.Values = append(t.Values, sv)
				}
			case "command":
				if e.Command != nil {
					t.Commands = append(t.Commands, e.Command.Command)
				}
			}
		}
	}
	if asked && id.signer.Identity != "" {
		CountFlow("U1")
	}
	subjects := []subject{{Name: "agent-changes/" + t.Session + "/entries.jsonl", Digest: map[string]string{"sha256": t.Record.SHA256}}}
	var names []string
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		p := f
		if !filepath.IsAbs(p) {
			p = filepath.Join(s.project, p)
		}
		if b, err := os.ReadFile(p); err == nil && len(b) <= maxFile {
			subjects = append(subjects, subject{Name: filepath.ToSlash(f), Digest: map[string]string{"sha256": digest(b)}})
		}
	}
	listPath := filepath.Join(filepath.Dir(s.dir), listFile)
	ll := signatureListLine{Session: t.Session, Signature: t.Turn, Bytes: t.Record.Bytes, SHA256: t.Record.SHA256, At: now}
	if last := tailLines(listPath, nil); len(last) > 0 {
		ll.Previous = "sha256:" + digest(last[len(last)-1])
	}
	lb, err := json.Marshal(ll)
	if err != nil {
		return err
	}
	t.List = "sha256:" + digest(lb)
	env, err := sign(id, subjects, turnPredicate, t)
	if err != nil {
		return err
	}
	if err := appendSigned(s.dir, env); err != nil {
		return err
	}
	return appendLine(listPath, lb)
}

func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}
