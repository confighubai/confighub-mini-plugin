package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path/filepath"
	"strings"
	"testing"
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
