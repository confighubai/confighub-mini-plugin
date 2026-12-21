package delivery

import (
	"errors"
	"strings"
)

// HostError is a delivery that stopped at the host. Err says why, and never
// holds a setting's value; State says what the host holds now, so that a
// person who reads it knows whether anything there changed.
type HostError struct {
	Err   error
	State string
}

func (e *HostError) Error() string { return e.Err.Error() }
func (e *HostError) Unwrap() error { return e.Err }

// HostState is what a failed delivery left on the host, or "" when the
// error came before the host was asked anything.
func HostState(err error) string {
	var h *HostError
	if errors.As(err, &h) {
		return h.State
	}
	return ""
}

// Drift is a comparison that found the host holding something other than
// what was approved: the names of the settings that differ, never their
// values.
type Drift struct {
	Host string
	Keys []string
	// Hidden is the settings the host will not show, which cannot be
	// compared.
	Hidden []string
	// Machines is, for a host that runs the app on several Machines, the
	// ones that differ.
	Machines []string
}

func (d *Drift) Error() string {
	said := d.Host + " settings differ from what was approved: " + strings.Join(append(append([]string(nil), d.Keys...), d.Hidden...), ", ")
	if len(d.Machines) > 0 {
		said += " (on " + strings.Join(d.Machines, ", ") + ")"
	}
	return said
}

// planted is a fault a test plants, to see that the check it disables is
// what refuses. It is empty outside tests.
var planted string

func plantedIs(fault string) bool { return planted == fault }

// Planted says whether a test in another package planted this fault.
func Planted(fault string) bool { return plantedIs(fault) }

// Plant sets a fault for a test in another package, and returns a function
// that takes it out again.
func Plant(fault string) func() {
	planted = fault
	return func() { planted = "" }
}
