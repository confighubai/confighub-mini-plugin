// Package share publishes a hub's work at an OCI reference and reads it back,
// for cub mini copy --to-oci and --from-oci. It is its own package so that only
// the confighub mini package's program carries a registry client; the plugin's
// program leaves it out and hands those copies to the package.
package share

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// A hub's work shared by a reference is the same file --to-file writes,
// published as one OCI artifact. Anyone who can read the reference can make a
// child of it, and a new tag is a later version of the same parent.
const (
	shareArtifactType = "application/vnd.confighub.confighub-mini.copy.v1"
	shareLayerType    = "application/vnd.confighub.confighub-mini.copy.v1.tar+gzip"
)

// OCI is the registry that cub mini copy publishes to and reads from.
type OCI struct{}

// Push publishes the copy file at path to ref. Sign-in to the registry is
// read from Docker's configuration, as docker and oras use it.
func (OCI) Push(path, ref string) (string, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return "", fmt.Errorf("%s is not an OCI reference: %w", ref, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	img, err := mutate.AppendLayers(empty.Image, static.NewLayer(data, shareLayerType))
	if err != nil {
		return "", err
	}
	img = mutate.MediaType(img, types.OCIManifestSchema1)
	img = mutate.ConfigMediaType(img, types.MediaType(shareArtifactType))
	img = mutate.Annotations(img, map[string]string{"org.opencontainers.image.title": "confighub-mini copy"}).(v1.Image)
	if err := remote.Write(r, img, remote.WithAuthFromKeychain(authn.DefaultKeychain)); err != nil {
		return "", fmt.Errorf("publishing to %s: %w", ref, err)
	}
	d, err := img.Digest()
	if err != nil {
		return "", err
	}
	return d.String(), nil
}

// Pull fetches what Push published at ref into a local file.
func (OCI) Pull(ref, path string) (string, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return "", fmt.Errorf("%s is not an OCI reference: %w", ref, err)
	}
	img, err := remote.Image(r, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", ref, err)
	}
	m, err := img.Manifest()
	if err != nil {
		return "", err
	}
	if string(m.Config.MediaType) != shareArtifactType || len(m.Layers) != 1 {
		return "", fmt.Errorf("%s is not a hub's work published with cub mini copy --to-oci", ref)
	}
	layers, err := img.Layers()
	if err != nil {
		return "", err
	}
	rc, err := layers[0].Compressed()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, rc); err != nil {
		return "", err
	}
	d, err := img.Digest()
	if err != nil {
		return "", err
	}
	return d.String(), nil
}

// Source names the parent a reference stands for: its repository, without
// the tag or digest, so that a new tag is a later version of the same parent.
func (OCI) Source(ref string) string {
	r, err := name.ParseReference(ref)
	if err != nil {
		return ref
	}
	return strings.TrimPrefix(r.Context().Name(), "index.docker.io/")
}
