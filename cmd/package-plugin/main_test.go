package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWriteCubPluginArchiveLayout(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "confighub-plugin-linux-amd64.tar.gz")
	raw, err := writeCubPluginArchive(dst, "v0.99.78", []byte("#!/bin/sh\necho ok\n"))
	if err != nil {
		t.Fatalf("writeCubPluginArchive: %v", err)
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	files := map[string][]byte{}
	modes := map[string]int64{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next: %v", err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read %s: %v", hdr.Name, err)
		}
		files[hdr.Name] = body
		modes[hdr.Name] = hdr.Mode
	}

	manifest, ok := files["cub-plugin.yaml"]
	if !ok {
		t.Fatalf("archive missing cub-plugin.yaml; got %v", modes)
	}
	text := string(manifest)
	var parsed struct {
		Name     string `yaml:"name"`
		Version  string `yaml:"version"`
		Commands []struct {
			Name       string   `yaml:"name"`
			Summary    string   `yaml:"summary"`
			Entrypoint string   `yaml:"entrypoint"`
			Args       []string `yaml:"args"`
		} `yaml:"commands"`
	}
	if err := yaml.Unmarshal(manifest, &parsed); err != nil {
		t.Fatalf("cub-plugin.yaml failed strict YAML parse: %v\n%s", err, text)
	}
	if parsed.Version != "v0.99.78" || len(parsed.Commands) < 6 {
		t.Errorf("parsed manifest = %+v", parsed)
	}
	if !strings.Contains(text, "version: v0.99.78\n") {
		t.Errorf("manifest missing version:\n%s", text)
	}
	if !strings.Contains(text, "entrypoint: bin/confighub\n") {
		t.Errorf("manifest missing bin/confighub entrypoint:\n%s", text)
	}
	for _, noun := range []string{"mini", "env", "bundle", "agent", "repo", "local"} {
		if !strings.Contains(text, "  - name: "+noun+"\n") {
			t.Errorf("manifest missing command %q:\n%s", noun, text)
		}
	}
	if _, ok := files["bin/confighub"]; !ok {
		t.Fatalf("archive missing bin/confighub")
	}
	if modes["bin/confighub"]&0o111 == 0 {
		t.Errorf("bin/confighub mode %o is not executable", modes["bin/confighub"])
	}
}
