package hub

import (
	"strings"

	"golang.org/x/sys/unix"
)

// processCommand is what a process was started as: its program and
// arguments, read from the kernel. Not by /bin/ps, which macOS's sandbox does
// not let run, as in an agent's sandbox-exec.
func processCommand(pid int) (string, bool) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 4 {
		return psCommand(pid)
	}
	// argc, then the executable's path, then NULs, then the arguments.
	return strings.Join(strings.FieldsFunc(string(b[4:]), func(r rune) bool { return r == 0 }), " "), true
}

// processRunning says the process exists and has not ended: one that has
// exited and not yet been reaped, a zombie, has ended.
func processRunning(pid int) bool {
	if err := unix.Kill(pid, 0); err != nil && err != unix.EPERM {
		return false
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return psRunning(pid)
	}
	const zombie = 5 // SZOMB
	return k.Proc.P_pid == int32(pid) && k.Proc.P_stat != zombie
}

// processes lists every process this user can see, by PID.
func processes() []int {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	var out []int
	for _, k := range all {
		out = append(out, int(k.Proc.P_pid))
	}
	return out
}
