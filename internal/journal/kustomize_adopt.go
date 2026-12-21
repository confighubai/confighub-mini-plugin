package journal

import (
	"path/filepath"
	"sort"
	"strings"
)

// KustomizeOverlay is one overlay of a Kustomize repository as adopt reads
// it: a kustomization no other builds on, the folders it builds on, and
// whether an Argo CD Application in the repository deploys it, which is how
// adopt tells production when the folder's name does not.
type KustomizeOverlay struct {
	Dir    string // relative to the repository
	Bases  []string
	ByArgo bool
}

// KustomizeOverlays reads a repository's kustomizations the way the
// inventory does, so that what adopts a repository and what describes it
// agree on which folder is an overlay and what deploys it.
func KustomizeOverlays(root string) []KustomizeOverlay {
	inv := readInventoryFiles(root)
	var out []KustomizeOverlay
	for _, o := range inv.overlays {
		byArgo := false
		for _, d := range inv.deployedBy[filepath.ToSlash(o)] {
			if strings.HasPrefix(d.what, "Argo CD Application") {
				byArgo = true
			}
		}
		bases := append([]string(nil), inv.bases[o]...)
		sort.Strings(bases)
		out = append(out, KustomizeOverlay{Dir: o, Bases: bases, ByArgo: byArgo})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out
}

// RenderKustomize renders one kustomization with kubectl or kustomize, and
// says why it could not: the tool missing, or what it printed.
func RenderKustomize(dir string) ([]byte, string) {
	renderer := kustomizeRenderer()
	if renderer == nil {
		return nil, "neither kubectl nor kustomize is on the PATH to render it"
	}
	return render(renderer, dir)
}
