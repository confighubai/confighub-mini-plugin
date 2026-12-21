package hub

import (
	"os/signal"
	"syscall"
	"testing"
)

// A command's output going to `head` must not end the command with SIGPIPE
// part way through what it writes to the hub: adopt left production with no
// change order that way.
func TestACommandIgnoresABrokenOutputPipe(t *testing.T) {
	signal.Reset(syscall.SIGPIPE)
	if signal.Ignored(syscall.SIGPIPE) {
		t.Skip("SIGPIPE is inherited as ignored from the parent test runner")
	}
	if err := attempt(func() {}); err != nil {
		t.Fatal(err)
	}
	if !signal.Ignored(syscall.SIGPIPE) {
		t.Error("a command still dies when its output pipe closes")
	}
}
