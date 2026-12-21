package journal

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// spiffeFiles writes a trust bundle, and an X.509 SVID for id issued under it,
// as spiffe-helper would, valid from notBefore to notAfter.
func spiffeFiles(t *testing.T, dir, id string, notBefore, notAfter time.Time) (cert, key, bundle string) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: notBefore.Add(-time.Hour), NotAfter: notAfter.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, _ := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	caCert, _ := x509.ParseCertificate(caDER)
	u, _ := url.Parse(id)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: notBefore, NotAfter: notAfter, URIs: []*url.URL{u},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	leafDER, _ := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(leafKey)
	cert, key, bundle = filepath.Join(dir, "svid.pem"), filepath.Join(dir, "svid_key.pem"), filepath.Join(dir, "bundle.pem")
	_ = os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0o600)
	_ = os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600)
	_ = os.WriteFile(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600)
	return
}

// An agent with a SPIFFE identity signs its record with it: verify names the
// identity and checks it against the trust bundle. Once the identity expires,
// the agent's next turn is not signed, and verify says so and why, rather than
// the machine's own key signing in its place.
func TestRecordSignedWithAWorkloadIdentity(t *testing.T) {
	cfg, proj, ids := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_MINI_SIGN", "")
	const id = "spiffe://example.org/ns/agents/sa/nightly-tuner"
	cert, key, bundle := spiffeFiles(t, ids, id, time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	t.Setenv("CUB_MINI_SIGNING_CERT", cert)
	t.Setenv("CUB_MINI_SIGNING_KEY", key)
	t.Setenv("CUB_MINI_TRUST_BUNDLE", bundle)
	s := session{dir: filepath.Join(Dir(), key0test(proj), "nightly"), project: proj}
	add := func(text string) {
		if err := s.add(Entry{At: time.Now(), What: "prompt", Text: text}); err != nil {
			t.Fatal(err)
		}
		if err := s.signTurn(); err != nil {
			t.Fatal(err)
		}
	}
	verify := func() (string, bool) {
		var out bytes.Buffer
		ok := Verify(proj, &out)
		return out.String(), ok
	}
	add("tune the cache for the H100 nodes")
	if got, ok := verify(); !ok || !strings.Contains(got, "1 turn signed, unchanged since, by "+id) {
		t.Fatalf("signed with the identity:\n%s", got)
	}
	if _, err := os.Stat(keyPath()); err == nil {
		t.Errorf("the machine's own key was made, with a workload identity given")
	}

	// A bundle that did not issue it: the identity does not hold.
	_, _, other := spiffeFiles(t, t.TempDir(), id, time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	t.Setenv("CUB_MINI_TRUST_BUNDLE", other)
	if got, ok := verify(); ok || !strings.Contains(got, "an identity the trust bundle did not issue") {
		t.Errorf("checked against another trust bundle:\n%s", got)
	}
	t.Setenv("CUB_MINI_TRUST_BUNDLE", bundle)

	// The identity taken away: what spiffe-helper last wrote expires.
	expired, expiredKey, _ := spiffeFiles(t, t.TempDir(), id, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	t.Setenv("CUB_MINI_SIGNING_CERT", expired)
	t.Setenv("CUB_MINI_SIGNING_KEY", expiredKey)
	add("now scale the training pool down")
	got, ok := verify()
	if ok || !strings.Contains(got, "1 turn signed, unchanged since, by "+id+"; not signed since") || !strings.Contains(got, "the workload identity expired at") {
		t.Errorf("after the identity expired:\n%s", got)
	}
	if _, err := os.Stat(keyPath()); err == nil {
		t.Errorf("the machine's own key signed in place of the expired identity")
	}
}

// A session that began after the identity was taken away has no signed turn
// at all, and fails the check rather than passing as an old, unsigned record.
func TestSessionStartedWithoutItsIdentity(t *testing.T) {
	cfg, proj, ids := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_MINI_SIGN", "")
	cert, key, bundle := spiffeFiles(t, ids, "spiffe://example.org/ns/agents/sa/nightly-tuner", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	t.Setenv("CUB_MINI_SIGNING_CERT", cert)
	t.Setenv("CUB_MINI_SIGNING_KEY", key)
	t.Setenv("CUB_MINI_TRUST_BUNDLE", bundle)
	s := session{dir: filepath.Join(Dir(), key0test(proj), "night-2"), project: proj}
	if err := s.add(Entry{At: time.Now(), What: "prompt", Text: "raise the batch workers from 6 to 8"}); err != nil {
		t.Fatal(err)
	}
	if err := s.signTurn(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ok := Verify(proj, &out)
	if ok || !strings.Contains(out.String(), "NOT  session") || !strings.Contains(out.String(), "the workload identity expired at") {
		t.Errorf("a session with no signed turn passed:\n%s", out.String())
	}
}

func key0test(project string) string { return key(project) }
