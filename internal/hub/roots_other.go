//go:build !darwin

package hub

// Root certificates for a machine with none, as a slim Linux image often has,
// so the download works there. Used only when the system offers none. macOS
// always offers its own verifier, so its programs leave the bundle out.
import _ "golang.org/x/crypto/x509roots/fallback"
