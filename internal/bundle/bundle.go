// Package bundle implements `cub mini bundle`, a zero-external-dependency,
// offline-first CLI for building, validating, inspecting, and generating
// Kubernetes 1.36+ volumes[].image PodSpecs for immutable OCI config bundles.
package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	bundleConfigFile = ".confighub-bundle.yaml"
	validateTimeout  = 5 * time.Second

	mediaTypeOCIImageIndex    = "application/vnd.oci.image.index.v1+json"
	mediaTypeOCIImageManifest = "application/vnd.oci.image.manifest.v1+json"
	mediaTypeOCIImageConfig   = "application/vnd.oci.image.config.v1+json"
	mediaTypeOCILayerTarGzip  = "application/vnd.oci.image.layer.v1.tar+gzip"
)

// BundleConfig represents the optional .confighub-bundle.yaml metadata file.
type BundleConfig struct {
	App         string   `yaml:"app"`
	MountPath   string   `yaml:"mount_path"`
	Paths       []string `yaml:"paths"`
	ValidateCmd string   `yaml:"validate_cmd"`
}

type ociLayout struct {
	ImageLayoutVersion string `json:"imageLayoutVersion"`
}

type ociDescriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type ociIndex struct {
	SchemaVersion int             `json:"schemaVersion"`
	MediaType     string          `json:"mediaType"`
	Manifests     []ociDescriptor `json:"manifests"`
}

type ociManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	Config        ociDescriptor     `json:"config"`
	Layers        []ociDescriptor   `json:"layers"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

type ociImageConfig struct {
	Architecture string          `json:"architecture"`
	OS           string          `json:"os"`
	Config       ociContainerCfg `json:"config"`
	RootFS       ociRootFS       `json:"rootfs"`
}

type ociContainerCfg struct {
	Labels map[string]string `json:"Labels,omitempty"`
}

type ociRootFS struct {
	Type    string   `json:"type"`
	DiffIDs []string `json:"diff_ids"`
}

type secretRule struct {
	name string
	re   *regexp.Regexp
}

var secretRules = []secretRule{
	{name: "live secret key (sk_live_)", re: regexp.MustCompile(`sk_live_`)},
	{name: "live restricted key (rk_live_)", re: regexp.MustCompile(`rk_live_`)},
	{name: "live publishable key (pk_live_)", re: regexp.MustCompile(`pk_live_`)},
	{name: "live webhook secret (whsec_live_)", re: regexp.MustCompile(`whsec_live_`)},
	{name: "GitHub personal access token (ghp_)", re: regexp.MustCompile(`ghp_`)},
	{name: "AWS access key ID (AKIA...)", re: regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
	{name: "PEM private key", re: regexp.MustCompile(`-----BEGIN [^-]*PRIVATE KEY-----`)},
}

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

const bundleUsage = `cub mini bundle: build, validate, inspect, and mount immutable OCI config bundles (offline, zero external deps).

Subcommands:
  cub mini bundle init [--dir DIR] [--app NAME] [--force]
      Create a starter config bundle directory with <app>.yaml and .confighub-bundle.yaml.

  cub mini bundle validate [DIR] [--validate-cmd CMD]
      Fail-closed syntax check (JSON/YAML), secret scan, and optional validate_cmd hook.

  cub mini bundle build [DIR] --out OCI_DIR [--app NAME] [--tag TAG] [--mount PATH] [--validate-cmd CMD] [--ref OCI_REF]
      Validate and pack config files into a deterministic OCI Image Layout with a pinned Kubernetes 1.36+ snippet.

  cub mini bundle inspect OCI_DIR
      Verify every blob's SHA-256 digest and diff_id, list archived config files, and confirm integrity.

  cub mini bundle podspec --ref IMAGE_REF [--app NAME] [--mount PATH]
      Print a PSS-hardened Kubernetes 1.36+ Deployment YAML mounting IMAGE_REF via volumes[].image.
`

// Run dispatches `cub mini bundle` subcommands, writing output to os.Stdout.
func Run(args []string) error {
	return RunTo(args, os.Stdout)
}

// RunTo dispatches `cub mini bundle` subcommands, writing output to w.
func RunTo(args []string, w io.Writer) error {
	if w == nil {
		w = os.Stdout
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(w, bundleUsage)
		return err
	}
	switch args[0] {
	case "init":
		return runInit(args[1:], w)
	case "validate":
		return runValidate(args[1:], w)
	case "build":
		return runBuild(args[1:], w)
	case "inspect":
		return runInspect(args[1:], w)
	case "podspec":
		return runPodspec(args[1:], w)
	default:
		return fmt.Errorf("unknown bundle subcommand %q; run `cub mini bundle --help`", args[0])
	}
}

// parseInterspersedFlags parses flags that may appear before or after positional arguments.
func parseInterspersedFlags(fs *flag.FlagSet, args []string) error {
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			trimmed := strings.TrimLeft(arg, "-")
			name, _, hasEq := strings.Cut(trimmed, "=")
			flagArgs = append(flagArgs, arg)
			if !hasEq {
				if f := fs.Lookup(name); f != nil {
					isBool := false
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
						isBool = true
					}
					if !isBool && i+1 < len(args) {
						i++
						flagArgs = append(flagArgs, args[i])
					}
				}
			}
			continue
		}
		posArgs = append(posArgs, arg)
	}
	all := make([]string, 0, len(flagArgs)+len(posArgs)+1)
	all = append(all, flagArgs...)
	if len(posArgs) > 0 {
		all = append(all, "--")
		all = append(all, posArgs...)
	}
	return fs.Parse(all)
}

func runInit(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("bundle init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("dir", "./config-bundle", "target directory")
	app := fs.String("app", "app", "application name")
	mount := fs.String("mount", "", "container mount path (default /etc/<app>)")
	validateCmd := fs.String("validate-cmd", "", "optional validation command to write into .confighub-bundle.yaml")
	force := fs.Bool("force", false, "overwrite existing starter files")
	if err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err := fmt.Fprintln(w, "usage: cub mini bundle init [--dir DIR] [--app NAME] [--mount PATH] [--validate-cmd CMD] [--force]")
			return err
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("bundle init: unexpected argument %q", fs.Arg(1))
	}
	if fs.NArg() == 1 && *dir == "./config-bundle" {
		*dir = fs.Arg(0)
	}

	appName := strings.TrimSpace(*app)
	if appName == "" || strings.ContainsAny(appName, "/\\") || appName == "." || appName == ".." {
		return fmt.Errorf("bundle init: invalid --app name %q", *app)
	}

	appFile := filepath.Join(*dir, appName+".yaml")
	metaFile := filepath.Join(*dir, bundleConfigFile)

	if !*force {
		for _, p := range []string{appFile, metaFile} {
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("bundle init: %s already exists (pass --force to overwrite)", p)
			}
		}
	}

	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return fmt.Errorf("bundle init: create %s: %w", *dir, err)
	}

	starterApp := fmt.Sprintf(`# Starter configuration for %s (immutable OCI config bundle)
app:
  name: %s
  log_level: info
  port: 8080
features:
  immutable_config: true
`, appName, appName)

	mountPath := strings.TrimSpace(*mount)
	if mountPath == "" {
		mountPath = "/etc/" + appName
	}
	validateLine := "# validate_cmd: \"yq eval '.' \\\"$CONFIG_FILE\\\" >/dev/null\""
	if vc := strings.TrimSpace(*validateCmd); vc != "" {
		validateLine = fmt.Sprintf("validate_cmd: %q", vc)
	}
	starterMeta := fmt.Sprintf(`app: %s
mount_path: %s
paths:
  - %s.yaml
# Optional fail-closed validation hook executed by bundle validate/build and PostToolUse:
# Receives CONFIG_DIR and CONFIG_FILE in its environment.
%s
`, appName, mountPath, appName, validateLine)

	if err := os.WriteFile(appFile, []byte(starterApp), 0o644); err != nil {
		return fmt.Errorf("bundle init: write %s: %w", appFile, err)
	}
	if err := os.WriteFile(metaFile, []byte(starterMeta), 0o644); err != nil {
		return fmt.Errorf("bundle init: write %s: %w", metaFile, err)
	}

	fmt.Fprintf(w, "Initialized OCI config bundle in %s\n", *dir)
	fmt.Fprintf(w, "  wrote %s\n", appFile)
	fmt.Fprintf(w, "  wrote %s\n", metaFile)
	fmt.Fprintf(w, "\nNext:\n  cub mini bundle validate %s\n  cub mini bundle build %s --out ./%s-oci\n", *dir, *dir, appName)
	return nil
}

func runValidate(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("bundle validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	validateCmd := fs.String("validate-cmd", "", "external validation command run via sh -c")
	if err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err := fmt.Fprintln(w, "usage: cub mini bundle validate [DIR] [--validate-cmd CMD]")
			return err
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("bundle validate: unexpected argument %q", fs.Arg(1))
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}

	files, _, err := validateDir(dir, *validateCmd)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "✓ validated %d config file(s) in %s\n", len(files), dir)
	return nil
}

func loadBundleConfig(dir string) (BundleConfig, bool, error) {
	var cfg BundleConfig
	p := filepath.Join(dir, bundleConfigFile)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, false, nil
		}
		return cfg, false, fmt.Errorf("read %s: %w", bundleConfigFile, err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, true, fmt.Errorf("%s: invalid YAML: %w", bundleConfigFile, err)
	}
	return cfg, true, nil
}

func collectBundleFiles(absDir string) ([]string, error) {
	info, err := os.Stat(absDir)
	if err != nil {
		return nil, fmt.Errorf("bundle directory %s: %w", absDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("bundle path %s is not a directory", absDir)
	}

	var relPaths []string
	err = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == absDir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".DS_Store" || strings.HasPrefix(name, ".") {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(absDir, p)
		if err != nil {
			return err
		}
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(relPaths)
	return relPaths, nil
}

func validateDir(dir, overrideValidateCmd string) ([]string, BundleConfig, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, BundleConfig{}, err
	}
	cfg, _, err := loadBundleConfig(absDir)
	if err != nil {
		return nil, BundleConfig{}, err
	}
	relPaths, err := collectBundleFiles(absDir)
	if err != nil {
		return nil, cfg, err
	}

	for _, rel := range relPaths {
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, cfg, fmt.Errorf("read %s: %w", rel, err)
		}
		if err := scanSecrets(rel, data); err != nil {
			return nil, cfg, err
		}
		if err := validateSyntax(rel, data); err != nil {
			return nil, cfg, err
		}
	}

	cmdStr := strings.TrimSpace(overrideValidateCmd)
	if cmdStr == "" {
		cmdStr = strings.TrimSpace(cfg.ValidateCmd)
	}
	if cmdStr != "" {
		if err := runValidateCmd(absDir, relPaths, cmdStr); err != nil {
			return nil, cfg, err
		}
	}

	return relPaths, cfg, nil
}

func scanSecrets(rel string, data []byte) error {
	lines := strings.Split(string(data), "\n")
	for idx, line := range lines {
		for _, rule := range secretRules {
			if rule.re.MatchString(line) {
				return fmt.Errorf("%s:%d: plaintext secret detected (%s); remove secret before bundling", rel, idx+1, rule.name)
			}
		}
	}
	return nil
}

func validateSyntax(rel string, data []byte) error {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".json":
		if len(bytes.TrimSpace(data)) == 0 {
			return fmt.Errorf("%s: invalid JSON: file is empty", rel)
		}
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			return fmt.Errorf("%s: invalid JSON: %w", rel, err)
		}
	case ".yaml", ".yml":
		dec := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var doc any
			err := dec.Decode(&doc)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fmt.Errorf("%s: invalid YAML: %w", rel, err)
			}
		}
	}
	return nil
}

func runValidateCmd(absDir string, relPaths []string, cmdStr string) error {
	runOnce := func(configFile string) error {
		ctx, cancel := context.WithTimeout(context.Background(), validateTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "-c", cmdStr)
		cmd.Dir = absDir
		cmd.Env = append(os.Environ(),
			"CONFIG_DIR="+absDir,
			"CONFIG_FILE="+configFile,
		)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("validate_cmd timed out after %s", validateTimeout)
			}
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = strings.TrimSpace(stdout.String())
			}
			if detail != "" {
				return fmt.Errorf("validate_cmd failed (%v): %s", err, detail)
			}
			return fmt.Errorf("validate_cmd failed: %w", err)
		}
		return nil
	}

	if strings.Contains(cmdStr, "CONFIG_FILE") && len(relPaths) > 0 {
		for _, rel := range relPaths {
			if err := runOnce(filepath.Join(absDir, filepath.FromSlash(rel))); err != nil {
				return err
			}
		}
		return nil
	}

	primaryFile := ""
	if len(relPaths) > 0 {
		primaryFile = filepath.Join(absDir, filepath.FromSlash(relPaths[0]))
	}
	return runOnce(primaryFile)
}

func runBuild(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("bundle build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	outDir := fs.String("out", "", "output OCI Image Layout directory (required)")
	app := fs.String("app", "", "application name")
	tag := fs.String("tag", "", "optional OCI tag annotation (org.opencontainers.image.ref.name)")
	mount := fs.String("mount", "", "container mount path for PodSpec snippet")
	validateCmd := fs.String("validate-cmd", "", "external validation command run via sh -c")
	ref := fs.String("ref", "", "OCI repository reference for PodSpec snippet")
	if err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err := fmt.Fprintln(w, "usage: cub mini bundle build [DIR] --out OCI_DIR [--app NAME] [--tag TAG] [--mount PATH] [--validate-cmd CMD] [--ref OCI_REF]")
			return err
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("bundle build: unexpected argument %q", fs.Arg(1))
	}
	if strings.TrimSpace(*outDir) == "" {
		return errors.New("bundle build: --out OCI_DIR is required")
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	absOut, err := filepath.Abs(*outDir)
	if err != nil {
		return err
	}
	if absOut == absDir || strings.HasPrefix(absOut, absDir+string(os.PathSeparator)) {
		return fmt.Errorf("bundle build: --out directory %s must not be inside source directory %s", *outDir, dir)
	}

	// Fail-closed validation before packing anything.
	relPaths, cfg, err := validateDir(absDir, *validateCmd)
	if err != nil {
		return err
	}
	if len(relPaths) == 0 {
		return fmt.Errorf("bundle build: no config files found in %s", dir)
	}

	appName := strings.TrimSpace(*app)
	if appName == "" {
		appName = strings.TrimSpace(cfg.App)
	}
	if appName == "" {
		appName = sanitizeK8sName(filepath.Base(absDir))
	}
	mountPath := strings.TrimSpace(*mount)
	if mountPath == "" {
		mountPath = strings.TrimSpace(cfg.MountPath)
	}
	if mountPath == "" {
		mountPath = "/etc/" + appName
	}

	// Build deterministic uncompressed tar archive.
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	var totalRawBytes int64
	for _, rel := range relPaths {
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		data, err := os.ReadFile(full)
		if err != nil {
			return fmt.Errorf("bundle build: read %s: %w", rel, err)
		}
		totalRawBytes += int64(len(data))
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     rel,
			Size:     int64(len(data)),
			Mode:     0o644,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			ModTime:  time.Unix(0, 0).UTC(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("bundle build: tar header %s: %w", rel, err)
		}
		if _, err := tw.Write(data); err != nil {
			return fmt.Errorf("bundle build: tar write %s: %w", rel, err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("bundle build: close tar: %w", err)
	}

	uncompressedBytes := tarBuf.Bytes()
	diffIDHex := sha256Hex(uncompressedBytes)

	// Compress deterministically with zeroed gzip header fields.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	gw.Header.Name = ""
	gw.Header.Comment = ""
	gw.Header.Extra = nil
	gw.Header.ModTime = time.Time{}
	gw.Header.OS = 255
	if _, err := gw.Write(uncompressedBytes); err != nil {
		return fmt.Errorf("bundle build: gzip write: %w", err)
	}
	if err := gw.Close(); err != nil {
		return fmt.Errorf("bundle build: gzip close: %w", err)
	}
	layerBytes := gzBuf.Bytes()
	layerHex := sha256Hex(layerBytes)

	// Minimal deterministic OCI image config JSON.
	imgCfg := ociImageConfig{
		Architecture: "amd64",
		OS:           "linux",
		Config: ociContainerCfg{
			Labels: map[string]string{
				"org.confighub.bundle.app":        appName,
				"org.confighub.bundle.mount_path": mountPath,
			},
		},
		RootFS: ociRootFS{
			Type:    "layers",
			DiffIDs: []string{"sha256:" + diffIDHex},
		},
	}
	configBytes, err := json.Marshal(imgCfg)
	if err != nil {
		return fmt.Errorf("bundle build: marshal image config: %w", err)
	}
	configHex := sha256Hex(configBytes)

	// OCI image manifest referencing config + layer.
	manifest := ociManifest{
		SchemaVersion: 2,
		MediaType:     mediaTypeOCIImageManifest,
		Config: ociDescriptor{
			MediaType: mediaTypeOCIImageConfig,
			Digest:    "sha256:" + configHex,
			Size:      int64(len(configBytes)),
		},
		Layers: []ociDescriptor{
			{
				MediaType: mediaTypeOCILayerTarGzip,
				Digest:    "sha256:" + layerHex,
				Size:      int64(len(layerBytes)),
			},
		},
		Annotations: map[string]string{
			"org.confighub.bundle.app":        appName,
			"org.confighub.bundle.mount_path": mountPath,
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("bundle build: marshal manifest: %w", err)
	}
	manifestHex := sha256Hex(manifestBytes)

	// OCI index.json pointing to the manifest.
	idxDesc := ociDescriptor{
		MediaType: mediaTypeOCIImageManifest,
		Digest:    "sha256:" + manifestHex,
		Size:      int64(len(manifestBytes)),
	}
	if tagVal := strings.TrimSpace(*tag); tagVal != "" {
		idxDesc.Annotations = map[string]string{
			"org.opencontainers.image.ref.name": tagVal,
		}
	}
	index := ociIndex{
		SchemaVersion: 2,
		MediaType:     mediaTypeOCIImageIndex,
		Manifests:     []ociDescriptor{idxDesc},
	}
	indexBytes, err := json.Marshal(index)
	if err != nil {
		return fmt.Errorf("bundle build: marshal index.json: %w", err)
	}

	layoutBytes, err := json.Marshal(ociLayout{ImageLayoutVersion: "1.0.0"})
	if err != nil {
		return fmt.Errorf("bundle build: marshal oci-layout: %w", err)
	}

	// Write OCI Image Layout to disk.
	blobsDir := filepath.Join(absOut, "blobs", "sha256")
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		return fmt.Errorf("bundle build: create %s: %w", blobsDir, err)
	}
	writes := []struct {
		path string
		data []byte
	}{
		{filepath.Join(absOut, "oci-layout"), layoutBytes},
		{filepath.Join(blobsDir, layerHex), layerBytes},
		{filepath.Join(blobsDir, configHex), configBytes},
		{filepath.Join(blobsDir, manifestHex), manifestBytes},
		{filepath.Join(absOut, "index.json"), indexBytes},
	}
	for _, item := range writes {
		if err := os.WriteFile(item.path, item.data, 0o644); err != nil {
			return fmt.Errorf("bundle build: write %s: %w", item.path, err)
		}
	}

	pinnedRef := buildPinnedRef(strings.TrimSpace(*ref), appName, strings.TrimSpace(*tag), manifestHex)

	fmt.Fprintf(w, "Built immutable OCI config bundle\n")
	fmt.Fprintf(w, "  app:      %s\n", appName)
	fmt.Fprintf(w, "  files:    %d (%d bytes raw, %d bytes compressed)\n", len(relPaths), totalRawBytes, len(layerBytes))
	fmt.Fprintf(w, "  digest:   sha256:%s\n", manifestHex)
	fmt.Fprintf(w, "  output:   %s\n", *outDir)
	fmt.Fprintf(w, "\nKubernetes 1.36+ volumes[].image PodSpec snippet:\n")
	fmt.Fprint(w, renderPodspecYAML(appName, mountPath, pinnedRef))
	return nil
}

func runInspect(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("bundle inspect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dirFlag := fs.String("dir", "", "OCI Image Layout directory")
	digestOnly := fs.Bool("digest-only", false, "print only the verified manifest sha256 digest")
	if err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err := fmt.Fprintln(w, "usage: cub mini bundle inspect OCI_DIR [--digest-only]")
			return err
		}
		return err
	}
	ociDir := strings.TrimSpace(*dirFlag)
	if fs.NArg() > 1 {
		return fmt.Errorf("bundle inspect: unexpected argument %q", fs.Arg(1))
	}
	if fs.NArg() == 1 {
		ociDir = fs.Arg(0)
	}
	if ociDir == "" {
		return errors.New("bundle inspect: OCI_DIR is required")
	}

	// 1. Validate oci-layout.
	layoutBytes, err := os.ReadFile(filepath.Join(ociDir, "oci-layout"))
	if err != nil {
		return fmt.Errorf("bundle inspect: read oci-layout: %w", err)
	}
	var layout ociLayout
	if err := json.Unmarshal(layoutBytes, &layout); err != nil {
		return fmt.Errorf("bundle inspect: invalid oci-layout JSON: %w", err)
	}
	if layout.ImageLayoutVersion != "1.0.0" {
		return fmt.Errorf("bundle inspect: unsupported imageLayoutVersion %q (want 1.0.0)", layout.ImageLayoutVersion)
	}

	// 2. Verify EVERY blob file in blobs/sha256 matches its filename SHA-256 digest (fail-closed!).
	blobsDir := filepath.Join(ociDir, "blobs", "sha256")
	blobEntries, err := os.ReadDir(blobsDir)
	if err != nil {
		return fmt.Errorf("bundle inspect: read blobs/sha256: %w", err)
	}
	verifiedBlobs := 0
	for _, entry := range blobEntries {
		if entry.IsDir() {
			return fmt.Errorf("bundle inspect: unexpected directory in blobs/sha256: %s", entry.Name())
		}
		name := entry.Name()
		if !sha256HexRe.MatchString(name) {
			return fmt.Errorf("bundle inspect: invalid blob digest filename %q", name)
		}
		data, err := os.ReadFile(filepath.Join(blobsDir, name))
		if err != nil {
			return fmt.Errorf("bundle inspect: read blob %s: %w", name, err)
		}
		got := sha256Hex(data)
		if got != name {
			return fmt.Errorf("bundle inspect: blob digest mismatch for sha256:%s (computed sha256:%s)", name, got)
		}
		verifiedBlobs++
	}
	if verifiedBlobs == 0 {
		return errors.New("bundle inspect: blobs/sha256 contains no blobs")
	}

	// 3. Parse index.json.
	indexBytes, err := os.ReadFile(filepath.Join(ociDir, "index.json"))
	if err != nil {
		return fmt.Errorf("bundle inspect: read index.json: %w", err)
	}
	var index ociIndex
	if err := json.Unmarshal(indexBytes, &index); err != nil {
		return fmt.Errorf("bundle inspect: invalid index.json: %w", err)
	}
	if index.SchemaVersion != 2 || len(index.Manifests) == 0 {
		return errors.New("bundle inspect: index.json must have schemaVersion 2 and at least one manifest")
	}

	// 4. Verify manifest descriptor & read manifest.
	mDesc := index.Manifests[0]
	manifestBytes, err := readVerifiedBlob(blobsDir, mDesc)
	if err != nil {
		return fmt.Errorf("bundle inspect: manifest: %w", err)
	}
	var manifest ociManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return fmt.Errorf("bundle inspect: invalid manifest JSON: %w", err)
	}
	if manifest.SchemaVersion != 2 || len(manifest.Layers) == 0 {
		return errors.New("bundle inspect: manifest must have schemaVersion 2 and at least one layer")
	}

	// 5. Verify config descriptor & parse image config.
	configBytes, err := readVerifiedBlob(blobsDir, manifest.Config)
	if err != nil {
		return fmt.Errorf("bundle inspect: config: %w", err)
	}
	var imgCfg ociImageConfig
	if err := json.Unmarshal(configBytes, &imgCfg); err != nil {
		return fmt.Errorf("bundle inspect: invalid image config JSON: %w", err)
	}
	if imgCfg.RootFS.Type != "layers" || len(imgCfg.RootFS.DiffIDs) != len(manifest.Layers) {
		return fmt.Errorf("bundle inspect: rootfs diff_ids count (%d) does not match layer count (%d)", len(imgCfg.RootFS.DiffIDs), len(manifest.Layers))
	}

	// 6. Verify every layer blob, gunzip, verify diff_id, and list tar files.
	type fileEntry struct {
		name string
		size int64
	}
	var files []fileEntry
	var totalBytes int64
	for i, lDesc := range manifest.Layers {
		layerBytes, err := readVerifiedBlob(blobsDir, lDesc)
		if err != nil {
			return fmt.Errorf("bundle inspect: layer[%d]: %w", i, err)
		}
		gr, err := gzip.NewReader(bytes.NewReader(layerBytes))
		if err != nil {
			return fmt.Errorf("bundle inspect: layer[%d] gzip: %w", i, err)
		}
		uncompressed, err := io.ReadAll(gr)
		closeErr := gr.Close()
		if err != nil {
			return fmt.Errorf("bundle inspect: layer[%d] gunzip: %w", i, err)
		}
		if closeErr != nil {
			return fmt.Errorf("bundle inspect: layer[%d] gzip close: %w", i, closeErr)
		}

		gotDiffID := "sha256:" + sha256Hex(uncompressed)
		if gotDiffID != imgCfg.RootFS.DiffIDs[i] {
			return fmt.Errorf("bundle inspect: layer[%d] diff_id mismatch: got %s, want %s", i, gotDiffID, imgCfg.RootFS.DiffIDs[i])
		}

		tr := tar.NewReader(bytes.NewReader(uncompressed))
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fmt.Errorf("bundle inspect: layer[%d] tar: %w", i, err)
			}
			cleanName := filepath.ToSlash(filepath.Clean(hdr.Name))
			if strings.HasPrefix(cleanName, "/") || cleanName == ".." || strings.HasPrefix(cleanName, "../") {
				return fmt.Errorf("bundle inspect: unsafe path %q in tar layer", hdr.Name)
			}
			if hdr.Typeflag == tar.TypeReg {
				n, err := io.Copy(io.Discard, tr)
				if err != nil {
					return fmt.Errorf("bundle inspect: read tar entry %s: %w", hdr.Name, err)
				}
				files = append(files, fileEntry{name: hdr.Name, size: n})
				totalBytes += n
			}
		}
	}

	if *digestOnly {
		fmt.Fprintln(w, mDesc.Digest)
		return nil
	}
	fmt.Fprintf(w, "OCI Image Layout: %s\n", ociDir)
	fmt.Fprintf(w, "  manifest: %s\n", mDesc.Digest)
	if app := manifest.Annotations["org.confighub.bundle.app"]; app != "" {
		fmt.Fprintf(w, "  app:      %s\n", app)
	}
	if mp := manifest.Annotations["org.confighub.bundle.mount_path"]; mp != "" {
		fmt.Fprintf(w, "  mount:    %s\n", mp)
	}
	if refName := mDesc.Annotations["org.opencontainers.image.ref.name"]; refName != "" {
		fmt.Fprintf(w, "  tag:      %s\n", refName)
	}
	fmt.Fprintf(w, "  blobs:    %d verified\n", verifiedBlobs)
	fmt.Fprintf(w, "  files:    %d (%d bytes)\n", len(files), totalBytes)
	for _, f := range files {
		fmt.Fprintf(w, "    %-40s %d B\n", f.name, f.size)
	}
	fmt.Fprintf(w, "✓ verified immutable OCI config bundle\n")
	return nil
}

func readVerifiedBlob(blobsDir string, desc ociDescriptor) ([]byte, error) {
	hexDigest, ok := strings.CutPrefix(desc.Digest, "sha256:")
	if !ok || !sha256HexRe.MatchString(hexDigest) {
		return nil, fmt.Errorf("invalid digest %q", desc.Digest)
	}
	data, err := os.ReadFile(filepath.Join(blobsDir, hexDigest))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", desc.Digest, err)
	}
	if desc.Size >= 0 && int64(len(data)) != desc.Size {
		return nil, fmt.Errorf("size mismatch for %s: got %d bytes, want %d", desc.Digest, len(data), desc.Size)
	}
	got := sha256Hex(data)
	if got != hexDigest {
		return nil, fmt.Errorf("digest mismatch for %s: computed sha256:%s", desc.Digest, got)
	}
	return data, nil
}

func runPodspec(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("bundle podspec", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	ref := fs.String("ref", "", "OCI image reference to mount (required)")
	app := fs.String("app", "", "application name")
	appImage := fs.String("image", "", "application container image (default <app>:latest)")
	mount := fs.String("mount", "", "container mount path")
	if err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err := fmt.Fprintln(w, "usage: cub mini bundle podspec --ref IMAGE_REF [--app NAME] [--image APP_IMAGE] [--mount PATH]")
			return err
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("bundle podspec: unexpected argument %q", fs.Arg(0))
	}
	imageRef := strings.TrimSpace(*ref)
	if imageRef == "" {
		return errors.New("bundle podspec: --ref IMAGE_REF is required")
	}

	appName := strings.TrimSpace(*app)
	if appName == "" {
		appName = appNameFromRef(imageRef)
	}
	mountPath := strings.TrimSpace(*mount)
	if mountPath == "" {
		mountPath = "/etc/" + appName
	}

	_, err := io.WriteString(w, renderPodspecYAMLWithImage(appName, strings.TrimSpace(*appImage), mountPath, imageRef))
	return err
}

func renderPodspecYAML(appName, mountPath, imageRef string) string {
	return renderPodspecYAMLWithImage(appName, "", mountPath, imageRef)
}

func renderPodspecYAMLWithImage(appName, appImage, mountPath, imageRef string) string {
	if appImage == "" {
		appImage = appName + ":latest"
	}
	return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  labels:
    app.kubernetes.io/name: %s
spec:
  replicas: 2
  selector:
    matchLabels:
      app.kubernetes.io/name: %s
  template:
    metadata:
      labels:
        app.kubernetes.io/name: %s
    spec:
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: %s
          image: %s
          securityContext:
            runAsNonRoot: true
            readOnlyRootFilesystem: true
            allowPrivilegeEscalation: false
            capabilities:
              drop:
                - ALL
          volumeMounts:
            - name: config-bundle
              mountPath: %s
              readOnly: true
      volumes:
        - name: config-bundle
          image:
            reference: %s
            pullPolicy: IfNotPresent
`, appName, appName, appName, appName, appName, appImage, mountPath, imageRef)
}

func buildPinnedRef(ref, appName, tag, manifestHex string) string {
	if ref != "" {
		base, _, _ := strings.Cut(ref, "@")
		return base + "@sha256:" + manifestHex
	}
	if tag != "" {
		return fmt.Sprintf("oci.local/%s-config:%s@sha256:%s", appName, tag, manifestHex)
	}
	return fmt.Sprintf("oci.local/%s-config@sha256:%s", appName, manifestHex)
}

func appNameFromRef(ref string) string {
	base, _, _ := strings.Cut(ref, "@")
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	base, _, _ = strings.Cut(base, ":")
	base = strings.TrimSuffix(base, "-config")
	return sanitizeK8sName(base)
}

func sanitizeK8sName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "app"
	}
	return out
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
