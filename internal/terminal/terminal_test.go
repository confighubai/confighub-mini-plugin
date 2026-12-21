package terminal

import (
	"os"
	"testing"
)

// /dev/null is a character device but no terminal: a command an agent or a
// script runs with its input there has nobody to wait for. back-to-git took
// it for a person and waited minutes for a push, in a live run.
func TestNullIsNoTerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if Is(f) {
		t.Errorf("%s was taken for a terminal", os.DevNull)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if Is(r) {
		t.Errorf("a pipe was taken for a terminal")
	}
}
