// Package the ConfigHub plugin on its own, as a plugin marketplace:
// the plugin, with its program (./cmd/confighub-plugin) built for each of macOS and
// Linux, on Intel and ARM. No ConfigHub server, no PostgreSQL, no cub.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/hub"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/notices"
)

var platforms = [][2]string{{"darwin", "arm64"}, {"darwin", "amd64"}, {"linux", "arm64"}, {"linux", "amd64"}}

func check(e error) {
	if e != nil {
		panic(e)
	}
}

func isGeneratedPluginArtifact(rel string) bool {
	rel = filepath.ToSlash(rel)
	if strings.HasSuffix(rel, ".go") {
		return true // embedding source belongs to the build, not the packaged plugin
	}
	switch rel {
	case "LICENSE", "THIRD_PARTY_LICENSES.txt", "bin/SHA256SUMS", "bin/" + journal.MiniVersionFile:
		return true
	}
	if strings.HasPrefix(rel, "bin/confighub-darwin-") || strings.HasPrefix(rel, "bin/confighub-linux-") {
		return true
	}
	return false
}

func main() {
	out := flag.String("output", "", "new directory for the marketplace")
	version := flag.String("version", "", "version of the plugin")
	mini := flag.String("mini", "", "optional paired mini version tag recorded alongside the plugin")
	cubPluginDir := flag.String("cub-plugin-dir", "", "optional output directory for cub plugin install .tar.gz release archives")
	flag.Parse()
	if *out == "" || *version == "" {
		panic("--output and --version are required")
	}
	if _, err := os.Stat(*out); !os.IsNotExist(err) {
		panic("output exists")
	}
	pluginSrc := filepath.Join("plugins", "confighub")
	plugin := filepath.Join(*out, "plugins", "confighub")
	check(filepath.WalkDir(pluginSrc, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := must(filepath.Rel(pluginSrc, p))
		if isGeneratedPluginArtifact(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		dst := filepath.Join(plugin, rel)
		check(os.MkdirAll(filepath.Dir(dst), 0o755))
		return os.WriteFile(dst, must(os.ReadFile(p)), info.Mode().Perm())
	}))
	// The GitHub Action, beside the plugin it runs: uses: OWNER/REPO/review.
	check(filepath.WalkDir("review", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		dst := filepath.Join(*out, "review", filepath.Base(p))
		check(os.MkdirAll(filepath.Dir(dst), 0o755))
		return os.WriteFile(dst, must(os.ReadFile(p)), 0o644)
	}))
	// The plugin's manifests, Claude Code's and the portable one Codex reads,
	// get the version; the marketplaces list the plugin.
	var m map[string]any
	for _, manifest := range []string{filepath.Join(plugin, ".claude-plugin", "plugin.json"), filepath.Join(plugin, "plugin.json")} {
		var x map[string]any
		check(json.Unmarshal(must(os.ReadFile(manifest)), &x))
		x["version"] = *version
		check(os.WriteFile(manifest, append(must(json.MarshalIndent(x, "", "  ")), '\n'), 0o644))
		if m == nil {
			m = x
		}
	}
	market := map[string]any{
		"name":        "confighub",
		"owner":       map[string]string{"name": "ConfigHub"},
		"description": "ConfigHub (`cub`) for Claude Code, Codex & Antigravity: ship faster with durable config that remembers every setting and why it changed, previews safely, approves production on your terms, and migrates across services keeping your config.",
		"plugins":     []map[string]any{{"name": "cub", "source": "./plugins/confighub", "description": m["description"], "version": *version}},
	}
	check(os.MkdirAll(filepath.Join(*out, ".claude-plugin"), 0o755))
	check(os.WriteFile(filepath.Join(*out, ".claude-plugin", "marketplace.json"), append(must(json.MarshalIndent(market, "", "  ")), '\n'), 0o644))
	codex := map[string]any{
		"name":      "confighub",
		"interface": map[string]string{"displayName": "ConfigHub (cub)"},
		"plugins": []map[string]any{{
			"name":     "cub",
			"source":   map[string]string{"source": "local", "path": "./plugins/confighub"},
			"policy":   map[string]string{"installation": "AVAILABLE", "authentication": "ON_INSTALL"},
			"category": "Productivity",
		}},
	}
	check(os.MkdirAll(filepath.Join(*out, ".agents", "plugins"), 0o755))
	check(os.WriteFile(filepath.Join(*out, ".agents", "plugins", "marketplace.json"), append(must(json.MarshalIndent(codex, "", "  ")), '\n'), 0o644))
	var sums strings.Builder
	var cubSums strings.Builder
	if *cubPluginDir != "" {
		check(os.MkdirAll(*cubPluginDir, 0o755))
	}
	for _, p := range platforms {
		bin := filepath.Join(plugin, "bin", "confighub-"+p[0]+"-"+p[1])
		// Our own packages are built without inlining: about a quarter of a
		// megabyte less of each compressed program, while a hook still takes
		// as long, its time going to starting the process and to the files it
		// reads. The Go runtime and libraries keep theirs.
		ldflags := "-s -w"
		vTag := *version
		if vTag != "" && !strings.HasPrefix(vTag, "v") {
			vTag = "v" + vTag
		}
		if vTag != "" {
			ldflags += " -X github.com/confighubai/confighub-mini-plugin/internal/hub.Version=" + vTag
		}
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-gcflags", "github.com/confighubai/confighub-mini-plugin/...=-l", "-ldflags", ldflags, "-o", bin, "./cmd/confighub-plugin")
		cmd.Env = append(os.Environ(), "GOOS="+p[0], "GOARCH="+p[1], "CGO_ENABLED=0")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		check(cmd.Run())
		if *cubPluginDir != "" {
			binData := must(os.ReadFile(bin))
			archiveName := fmt.Sprintf("confighub-plugin-%s-%s.tar.gz", p[0], p[1])
			archivePath := filepath.Join(*cubPluginDir, archiveName)
			tgz := must(writeCubPluginArchive(archivePath, vTag, binData))
			fmt.Fprintf(&cubSums, "%x  %s\n", sha256.Sum256(tgz), archiveName)
		}
		gz := compress(bin)
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(gz), filepath.Base(bin)+".gz")
		fmt.Printf("  %s/%s  %.1f MB\n", p[0], p[1], float64(len(gz))/(1<<20))
	}
	check(os.WriteFile(filepath.Join(plugin, "bin", "SHA256SUMS"), []byte(sums.String()), 0o644))
	if *cubPluginDir != "" {
		check(os.WriteFile(filepath.Join(*cubPluginDir, "SHA256SUMS.cub-plugin"), []byte(cubSums.String()), 0o644))
	}
	if *mini != "" {
		check(os.WriteFile(filepath.Join(plugin, "bin", journal.MiniVersionFile), []byte(*mini+"\n"), 0o644))
	}
	check(os.WriteFile(filepath.Join(plugin, "LICENSE"), must(os.ReadFile("LICENSE")), 0o644))
	var built []string
	for _, p := range platforms {
		built = append(built, p[0]+"/"+p[1])
	}
	n := must(notices.Write(filepath.Join(plugin, "THIRD_PARTY_LICENSES.txt"), "./cmd/confighub-plugin", "The ConfigHub plugin's program", built...))
	fmt.Printf("  notices for Go and %d module(s)\n", n)
	fmt.Printf("%s: the ConfigHub plugin %s, as a marketplace\n", *out, *version)
	if *mini != "" {
		fmt.Printf("  paired with confighub mini %s\n", *mini)
	}
}

func compress(bin string) []byte {
	data := must(os.ReadFile(bin))
	var out bytes.Buffer
	w := must(gzip.NewWriterLevel(&out, gzip.BestCompression))
	must(w.Write(data))
	check(w.Close())
	check(os.WriteFile(bin+".gz", out.Bytes(), 0o644))
	check(os.Remove(bin))
	return out.Bytes()
}

// writeCubPluginArchive builds a deterministic .tar.gz archive compatible with
// `cub plugin install confighubai/confighub-mini-plugin`, containing
// cub-plugin.yaml and executable bin/confighub.
func writeCubPluginArchive(dst, version string, binData []byte) ([]byte, error) {
	manifest := []byte(hub.RenderCubPluginManifest("bin/confighub", version))
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gw)
	entries := []struct {
		name string
		mode int64
		body []byte
	}{
		{name: "cub-plugin.yaml", mode: 0o644, body: manifest},
		{name: "bin/confighub", mode: 0o755, body: binData},
	}
	for _, e := range entries {
		hdr := &tar.Header{
			Name: e.name,
			Mode: e.mode,
			Size: int64(len(e.body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(e.body); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return nil, err
	}
	return data, nil
}

func must[T any](v T, e error) T { check(e); return v }
