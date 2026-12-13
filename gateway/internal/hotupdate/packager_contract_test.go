package hotupdate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Generate an actual tar with the shipped Python producer, then use the Go
// extractor against declared target architectures. Payloads are inert text.
func TestPythonRuntimeBundleArchitectureContract(t *testing.T) {
	python := os.Getenv("LOOMGATE_TEST_PYTHON")
	if python == "" {
		for _, name := range []string{"python3", "python"} {
			if candidate, err := exec.LookPath(name); err == nil {
				python = candidate
				break
			}
		}
	}
	if python == "" {
		t.Fatal("Python is required for the runtime producer/consumer contract")
	}
	packager, err := filepath.Abs("../../scripts/runtime_bundle.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct{ goarch, goarm, archiveArch string }{
		{"amd64", "", "amd64"}, {"arm64", "", "arm64"},
		{"arm", "7", "armv7"}, {"arm", "6", "armv6"}, {"arm", "5", "armv5"},
	} {
		t.Run(target.archiveArch, func(t *testing.T) {
			root := t.TempDir()
			stage := filepath.Join(root, "stage")
			for name := range runtimeFiles {
				path := filepath.Join(stage, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("synthetic:"+name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			archive := filepath.Join(root, "runtime.tar.gz")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, python, "-I", "-B", packager, "--stage", stage,
				"--version", "v1.0.99", "--arch", target.archiveArch, "--archive", archive)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("packager failed: %v\n%s", err, output)
			}
			arch := runtimeArchNameFor(target.goarch, target.goarm)
			binary, err := extractRuntimeBundleForArch(archive, Release{Tag: "v1.0.99"}, t.TempDir(), arch)
			if err != nil {
				t.Fatalf("producer archive rejected for %s/%s: %v", target.goarch, target.goarm, err)
			}
			if !managedRuntime(filepath.Dir(binary)) {
				t.Fatal("verified runtime missing ownership marker")
			}
			for _, wrong := range []string{"amd64", "arm64", "armv5", "armv6", "armv7"} {
				if wrong == arch {
					continue
				}
				dir := t.TempDir()
				if _, err := extractRuntimeBundleForArch(archive, Release{Tag: "v1.0.99"}, dir, wrong); err == nil {
					t.Errorf("archive %s accepted on wrong target %s", arch, wrong)
				}
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
					t.Errorf("wrong target retained an extraction: %v", err)
				}
			}
		})
	}
}

func TestRuntimeManifestLegacyArmCompatibility(t *testing.T) {
	for _, arch := range []string{"armv5", "armv6", "armv7"} {
		if !runtimeManifestArchMatches("arm", arch) {
			t.Errorf("lost previously accepted legacy arm manifest for %s", arch)
		}
	}
	if runtimeManifestArchMatches("arm", "arm64") || runtimeManifestArchMatches("armv6", "armv7") {
		t.Fatal("different explicit architectures were accepted")
	}
}
