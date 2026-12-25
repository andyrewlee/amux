package update

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestUpdaterCheckDevBuild(t *testing.T) {
	// Dev builds should skip update checks
	updater := NewUpdater("dev", "none", "unknown")
	result, err := updater.Check()
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if result.UpdateAvailable {
		t.Errorf("Dev build should not have updates available")
	}
}

func TestUpdaterCheckHomebrewBuild(t *testing.T) {
	original := homebrewBuild
	t.Cleanup(func() { homebrewBuild = original })
	homebrewBuild = "true"

	updater := NewUpdater("v0.0.1", "none", "unknown")
	result, err := updater.Check()
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if result.UpdateAvailable {
		t.Errorf("Homebrew build should not have updates available")
	}
}

func TestUpdaterCheckComparesVersions(t *testing.T) {
	// Guard the homebrew build global exactly like TestUpdaterCheckHomebrewBuild
	// so a homebrew-tagged build environment can't short-circuit Check before it
	// reaches the version comparison under test.
	original := homebrewBuild
	t.Cleanup(func() { homebrewBuild = original })
	homebrewBuild = ""

	mustParse := func(s string) Version {
		v, err := ParseVersion(s)
		if err != nil {
			t.Fatalf("ParseVersion(%q) failed: %v", s, err)
		}
		return v
	}

	tests := []struct {
		name          string
		current       string
		tag           string
		fetchErr      error
		wantErr       string // substring the returned error must contain; "" means no error
		wantAvailable bool
	}{
		{name: "newer available", current: "v1.2.3", tag: "v1.2.4", wantAvailable: true},
		{name: "equal", current: "v1.2.3", tag: "v1.2.3", wantAvailable: false},
		{name: "older (downgrade never offered)", current: "v1.2.3", tag: "v1.2.2", wantAvailable: false},
		{name: "malformed latest tag", current: "v1.2.3", tag: "not-a-version", wantErr: "parsing latest version"},
		{name: "malformed current version", current: "garbage", tag: "v1.2.4", wantErr: "parsing current version"},
		{name: "fetch error", current: "v1.2.3", tag: "v1.2.4", fetchErr: errors.New("boom"), wantErr: "fetching latest release"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := NewUpdater(tt.current, "none", "unknown")
			release := &Release{TagName: tt.tag, Body: "notes for " + tt.name}
			u.fetchLatestRelease = func() (*Release, error) {
				if tt.fetchErr != nil {
					return nil, tt.fetchErr
				}
				return release, nil
			}

			result, err := u.Check()

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Check() error = nil, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Check() error = %q, want substring %q", err.Error(), tt.wantErr)
				}
				if result != nil {
					t.Fatalf("Check() result = %#v, want nil on error", result)
				}
				return
			}

			if err != nil {
				t.Fatalf("Check() unexpected error = %v", err)
			}
			if result.UpdateAvailable != tt.wantAvailable {
				t.Errorf("UpdateAvailable = %v, want %v", result.UpdateAvailable, tt.wantAvailable)
			}
			if want := mustParse(tt.current).String(); result.CurrentVersion != want {
				t.Errorf("CurrentVersion = %q, want %q", result.CurrentVersion, want)
			}
			if want := mustParse(tt.tag).String(); result.LatestVersion != want {
				t.Errorf("LatestVersion = %q, want %q", result.LatestVersion, want)
			}
			if result.ReleaseNotes != release.Body {
				t.Errorf("ReleaseNotes = %q, want %q", result.ReleaseNotes, release.Body)
			}
			if result.Release != release {
				t.Errorf("Release = %p, want same pointer %p", result.Release, release)
			}
		})
	}
}

func TestUpdaterUpgradeHomebrewBuild(t *testing.T) {
	original := homebrewBuild
	t.Cleanup(func() { homebrewBuild = original })
	homebrewBuild = "true"

	updater := NewUpdater("v0.0.10", "none", "unknown")
	err := updater.Upgrade(&Release{TagName: "v0.0.11"})
	if err == nil {
		t.Fatal("expected error for Homebrew build upgrade")
	}
	if !strings.Contains(err.Error(), "brew upgrade amux") {
		t.Fatalf("expected Homebrew upgrade hint, got: %v", err)
	}
}

func TestGetPlatformAssetName(t *testing.T) {
	// This tests the naming convention matches GoReleaser
	name := GetPlatformAssetName("v1.2.3")

	// Should not have "v" prefix in version part
	if name == "" {
		t.Error("GetPlatformAssetName returned empty string")
	}

	// Should end with .tar.gz
	if len(name) < 7 || name[len(name)-7:] != ".tar.gz" {
		t.Errorf("Expected .tar.gz extension, got %s", name)
	}

	// Should start with amux_1.2.3_ (no v prefix)
	if len(name) < 10 || name[:10] != "amux_1.2.3" {
		t.Errorf("Expected amux_1.2.3 prefix, got %s", name)
	}
}

func TestFindPlatformAsset(t *testing.T) {
	want := "amux_1.0.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	decoys := []Asset{
		{Name: "amux_1.0.0_plan9_mips.tar.gz", BrowserDownloadURL: "https://example.com/plan9_mips.tar.gz"},
		{Name: "amux_1.0.0_" + runtime.GOOS + "_mips.tar.gz", BrowserDownloadURL: "https://example.com/other_arch.tar.gz"},
		{Name: "amux_0.9.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz", BrowserDownloadURL: "https://example.com/other_version.tar.gz"},
		{Name: want + ".minisig", BrowserDownloadURL: "https://example.com/signature"},
		{Name: "checksums.txt", BrowserDownloadURL: "https://example.com/checksums.txt"},
	}
	platform := Asset{Name: want, BrowserDownloadURL: "https://example.com/this_platform.tar.gz"}

	release := &Release{TagName: "v1.0.0", Assets: append(slices.Clone(decoys), platform)}
	got := FindPlatformAsset(release)
	if got == nil {
		t.Fatalf("FindPlatformAsset() = nil, want %q", want)
	}
	if *got != platform {
		t.Fatalf("FindPlatformAsset() = %#v, want %#v", *got, platform)
	}

	release.Assets = decoys
	if got := FindPlatformAsset(release); got != nil {
		t.Fatalf("FindPlatformAsset() = %#v with no asset for this platform, want nil", got)
	}
}

func TestFindPlatformAssetNilRelease(t *testing.T) {
	if asset := FindPlatformAsset(nil); asset != nil {
		t.Fatalf("FindPlatformAsset(nil) = %#v, want nil", asset)
	}
}

func TestParseChecksums(t *testing.T) {
	content := `abc123def456  amux_1.0.0_darwin_amd64.tar.gz
789xyz000111  amux_1.0.0_linux_amd64.tar.gz
checksum1234  checksums.txt`

	checksums := parseChecksums(content)

	if len(checksums) != 3 {
		t.Errorf("Expected 3 checksums, got %d", len(checksums))
	}

	if checksums["amux_1.0.0_darwin_amd64.tar.gz"] != "abc123def456" {
		t.Errorf("Wrong checksum for darwin_amd64")
	}

	if checksums["amux_1.0.0_linux_amd64.tar.gz"] != "789xyz000111" {
		t.Errorf("Wrong checksum for linux_amd64")
	}
}

func TestIsGoInstall(t *testing.T) {
	// Just verify it doesn't panic
	_ = IsGoInstall()
}

func TestIsGoInstallPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	goPath := os.Getenv("GOPATH")
	if goPath == "" {
		goPath = filepath.Join(home, "go")
	}
	goBin := filepath.Join(goPath, "bin")

	tests := []struct {
		name string
		path string
		want bool
	}{
		{"exact match", filepath.Join(goBin, "amux"), true},
		{"nested binary", filepath.Join(goBin, "tools", "amux"), true},
		{"prefix collision", goBin + "-extra/amux", false},
		{"different root", "/usr/local/bin/amux", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isGoInstallPath(tt.path); got != tt.want {
				t.Errorf("isGoInstallPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestCanWrite(t *testing.T) {
	// Test with a path we definitely can't write to
	canWrite := CanWrite("/this/path/definitely/does/not/exist/binary")
	if canWrite {
		t.Error("Should not be able to write to non-existent deep path")
	}
}

func TestCanWriteDoesNotClobberFixedProbePath(t *testing.T) {
	dir := t.TempDir()
	sentinelPath := filepath.Join(dir, ".amux-write-test")
	sentinelContent := []byte("keep me")
	if err := os.WriteFile(sentinelPath, sentinelContent, 0o600); err != nil {
		t.Fatalf("failed to create sentinel file: %v", err)
	}

	if !CanWrite(filepath.Join(dir, "missing-amux")) {
		t.Fatal("CanWrite() should report writable parent directory")
	}

	got, err := os.ReadFile(sentinelPath)
	if err != nil {
		t.Fatalf("failed to read sentinel file: %v", err)
	}
	if string(got) != string(sentinelContent) {
		t.Fatalf("sentinel content changed: got %q, want %q", got, sentinelContent)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("failed to read temp dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".amux-write-test-") {
			t.Fatalf("temporary write probe was not cleaned up: %s", entry.Name())
		}
	}
}

func TestExtractBinary(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a test tar.gz archive with an amux binary
	archivePath := filepath.Join(tmpDir, "test.tar.gz")
	binaryContent := []byte("#!/bin/sh\necho hello\n")

	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("Failed to create archive file: %v", err)
	}

	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)

	// Add the amux binary to the archive
	hdr := &tar.Header{
		Name: "amux",
		Mode: 0o755,
		Size: int64(len(binaryContent)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("Failed to write tar header: %v", err)
	}
	if _, err := tw.Write(binaryContent); err != nil {
		t.Fatalf("Failed to write tar content: %v", err)
	}

	tw.Close()
	gzw.Close()
	f.Close()

	// Extract the binary
	destDir := filepath.Join(tmpDir, "extracted")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("Failed to create dest dir: %v", err)
	}

	extractedPath, err := ExtractBinary(archivePath, destDir)
	if err != nil {
		t.Fatalf("ExtractBinary() error = %v", err)
	}

	// Verify the extracted file
	if extractedPath != filepath.Join(destDir, "amux") {
		t.Errorf("Expected path %s, got %s", filepath.Join(destDir, "amux"), extractedPath)
	}

	content, err := os.ReadFile(extractedPath)
	if err != nil {
		t.Fatalf("Failed to read extracted file: %v", err)
	}

	if string(content) != string(binaryContent) {
		t.Errorf("Extracted content mismatch")
	}
}

func TestExtractBinaryMissing(t *testing.T) {
	tmpDir := t.TempDir()

	// Create an archive without an amux binary
	archivePath := filepath.Join(tmpDir, "test.tar.gz")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("Failed to create archive file: %v", err)
	}

	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)

	// Add a different file
	hdr := &tar.Header{
		Name: "other-file",
		Mode: 0o644,
		Size: 5,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("Failed to write tar header: %v", err)
	}
	if _, err := tw.Write([]byte("hello")); err != nil {
		t.Fatalf("Failed to write tar content: %v", err)
	}

	tw.Close()
	gzw.Close()
	f.Close()

	destDir := filepath.Join(tmpDir, "extracted")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("Failed to create dest dir: %v", err)
	}

	_, err = ExtractBinary(archivePath, destDir)
	if err == nil {
		t.Error("ExtractBinary() should fail when amux binary not found")
	}
}
