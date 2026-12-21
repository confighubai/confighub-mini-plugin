package promote

import "io"

// The parts of cub mini that only the confighub mini package's program carries.
// That program sets them. The plugin's program leaves them unset, so that it
// links no registry client and no HTML templates, and hands the commands that
// use them to the package.
var (
	// OCI publishes a hub's work at an OCI reference and reads it back, for
	// copy --to-oci and --from-oci.
	OCI interface {
		Push(path, ref string) (digest string, err error)
		Pull(ref, path string) (digest string, err error)
		Source(ref string) string
	}
	// Page renders the review page of promote ui.
	Page func(w io.Writer, state map[string]any) error
)

// NoOCI says where copy --to-oci and --from-oci run when this program cannot.
const NoOCI = "copying to or from an OCI reference is done by cub mini, in the confighub mini package, which this program is not; run \"confighub mini get\" to install it"
