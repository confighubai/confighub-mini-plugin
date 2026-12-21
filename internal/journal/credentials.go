package journal

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A credential can reach the record in words: "rotate the password to
// Shop-New-Pass-2026" in the person's request, or the old value in what the
// agent says afterwards. When a change involves a credential, its old and new
// values are noted as salted fingerprints, never as values, and any word that
// matches one is taken out of everything the record keeps, then and later.

var word = regexp.MustCompile("[^\\s\"'`,;:=()\\[\\]{}<>]+")

// The fingerprints are kept for the repository, not the session, so that a
// later session does not keep a credential an earlier one changed.
func (s session) fingerprintPath() string {
	return filepath.Join(Dir(), key(s.project), "credential-fingerprints")
}

// fingerprints reads the session's salt and fingerprints, making the salt the
// first time.
func (s session) fingerprints() (string, map[string]bool) {
	known := map[string]bool{}
	f, err := os.Open(s.fingerprintPath())
	if err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		salt := ""
		for sc.Scan() {
			if salt == "" {
				salt = sc.Text()
				continue
			}
			known[sc.Text()] = true
		}
		if salt != "" {
			return salt, known
		}
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b), known
}

func fingerprint(salt, value string) string {
	h := sha256.Sum256([]byte(salt + "\x00" + value))
	return hex.EncodeToString(h[:])
}

// noteCredentials keeps fingerprints of the credential values in a file, as
// it was and as it is.
func (s session) noteCredentials(file string, versions ...[]byte) {
	if s.addFingerprints(file, versions...) {
		s.redactKept()
	}
}

// addFingerprints adds the credentials in these versions of a file, and says
// whether any was new.
func (s session) addFingerprints(file string, versions ...[]byte) bool {
	salt, known := s.fingerprints()
	added := false
	for _, data := range versions {
		values, ok := Flat(file, data)
		if !ok {
			continue
		}
		for k, v := range values {
			for _, c := range credentialsIn(k, v) {
				if fp := fingerprint(salt, c); !known[fp] {
					known[fp], added = true, true
				}
			}
		}
	}
	if !added {
		return false
	}
	lines := []string{salt}
	for fp := range known {
		lines = append(lines, fp)
	}
	if os.MkdirAll(filepath.Dir(s.fingerprintPath()), 0o700) == nil {
		_ = os.WriteFile(s.fingerprintPath(), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	}
	return true
}

// credentialsIn are the credentials a value is or holds: the whole value when
// its name marks it as one, and a password written into an address.
func credentialsIn(path, value string) []string {
	var out []string
	if Secret(path) && len(value) >= 4 {
		out = append(out, value)
	}
	for _, m := range inURL.FindAllStringSubmatch(value, -1) {
		if len(m[2]) >= 4 {
			out = append(out, m[2])
		}
	}
	return out
}

// noteRepoCredentials fingerprints the credentials already in the
// repository's configuration files, at the start of a session, so that one
// the agent or the person quotes is taken out though no change touches it.
func (s session) noteRepoCredentials() {
	root, err := os.OpenRoot(gitRoot(s.project))
	if err != nil {
		return
	}
	defer root.Close()
	for path, st := range configFiles(root) {
		if st.Size > maxFile {
			continue
		}
		data, err := root.ReadFile(path)
		if err != nil || len(data) > maxFile {
			continue
		}
		s.addFingerprints(path, data)
	}
}

// clean takes credentials out of text before it is kept: those in the files
// the session changed, those written as a name and a value, tokens known by
// their form, and any word matching a credential's fingerprint.
func (s session) clean(text string) string {
	text = scrub(text, s.files())
	salt, known := s.fingerprints()
	if len(known) == 0 {
		return text
	}
	return word.ReplaceAllStringFunc(text, func(w string) string {
		trimmed := strings.TrimRight(w, ".!?")
		if known[fingerprint(salt, trimmed)] {
			return credential + w[len(trimmed):]
		}
		return w
	})
}

// redactKept cleans what the record already keeps, such as the request that
// named the new password before the change was made.
func (s session) redactKept() {
	err := s.rewrite(func(old []byte) []byte {
		var b bytes.Buffer
		for _, line := range bytes.SplitAfter(old, []byte("\n")) {
			var e Entry
			if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &e) != nil {
				// Kept as it is, line for line, so that the signatures
				// still say which lines are which.
				b.Write(line)
				continue
			}
			e.Text = s.clean(e.Text)
			if e.Command != nil {
				c := *e.Command
				c.Command = s.clean(c.Command)
				e.Command = &c
			}
			for i := range e.Values {
				e.Values[i].Reason = s.clean(e.Values[i].Reason)
			}
			cleaned, _ := json.Marshal(e)
			if bytes.HasSuffix(line, []byte("\n")) {
				cleaned = append(cleaned, '\n')
			}
			b.Write(cleaned)
		}
		return b.Bytes()
	})
	if err != nil {
		logError(err)
	}
}

// masked is a file's values as they are kept between one look and the next:
// each credential replaced by a salted fingerprint of it, never the value, so
// that a changed credential still shows as changed.
func (s session) masked(m map[string]string) map[string]string {
	salt, _ := s.fingerprints()
	out := make(map[string]string, len(m))
	for k, v := range m {
		if Credential(k, v) {
			v = credential + " " + fingerprint(salt, v)[:16]
		}
		out[k] = v
	}
	return out
}

// relPath names a file from the project, with symlinks resolved when the two
// are named differently, as /var and /private/var are on macOS.
func relPath(project, path string) string {
	if r, err := filepath.Rel(project, path); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	p := canonicalPath(project)
	f := canonicalPath(path)
	if p != "" && f != "" {
		if r, err := filepath.Rel(p, f); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return path
}
