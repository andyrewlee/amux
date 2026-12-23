package update

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// TestUpgradeChecksumMismatchNeverInstalls is the load-bearing safety test: if
// verification fails the install step must never be reached. A regression that
// installed before verifying would let this test catch it.
func TestUpgradeChecksumMismatchNeverInstalls(t *testing.T) {
	var calls []string
	deps := recordingDeps(&calls)
	deps.verify = func(string, string) error {
		calls = append(calls, "verify")
		return errors.New("checksum mismatch")
	}
	installed := false
	deps.install = func(string, string) error {
		installed = true
		calls = append(calls, "install")
		return nil
	}
	u := upgraderWith(deps)

	err := u.Upgrade(&Release{TagName: "v1.0.0"})
	if err == nil || !strings.Contains(err.Error(), "checksum verification failed") {
		t.Fatalf("expected checksum verification error, got: %v", err)
	}
	if installed {
		t.Fatal("install must never run when checksum verification fails")
	}
	for _, c := range calls {
		if c == "install" {
			t.Fatalf("install appears in call order after failed verify: %v", calls)
		}
	}
}

func TestUpgradeArchiveCloseFailureNeverVerifies(t *testing.T) {
	var calls []string
	deps := recordingDeps(&calls)
	deps.download = func(_ string, w io.Writer) error {
		calls = append(calls, "download")
		f, ok := w.(*os.File)
		if !ok {
			t.Fatalf("download writer = %T, want *os.File", w)
		}
		if _, err := f.Write([]byte("partial archive")); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		return nil
	}
	verified := false
	deps.verify = func(string, string) error {
		verified = true
		calls = append(calls, "verify")
		return nil
	}
	u := upgraderWith(deps)

	err := u.Upgrade(&Release{TagName: "v1.0.0"})
	if err == nil || !strings.Contains(err.Error(), "closing archive file") {
		t.Fatalf("expected archive close error, got: %v", err)
	}
	if verified {
		t.Fatal("verify must never run when archive close fails")
	}
	for _, c := range calls {
		if c == "verify" {
			t.Fatalf("verify appears in call order after failed close: %v", calls)
		}
	}
}

func TestUpgradeDownloadFailureReportsArchiveCloseFailure(t *testing.T) {
	var calls []string
	deps := recordingDeps(&calls)
	deps.download = func(_ string, w io.Writer) error {
		calls = append(calls, "download")
		f, ok := w.(*os.File)
		if !ok {
			t.Fatalf("download writer = %T, want *os.File", w)
		}
		if err := f.Close(); err != nil {
			return err
		}
		return errors.New("download failed")
	}
	verified := false
	deps.verify = func(string, string) error {
		verified = true
		calls = append(calls, "verify")
		return nil
	}
	u := upgraderWith(deps)

	err := u.Upgrade(&Release{TagName: "v1.0.0"})
	if err == nil {
		t.Fatal("expected download/close error, got nil")
	}
	for _, want := range []string{"downloading", "download failed", "closing archive file after failed download"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected error containing %q, got: %v", want, err)
		}
	}
	if verified {
		t.Fatal("verify must never run when download fails")
	}
	for _, c := range calls {
		if c == "verify" {
			t.Fatalf("verify appears in call order after failed download: %v", calls)
		}
	}
}

// TestUpgradeSignatureRejectedNeverInstalls is the signature-gate counterpart
// to the checksum-mismatch safety test: a rejected release signature must stop
// the upgrade before download, extract, or install run.
func TestUpgradeSignatureRejectedNeverInstalls(t *testing.T) {
	var calls []string
	deps := recordingDeps(&calls)
	deps.verifySignature = func([]byte, []byte) error {
		calls = append(calls, "verifySignature")
		return errors.New("invalid signature")
	}
	installed := false
	deps.install = func(string, string) error {
		installed = true
		calls = append(calls, "install")
		return nil
	}
	u := upgraderWith(deps)

	err := u.Upgrade(&Release{TagName: "v1.0.0"})
	if err == nil || !strings.Contains(err.Error(), "release signature verification failed") {
		t.Fatalf("expected signature verification error, got: %v", err)
	}
	if installed {
		t.Fatal("install must never run when signature verification fails")
	}
	for _, c := range calls {
		if c == "download" || c == "extract" || c == "install" {
			t.Fatalf("step %q ran after failed signature verification: %v", c, calls)
		}
	}
}
