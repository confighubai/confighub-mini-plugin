package promote

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// A starter that connected a Kustomize app sets its defaults as annotations
// on the base's and staging's resources in the hub. The repository does not
// render them, and is not meant to: ConfigHub mini keeps them in the hub
// only. So an upload compares what the hub holds with what the repository
// renders without them, where the repository renders no such annotation,
// and neither refuses them as taken out of the base nor names them as a
// difference.

// startersHubOnly is the annotation keys the starter that connected the
// app keeps in the hub only, by the starter the Component names; and, when
// the Component names one whose manifest cannot be found, its name.
func startersHubOnly(c cubclient.Client, component string) (keys map[string]bool, missing string) {
	name, _, ok := starter.Connected(c, component)
	if !ok {
		return nil, ""
	}
	for _, folder := range starterFolders() {
		manifests, err := starter.LoadDir(folder)
		if err != nil {
			continue
		}
		for _, m := range manifests {
			if m.Starter != name {
				continue
			}
			keys = map[string]bool{}
			for _, d := range m.Defaults {
				keys[d.Key] = true
			}
			return keys, ""
		}
	}
	return nil, name
}

// starterFolders is where starter manifests are: the folder the setting
// names, and the package's own, beside its bin folder.
func starterFolders() []string {
	var out []string
	if f := os.Getenv(startersSetting); f != "" {
		out = append(out, f)
	}
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Join(filepath.Dir(filepath.Dir(exe)), "starters"))
	}
	return out
}

// withoutHubOnly takes out of what a copy holds each of those annotations
// that the folder does not render on the same resource.
func withoutHubOnly(held, rendered []map[string]any, keys map[string]bool) []map[string]any {
	if len(keys) == 0 {
		return held
	}
	renders := map[objRef]map[string]any{}
	for _, d := range rendered {
		renders[refOf(d)] = d
	}
	for _, d := range held {
		meta, _ := d["metadata"].(map[string]any)
		annotations, _ := meta["annotations"].(map[string]any)
		if annotations == nil {
			continue
		}
		var renderedAnnotations map[string]any
		if r := renders[refOf(d)]; r != nil {
			rm, _ := r["metadata"].(map[string]any)
			renderedAnnotations, _ = rm["annotations"].(map[string]any)
		}
		for k := range annotations {
			if _, there := renderedAnnotations[k]; keys[k] && !there {
				delete(annotations, k)
			}
		}
		if len(annotations) == 0 {
			delete(meta, "annotations")
		}
	}
	return held
}

func hubOnlyLine(missing string) string {
	return "The starter " + missing + " connected this app, and its manifest is not in " + strings.Join(starterFolders(), " or ") + ", so the annotations it keeps in the hub are compared as if the repository had taken them out."
}
