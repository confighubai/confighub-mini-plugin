package journal

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The record is signed so that a change to it afterwards shows. Each entry is
// signed as the hook writes it, linked to the signature before: an in-toto
// Statement in a DSSE envelope, the format Sigstore and NVIDIA's AICR evidence
// use, signed with an Ed25519 key this machine makes the first time it is
// needed. Each signature also has a line in the folder's list of signatures,
// which shows a session removed, cut back or made again. Nothing is asked of
// the person. What it proves: the record has not been changed since each entry
// was written, by anyone without the key. With a hub, each signature's digest
// is also kept there as an attestation, which no one can change afterwards, so
// even the key's holder cannot quietly rewrite or backdate it. What it cannot
// prove: that the hook saw everything the agent did.

const (
	statementType   = "https://in-toto.io/Statement/v1"
	turnPredicate   = "https://confighub.com/agent-changes/turn/v1"
	recordPredicate = "https://confighub.com/agent-changes/record/v1"
	payloadType     = "application/vnd.in-toto+json"
	signedFile      = "attestations.jsonl"
	repoSigExt      = ".intoto.json"
)

type envelope struct {
	PayloadType string      `json:"payloadType"`
	Payload     string      `json:"payload"`
	Signatures  []signature `json:"signatures"`
}

type signature struct {
	KeyID string `json:"keyid"`
	Sig   string `json:"sig"`
}

type statement struct {
	Type          string          `json:"_type"`
	Subject       []subject       `json:"subject"`
	PredicateType string          `json:"predicateType"`
	Predicate     json.RawMessage `json:"predicate"`
}

type subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// signer names the key a statement was signed with, and carries its public
// half, so that it can be checked anywhere. Signed with a workload identity,
// such as a SPIFFE X.509 SVID, it also carries the identity's certificate and
// the SPIFFE ID it names.
type signer struct {
	KeyID       string `json:"keyid"`
	PublicKey   string `json:"publicKey"`             // Ed25519: the raw key; otherwise its PKIX DER
	Algorithm   string `json:"algorithm,omitempty"`   // "" for Ed25519, or "ecdsa-sha256"
	Certificate string `json:"certificate,omitempty"` // PEM, with a workload identity
	Identity    string `json:"identity,omitempty"`    // the certificate's SPIFFE ID
}

// A signing identity: who signs, and how. This machine's own key, or a
// workload identity that a tool such as SPIRE's spiffe-helper keeps current
// in two files, CUB_MINI_SIGNING_CERT and CUB_MINI_SIGNING_KEY. An expired
// workload identity is not replaced by the machine's key: the turn goes
// unsigned, and says why, so that taking an agent's identity away shows.
type signingIdentity struct {
	signer signer
	sign   func(msg []byte) ([]byte, error)
}

func currentIdentity() (signingIdentity, error) {
	certFile, keyFile := os.Getenv("CUB_MINI_SIGNING_CERT"), os.Getenv("CUB_MINI_SIGNING_KEY")
	if certFile != "" || keyFile != "" {
		return workloadIdentity(certFile, keyFile, time.Now())
	}
	key, err := signingKey()
	if err != nil {
		return signingIdentity{}, err
	}
	return signingIdentity{signerOf(key), func(m []byte) ([]byte, error) { return ed25519.Sign(key, m), nil }}, nil
}

func workloadIdentity(certFile, keyFile string, now time.Time) (signingIdentity, error) {
	cb, err := os.ReadFile(certFile)
	if err != nil {
		return signingIdentity{}, fmt.Errorf("the workload identity's certificate could not be read: %v", err)
	}
	kb, err := os.ReadFile(keyFile)
	if err != nil {
		return signingIdentity{}, fmt.Errorf("the workload identity's key could not be read: %v", err)
	}
	cblk, _ := pem.Decode(cb)
	if cblk == nil {
		return signingIdentity{}, fmt.Errorf("%s holds no certificate", certFile)
	}
	cert, err := x509.ParseCertificate(cblk.Bytes)
	if err != nil {
		return signingIdentity{}, err
	}
	if now.After(cert.NotAfter) {
		return signingIdentity{}, fmt.Errorf("the workload identity expired at %s", cert.NotAfter.UTC().Format(time.RFC3339))
	}
	if now.Before(cert.NotBefore) {
		return signingIdentity{}, fmt.Errorf("the workload identity is not valid until %s", cert.NotBefore.UTC().Format(time.RFC3339))
	}
	kblk, _ := pem.Decode(kb)
	if kblk == nil {
		return signingIdentity{}, fmt.Errorf("%s holds no key", keyFile)
	}
	var key any
	if key, err = x509.ParsePKCS8PrivateKey(kblk.Bytes); err != nil {
		if key, err = x509.ParseECPrivateKey(kblk.Bytes); err != nil {
			return signingIdentity{}, fmt.Errorf("%s holds no key this can sign with", keyFile)
		}
	}
	ek, ok := key.(*ecdsa.PrivateKey)
	if !ok || !ek.PublicKey.Equal(cert.PublicKey) {
		return signingIdentity{}, fmt.Errorf("%s is not the key of the certificate in %s", keyFile, certFile)
	}
	der, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return signingIdentity{}, err
	}
	id := ""
	if len(cert.URIs) > 0 {
		id = cert.URIs[0].String()
	}
	sg := signer{KeyID: "sha256:" + digest(der), PublicKey: base64.StdEncoding.EncodeToString(der), Algorithm: "ecdsa-sha256",
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})), Identity: id}
	return signingIdentity{sg, func(m []byte) ([]byte, error) {
		h := sha256.Sum256(m)
		return ecdsa.SignASN1(rand.Reader, ek, h[:])
	}}, nil
}

// A signature's statement: the record up to the entry just written, by length
// and digest; the statement before it; and what the entries since changed, for
// a reader. Turn is the signature's number in the session: up to plugin 0.80.0
// a session was signed at the end of each turn, and the number was the turn's.
type turnStatement struct {
	Session  string        `json:"session"`
	Folder   string        `json:"folder"`
	Model    string        `json:"model,omitempty"`
	Turn     int           `json:"turn"`
	At       time.Time     `json:"at"`
	Signer   signer        `json:"signer"`
	Record   recordRef     `json:"record"`
	Previous string        `json:"previous,omitempty"`
	Values   []signedValue `json:"values,omitempty"`
	Commands []string      `json:"commands,omitempty"`
	// Signed as each entry is written: the requests the record holds so far.
	Asked int `json:"asked,omitempty"`
	// The digest of this signature's line in the folder's list of signatures.
	List string `json:"list,omitempty"`
	// Entries found in the record that the hook did not write, between two of
	// its signatures, by line, from the first line of the record: every such
	// stretch so far. They are signed over, so that they cannot be taken out
	// unseen either, and never vouched for.
	NotWritten []lineRange `json:"notWritten,omitempty"`
	// The record as it was before the plugin took credentials out of it.
	Redacted *recordRef `json:"redacted,omitempty"`
}

// lineRange is a stretch of a record's lines, From included, To not.
type lineRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type recordRef struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type signedValue struct {
	File   string `json:"file"`
	Path   string `json:"path"`
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// The repository's record's statement: the file, and the local chain it was
// written from.
type repoStatement struct {
	Session string    `json:"session"`
	Signer  signer    `json:"signer"`
	At      time.Time `json:"at"`
	Turns   int       `json:"turns"`
	Head    string    `json:"head,omitempty"` // the digest of the session's latest turn statement
}

// verifyClock is the time --verify checks against; a test sets it.
var verifyClock = time.Now

func signingOn() bool { return os.Getenv("CUB_MINI_SIGN") != "0" }

func keyPath() string { return filepath.Join(Dir(), "signing", "ed25519.key") }

// signingKey is this machine's key, made the first time it is needed. Two
// hooks making it at once agree on one: the first to link it wins.
func signingKey() (ed25519.PrivateKey, error) {
	path := keyPath()
	if b, err := os.ReadFile(path); err == nil {
		return parseKey(b)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	tmp := path + "." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, path); err != nil && !os.IsExist(err) {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseKey(b)
}

func parseKey(b []byte) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a signing key", keyPath())
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func keyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return "sha256:" + hex.EncodeToString(h[:])
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// pae is DSSE's pre-authentication encoding: what is signed.
func pae(typ string, payload []byte) []byte {
	return []byte(fmt.Sprintf("DSSEv1 %d %s %d %s", len(typ), typ, len(payload), payload))
}

func sign(id signingIdentity, subjects []subject, predicateType string, predicate any) ([]byte, error) {
	p, err := json.Marshal(predicate)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(statement{Type: statementType, Subject: subjects, PredicateType: predicateType, Predicate: p})
	if err != nil {
		return nil, err
	}
	sig, err := id.sign(pae(payloadType, payload))
	if err != nil {
		return nil, err
	}
	env := envelope{PayloadType: payloadType, Payload: base64.StdEncoding.EncodeToString(payload),
		Signatures: []signature{{KeyID: id.signer.KeyID, Sig: base64.StdEncoding.EncodeToString(sig)}}}
	return json.Marshal(env)
}

func signerOf(key ed25519.PrivateKey) signer {
	pub := key.Public().(ed25519.PublicKey)
	return signer{KeyID: keyID(pub), PublicKey: base64.StdEncoding.EncodeToString(pub)}
}

func appendSigned(dir string, line []byte) error {
	f, err := os.OpenFile(filepath.Join(dir, signedFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// unsigned marks where the record went unsigned, and why: the signing
// identity had expired, or could not be read.
type unsigned struct {
	Unsigned string    `json:"unsigned"`
	At       time.Time `json:"at"`
	Bytes    int64     `json:"bytes"`
}

func unsignedMark(line []byte) (unsigned, bool) {
	var u unsigned
	if json.Unmarshal(line, &u) != nil || u.Unsigned == "" {
		return unsigned{}, false
	}
	return u, true
}

func signedLines(dir string) [][]byte {
	b, err := os.ReadFile(filepath.Join(dir, signedFile))
	if err != nil {
		return nil
	}
	var out [][]byte
	for _, l := range bytes.Split(b, []byte("\n")) {
		if len(bytes.TrimSpace(l)) > 0 {
			out = append(out, l)
		}
	}
	return out
}

// openEnvelope checks an envelope's signature against the public key its
// statement carries, and that the key is the one the signature names.
func openEnvelope(line []byte) (statement, error) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		return statement{}, fmt.Errorf("not an envelope")
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil || env.PayloadType != payloadType || len(env.Signatures) == 0 {
		return statement{}, fmt.Errorf("not an in-toto envelope")
	}
	var st statement
	if err := json.Unmarshal(payload, &st); err != nil || st.Type != statementType {
		return statement{}, fmt.Errorf("not an in-toto statement")
	}
	var who struct {
		Signer signer `json:"signer"`
	}
	_ = json.Unmarshal(st.Predicate, &who)
	sig, err := base64.StdEncoding.DecodeString(env.Signatures[0].Sig)
	if err != nil || env.Signatures[0].KeyID != who.Signer.KeyID {
		return statement{}, fmt.Errorf("its signature does not match what it says")
	}
	msg := pae(env.PayloadType, payload)
	switch who.Signer.Algorithm {
	case "":
		pub, err := base64.StdEncoding.DecodeString(who.Signer.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize || keyID(pub) != who.Signer.KeyID {
			return statement{}, fmt.Errorf("names no key it can be checked with")
		}
		if !ed25519.Verify(pub, msg, sig) {
			return statement{}, fmt.Errorf("its signature does not match what it says")
		}
	case "ecdsa-sha256":
		blk, _ := pem.Decode([]byte(who.Signer.Certificate))
		if blk == nil {
			return statement{}, fmt.Errorf("names no certificate it can be checked with")
		}
		cert, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return statement{}, fmt.Errorf("names no certificate it can be checked with")
		}
		der, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
		pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
		if err != nil || !ok || "sha256:"+digest(der) != who.Signer.KeyID {
			return statement{}, fmt.Errorf("names a key its certificate does not hold")
		}
		h := sha256.Sum256(msg)
		if !ecdsa.VerifyASN1(pub, h[:], sig) {
			return statement{}, fmt.Errorf("its signature does not match what it says")
		}
	default:
		return statement{}, fmt.Errorf("uses a signing method this cannot check: %s", who.Signer.Algorithm)
	}
	return st, nil
}

// LatestSigned is the session's latest signed turn: the digest of its
// envelope, the digest of the record it covers, and the key it was signed with.
func LatestSigned(project, session string) (statementDigest, recordDigest, keyName string, ok bool) {
	var lines [][]byte
	for _, l := range signedLines(filepath.Join(Dir(), key(project), session)) {
		if _, marked := unsignedMark(l); !marked {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return "", "", "", false
	}
	st, err := openEnvelope(lines[len(lines)-1])
	if err != nil {
		return "", "", "", false
	}
	var t turnStatement
	if json.Unmarshal(st.Predicate, &t) != nil {
		return "", "", "", false
	}
	return "sha256:" + digest(lines[len(lines)-1]), "sha256:" + t.Record.SHA256, t.Signer.KeyID, true
}

// signRepoRecord writes, beside the record in the repository, an envelope
// signing it: the file's digest, and the latest turn of the local chain.
func (s session) signRepoRecord(path string) (string, error) {
	if !signingOn() {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sig := path + repoSigExt
	if old, err := os.ReadFile(sig); err == nil {
		if st, err := openEnvelope(bytes.TrimSpace(old)); err == nil && len(st.Subject) == 1 && st.Subject[0].Digest["sha256"] == digest(b) {
			return sig, nil
		}
	}
	id, err := currentIdentity()
	if err != nil {
		return "", err
	}
	lines := signedLines(s.dir)
	r := repoStatement{Session: filepath.Base(s.dir), Signer: id.signer, At: time.Now().UTC(), Turns: len(lines)}
	if len(lines) > 0 {
		r.Head = "sha256:" + digest(lines[len(lines)-1])
	}
	root := gitRoot(s.project)
	name := filepath.ToSlash(filepath.Base(path))
	if rel, err := filepath.Rel(root, path); err == nil {
		name = filepath.ToSlash(rel)
	}
	env, err := sign(id, []subject{{Name: name, Digest: map[string]string{"sha256": digest(b)}}}, recordPredicate, r)
	if err != nil {
		return "", err
	}
	return sig, os.WriteFile(sig, append(env, '\n'), 0o644)
}

// machineKeyID is this machine's signing key, or "" when it has none yet.
// It is read, never made: checking a record does not make a key.
func machineKeyID() string {
	b, err := os.ReadFile(keyPath())
	if err != nil {
		return ""
	}
	key, err := parseKey(b)
	if err != nil {
		return ""
	}
	return keyID(key.Public().(ed25519.PublicKey))
}

func verifyRepoRecord(root, path string) verdict {
	rel, _ := filepath.Rel(root, path)
	v := verdict{where: filepath.ToSlash(rel)}
	b, err := os.ReadFile(path)
	if err != nil {
		v.what = "not read"
		return v
	}
	sig, err := os.ReadFile(path + repoSigExt)
	if err != nil {
		v.what = "not signed"
		return v
	}
	st, err := openEnvelope(bytes.TrimSpace(sig))
	if err != nil {
		v.what = "its signature " + err.Error()
		return v
	}
	if len(st.Subject) != 1 || st.Subject[0].Digest["sha256"] != digest(b) {
		v.what = "changed after it was signed"
		return v
	}
	var r repoStatement
	_ = json.Unmarshal(st.Predicate, &r)
	if why := checkIdentity(r.Signer, r.At); why != "" {
		v.what = why
		return v
	}
	v.ok = true
	v.what = "signed, unchanged since, " + signedBy(r.Signer)
	return v
}

func shortKey(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// Verify prints whether each record of a folder is signed and unchanged since,
// for cub mini changes --verify. A record not signed, or not signed yet, is
// marked "--" and does not fail the check; a record altered is marked NOT.
func Verify(project string, w io.Writer) bool {
	vs := verifyFolder(project, verifyClock())
	if len(vs) == 0 {
		fmt.Fprintf(w, "No record of an agent changing configuration in %s.\n", project)
		return true
	}
	all := true
	fmt.Fprintf(w, "The records of %s:\n", project)
	for _, v := range vs {
		mark := "ok  "
		if !v.ok {
			mark = "NOT "
			if v.pending || v.what == notSignedBefore || v.what == "not signed" || strings.HasPrefix(v.what, notSignedOff) {
				mark = "--  "
			} else {
				all = false
			}
		}
		fmt.Fprintf(w, "  %s %s: %s\n", mark, v.where, v.what)
	}
	return all
}

// repoRecordsLine is the review's one line on the records in the repository:
// how many are signed and unchanged, and which are not. "" when there are none.
func repoRecordsLine(root string, markdown bool) string {
	if root == "" {
		return ""
	}
	paths, _ := filepath.Glob(filepath.Join(root, RepoDir, "*"+RepoExt))
	if len(paths) == 0 {
		return ""
	}
	ok, unsigned := 0, 0
	var bad []string
	for _, p := range paths {
		v := verifyRepoRecord(root, p)
		switch {
		case v.ok:
			ok++
		case v.what == "not signed":
			unsigned++
		default:
			name := v.where
			if markdown {
				name = "`" + name + "`"
			}
			bad = append(bad, name+" "+v.what)
		}
	}
	parts := []string{fmt.Sprintf("%d signed and unchanged", ok)}
	if unsigned > 0 {
		parts = append(parts, fmt.Sprintf("%d not signed", unsigned))
	}
	line := "Records in the repository: " + strings.Join(parts, ", ")
	if len(bad) > 0 {
		line += "; " + strings.Join(bad, "; ")
	}
	if markdown && len(bad) > 0 {
		return "**" + line + ".**"
	}
	return line + "."
}

// PublicKeyPEM is this machine's public signing key as PEM, the form cosign
// and other tools take: cosign verify-blob-attestation --key it.
func PublicKeyPEM() ([]byte, error) {
	if f := os.Getenv("CUB_MINI_SIGNING_CERT"); f != "" {
		// A workload identity is checked by its certificate.
		return os.ReadFile(f)
	}
	key, err := signingKey()
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// signedBy names who signed: a workload identity by its SPIFFE ID, or a key.
func signedBy(s signer) string {
	if s.Identity != "" {
		return "by " + s.Identity
	}
	return "with key " + shortKey(s.KeyID)
}

// checkIdentity checks a workload identity's certificate against the trust
// bundle in CUB_MINI_TRUST_BUNDLE, such as SPIRE's, as it was when the turn
// was signed: that the certificate was issued under it, and valid then. With
// no bundle given there is nothing to check it against, and it is taken as
// the identity it names. It says why the identity does not hold, or "".
func checkIdentity(s signer, at time.Time) string {
	if s.Certificate == "" {
		return ""
	}
	bundleFile := os.Getenv("CUB_MINI_TRUST_BUNDLE")
	if bundleFile == "" {
		return ""
	}
	b, err := os.ReadFile(bundleFile)
	if err != nil {
		return "could not be checked: the trust bundle could not be read"
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(b) {
		return "could not be checked: the trust bundle holds no certificate"
	}
	blk, _ := pem.Decode([]byte(s.Certificate))
	if blk == nil {
		return "names no certificate"
	}
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return "names no certificate"
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return "was signed by an identity the trust bundle did not issue, or not valid when it signed: " + err.Error()
	}
	return ""
}
