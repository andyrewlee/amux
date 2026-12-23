package update

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newTestServer spins up an httptest.Server with the given handler and returns
// a GitHubClient whose API base URL points at it.
func newTestServer(t *testing.T, handler http.HandlerFunc) (*GitHubClient, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return newGitHubClientForTest(srv.URL, srv.Client()), srv
}

func TestFetchLatestReleaseSuccess(t *testing.T) {
	var srvURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/andyrewlee/amux/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		rel := Release{
			TagName: "v1.2.3",
			Assets: []Asset{
				{Name: "amux_1.2.3_linux_amd64.tar.gz", BrowserDownloadURL: srvURL + "/dl/amux.tar.gz"},
				{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	srvURL = srv.URL
	c := newGitHubClientForTest(srv.URL, srv.Client())

	rel, err := c.FetchLatestRelease()
	if err != nil {
		t.Fatalf("FetchLatestRelease() error = %v", err)
	}
	if rel.TagName != "v1.2.3" {
		t.Errorf("TagName = %q, want %q", rel.TagName, "v1.2.3")
	}
	if len(rel.Assets) != 2 {
		t.Fatalf("len(Assets) = %d, want 2", len(rel.Assets))
	}

	// The checksums asset URL must point back at the test server so a
	// follow-up FetchChecksumsRaw call is exercisable end-to-end.
	var checksumURL string
	for _, a := range rel.Assets {
		if a.Name == "checksums.txt" {
			checksumURL = a.BrowserDownloadURL
		}
	}
	if !strings.HasPrefix(checksumURL, srv.URL) {
		t.Errorf("checksums.txt URL = %q, want prefix %q", checksumURL, srv.URL)
	}
}

func TestFetchLatestReleaseNotFound(t *testing.T) {
	c, _ := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	_, err := c.FetchLatestRelease()
	if err == nil {
		t.Fatal("FetchLatestRelease() expected error for 404, got nil")
	}
	if got := err.Error(); got != "no releases found" {
		t.Errorf("error = %q, want %q", got, "no releases found")
	}
}

func TestFetchLatestReleaseServerError(t *testing.T) {
	c, _ := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	_, err := c.FetchLatestRelease()
	if err == nil {
		t.Fatal("FetchLatestRelease() expected error for 500, got nil")
	}
	if got := err.Error(); !strings.HasPrefix(got, "unexpected status:") {
		t.Errorf("error = %q, want prefix %q", got, "unexpected status:")
	}
}

func TestFetchLatestReleaseMalformedJSON(t *testing.T) {
	c, _ := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{not valid json"))
	})

	_, err := c.FetchLatestRelease()
	if err == nil {
		t.Fatal("FetchLatestRelease() expected error for malformed JSON, got nil")
	}
	if got := err.Error(); !strings.HasPrefix(got, "decoding response:") {
		t.Errorf("error = %q, want prefix %q", got, "decoding response:")
	}
}

func TestFetchLatestReleaseRejectsOversizedBody(t *testing.T) {
	withTempInt64(t, &maxReleaseResponseBytes, 8)
	c, _ := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tag_name":"v1.2.3"}`))
	})

	_, err := c.FetchLatestRelease()
	if err == nil {
		t.Fatal("FetchLatestRelease() expected oversized response error, got nil")
	}
	if got := err.Error(); !strings.Contains(got, "release response exceeds") {
		t.Errorf("error = %q, want oversized release response", got)
	}
}

func TestDownloadAssetSuccess(t *testing.T) {
	payload := []byte("binary-asset-bytes")
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	})

	var buf bytes.Buffer
	if err := c.DownloadAsset(srv.URL+"/dl/amux.tar.gz", &buf); err != nil {
		t.Fatalf("DownloadAsset() error = %v", err)
	}
	if !bytes.Equal(buf.Bytes(), payload) {
		t.Errorf("downloaded = %q, want %q", buf.Bytes(), payload)
	}
}

func TestDownloadAssetNon200(t *testing.T) {
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})

	var buf bytes.Buffer
	err := c.DownloadAsset(srv.URL+"/dl/amux.tar.gz", &buf)
	if err == nil {
		t.Fatal("DownloadAsset() expected error for non-200, got nil")
	}
	if got := err.Error(); !strings.HasPrefix(got, "unexpected status:") {
		t.Errorf("error = %q, want prefix %q", got, "unexpected status:")
	}
}

func TestDownloadAssetRejectsOversizedContentLength(t *testing.T) {
	withTempInt64(t, &maxAssetDownloadBytes, 8)
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "9")
		w.WriteHeader(http.StatusOK)
	})

	var buf bytes.Buffer
	err := c.DownloadAsset(srv.URL+"/dl/amux.tar.gz", &buf)
	if err == nil {
		t.Fatal("DownloadAsset() expected oversized content-length error, got nil")
	}
	if got := err.Error(); !strings.Contains(got, "asset exceeds") {
		t.Errorf("error = %q, want oversized asset", got)
	}
	if buf.Len() != 0 {
		t.Fatalf("DownloadAsset() wrote %d bytes after oversized Content-Length", buf.Len())
	}
}

func TestDownloadAssetRejectsOversizedStream(t *testing.T) {
	withTempInt64(t, &maxAssetDownloadBytes, 8)
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		_, _ = w.Write([]byte("012345678"))
	})

	var buf bytes.Buffer
	err := c.DownloadAsset(srv.URL+"/dl/amux.tar.gz", &buf)
	if err == nil {
		t.Fatal("DownloadAsset() expected oversized stream error, got nil")
	}
	if got := err.Error(); !strings.Contains(got, "asset exceeds") {
		t.Errorf("error = %q, want oversized asset", got)
	}
	if buf.Len() != 8 {
		t.Fatalf("DownloadAsset() wrote %d bytes, want capped 8", buf.Len())
	}
}

func TestFetchChecksumsSuccess(t *testing.T) {
	const body = "abc123  amux_1.2.3_linux_amd64.tar.gz\n" +
		"def456  amux_1.2.3_darwin_arm64.tar.gz\n"
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})

	rel := &Release{Assets: []Asset{
		{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
	}}

	raw, err := c.FetchChecksumsRaw(rel)
	if err != nil {
		t.Fatalf("FetchChecksumsRaw() error = %v", err)
	}
	sums := parseChecksums(string(raw))
	if got := sums["amux_1.2.3_linux_amd64.tar.gz"]; got != "abc123" {
		t.Errorf("linux checksum = %q, want %q", got, "abc123")
	}
	if got := sums["amux_1.2.3_darwin_arm64.tar.gz"]; got != "def456" {
		t.Errorf("darwin checksum = %q, want %q", got, "def456")
	}
}

func TestFetchChecksumsRejectsOversizedBody(t *testing.T) {
	withTempInt64(t, &maxChecksumBytes, 8)
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("012345678"))
	})

	rel := &Release{Assets: []Asset{
		{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
	}}

	_, err := c.FetchChecksumsRaw(rel)
	if err == nil {
		t.Fatal("FetchChecksumsRaw() expected oversized response error, got nil")
	}
	if got := err.Error(); !strings.Contains(got, "checksums exceeds") {
		t.Errorf("error = %q, want oversized checksums", got)
	}
}

func TestFetchChecksumsMissingAsset(t *testing.T) {
	c := newGitHubClientForTest("http://unused.invalid", http.DefaultClient)

	rel := &Release{Assets: []Asset{
		{Name: "amux_1.2.3_linux_amd64.tar.gz", BrowserDownloadURL: "http://unused.invalid/dl"},
	}}

	_, err := c.FetchChecksumsRaw(rel)
	if err == nil {
		t.Fatal("FetchChecksumsRaw() expected error when checksums.txt absent, got nil")
	}
	if got := err.Error(); got != "checksums.txt not found in release" {
		t.Errorf("error = %q, want %q", got, "checksums.txt not found in release")
	}
}

func TestFetchChecksumsNilRelease(t *testing.T) {
	c := newGitHubClientForTest("http://unused.invalid", http.DefaultClient)

	_, err := c.FetchChecksumsRaw(nil)
	if err == nil {
		t.Fatal("FetchChecksumsRaw() expected error for nil release, got nil")
	}
	if got := err.Error(); got != "release is required" {
		t.Errorf("error = %q, want %q", got, "release is required")
	}
}

func TestFetchChecksumsNon200(t *testing.T) {
	c, srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})

	rel := &Release{Assets: []Asset{
		{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
	}}

	_, err := c.FetchChecksumsRaw(rel)
	if err == nil {
		t.Fatal("FetchChecksumsRaw() expected error for non-200, got nil")
	}
	if got := err.Error(); !strings.HasPrefix(got, "unexpected status:") {
		t.Errorf("error = %q, want prefix %q", got, "unexpected status:")
	}
}

func withTempInt64(t *testing.T, target *int64, value int64) {
	t.Helper()
	original := *target
	*target = value
	t.Cleanup(func() { *target = original })
}
