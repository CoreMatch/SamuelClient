package services

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// E2 §7.2: a cache hit needs a regular file of the recorded length, so a
// half-written leftover from a crash can no longer make a stage "succeed"
// without ever downloading the artifact again.
func TestDownloadLibrariesRedoesTruncatedArtifact(t *testing.T) {
	var requests atomic.Int32
	content := "complete-library"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.WriteString(w, content)
	}))
	defer srv.Close()

	libs := []BMCLLibrary{{
		Name: "com.example:lib:1.0",
		Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			Path: "com/example/lib/1.0/lib-1.0.jar",
			URL:  srv.URL + "/lib.jar",
			SHA1: wantSHA1(content),
			Size: int64(len(content)),
		}},
	}}

	libsDir := t.TempDir()
	dest := filepath.Join(libsDir, "com", "example", "lib", "1.0", "lib-1.0.jar")
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	// Leftover from an interrupted write: right name, wrong length.
	if err := os.WriteFile(dest, []byte("comp"), 0644); err != nil {
		t.Fatal(err)
	}

	svc := NewBMCLAPIServiceWithBaseURL(srv.URL)
	if res := svc.DownloadLibraries(context.Background(), libs, libsDir, nil); !res.Success {
		t.Fatalf("DownloadLibraries failed: %s", res.Error)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want the truncated artifact to be fetched again", requests.Load())
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != content {
		t.Fatalf("artifact = %q (%v), want the complete body", got, err)
	}

	// Second pass over a satisfied directory must not touch the network.
	if res := svc.DownloadLibraries(context.Background(), libs, libsDir, nil); !res.Success {
		t.Fatalf("second DownloadLibraries failed: %s", res.Error)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want the complete artifact to be a cache hit", requests.Load())
	}
}

// An explicit repair does not accept "the name exists": when the manifest pins a
// hash, a right-length-but-corrupt file is replaced.
func TestDownloadLibrariesVerifiedReplacesCorruptArtifact(t *testing.T) {
	var requests atomic.Int32
	content := "complete-library"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.WriteString(w, content)
	}))
	defer srv.Close()

	libs := []BMCLLibrary{{
		Name: "com.example:lib:1.0",
		Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			Path: "com/example/lib/1.0/lib-1.0.jar",
			URL:  srv.URL + "/lib.jar",
			SHA1: wantSHA1(content),
			Size: int64(len(content)),
		}},
	}}

	libsDir := t.TempDir()
	dest := filepath.Join(libsDir, "com", "example", "lib", "1.0", "lib-1.0.jar")
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	// Same length as the manifest, different bytes: only a hash can catch it.
	if err := os.WriteFile(dest, []byte("corrupt-libraryX"), 0644); err != nil {
		t.Fatal(err)
	}

	svc := NewBMCLAPIServiceWithBaseURL(srv.URL)
	if res := svc.DownloadLibraries(context.Background(), libs, libsDir, nil); !res.Success {
		t.Fatalf("install path should trust the length: %s", res.Error)
	}
	if requests.Load() != 0 {
		t.Fatalf("requests = %d, the ordinary install keeps the length-only cache hit", requests.Load())
	}

	if res := svc.DownloadLibrariesVerified(context.Background(), libs, libsDir, nil); !res.Success {
		t.Fatalf("DownloadLibrariesVerified failed: %s", res.Error)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want the repair to refetch the corrupt artifact", requests.Load())
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != content {
		t.Fatalf("artifact = %q (%v), want the corrupt copy replaced", got, err)
	}
}

func TestDownloadLibrariesReportsEveryFailure(t *testing.T) {
	const total = 13
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/good/") {
			io.WriteString(w, "ok")
			return
		}
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()

	libs := make([]BMCLLibrary, 0, total)
	for i := 0; i < total-1; i++ {
		libs = append(libs, BMCLLibrary{
			Name:      fmt.Sprintf("com.example:bad%02d:1.0", i),
			Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{URL: fmt.Sprintf("%s/bad%d/lib.jar", srv.URL, i), Size: 2}},
		})
	}
	libs = append(libs, BMCLLibrary{
		Name:      "com.example:good:1.0",
		Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{URL: srv.URL + "/good/lib.jar", Size: 2}},
	})

	res := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadLibraries(context.Background(), libs, t.TempDir(), nil)
	if res.Success {
		t.Fatal("a stage that dropped 12 of 13 artifacts must not report success")
	}
	if !strings.Contains(res.Error, "12") {
		t.Errorf("error = %q, want it to count the failures", res.Error)
	}
	for i := 0; i < total-1; i++ {
		if !strings.Contains(res.Error, fmt.Sprintf("com.example:bad%02d:1.0", i)) {
			t.Fatalf("error omits artifact bad%02d; only the last failure used to be reported", i)
		}
	}
}

func TestDownloadNativesPropagatesTransferAndExtractionErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "missing"):
			http.NotFound(w, r)
		case strings.Contains(r.URL.Path, "corrupt"):
			io.WriteString(w, "not a zip file")
		default:
			w.Write(nativeZipFixture(t))
		}
	}))
	defer srv.Close()

	libs := []BMCLLibrary{
		// Not applicable on this platform: still skipped without an error.
		{Name: "com.example:no-native:1.0"},
		{Name: "com.example:corrupt:1.0", Downloads: BMCLLibraryDownloads{Classifiers: map[string]BMCLArtifact{
			nativesClassifier(): {URL: srv.URL + "/corrupt", Size: 12},
		}}},
		{Name: "com.example:missing:1.0", Downloads: BMCLLibraryDownloads{Classifiers: map[string]BMCLArtifact{
			nativesClassifier(): {URL: srv.URL + "/missing"},
		}}},
	}

	res := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadNatives(context.Background(), libs, t.TempDir(), nil)
	if res.Success {
		t.Fatal("a required native archive that failed to transfer or unpack must fail the task")
	}
	for _, want := range []string{"com.example:corrupt:1.0", "com.example:missing:1.0"} {
		if !strings.Contains(res.Error, want) {
			t.Errorf("error = %q, want it to name %s", res.Error, want)
		}
	}
	if strings.Contains(res.Error, "com.example:no-native:1.0") {
		t.Errorf("error = %q, must not blame a library that ships no native for this OS", res.Error)
	}
}

func TestDownloadNativesRejectsTruncatedArchive(t *testing.T) {
	raw := nativeZipFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(raw)))
		w.Write(raw[:len(raw)/2])
	}))
	defer srv.Close()

	nativesDir := t.TempDir()
	libs := []BMCLLibrary{{
		Name: "com.example:lwjgl:2.9",
		Downloads: BMCLLibraryDownloads{Classifiers: map[string]BMCLArtifact{
			nativesClassifier(): {URL: srv.URL + "/natives.jar", Size: int64(len(raw))},
		}},
	}}
	res := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadNatives(context.Background(), libs, nativesDir, nil)
	if res.Success {
		t.Fatal("a truncated natives archive must not extract or succeed")
	}
	if entries, err := os.ReadDir(nativesDir); err != nil || len(entries) != 0 {
		t.Errorf("natives dir = %v (%v), want nothing published from a truncated archive", entries, err)
	}
}

func TestExtractNativesReportsCorruptEntry(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.jar")
	if err := os.WriteFile(bad, []byte("definitely not a zip"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := extractNatives(context.Background(), bad, dir); err == nil {
		t.Fatal("expected an error for an unreadable natives archive")
	}
	if err := extractNatives(context.Background(), filepath.Join(dir, "absent.jar"), dir); err == nil {
		t.Fatal("expected an error for a missing natives archive")
	}
	if err := extractNatives(context.Background(), nativeZipFile(t), dir); err != nil {
		t.Fatalf("extractNatives on a good archive failed: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir, "libfoo.so")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("libfoo.so = %v (%v), want the native published", info, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "MANIFEST.MF")); !os.IsNotExist(err) {
		t.Error("META-INF content must not be published")
	}
}

// nativeZipFile writes the shared natives jar fixture to disk and returns its
// path, for the tests that need an archive file rather than a response body.
func nativeZipFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "natives.jar")
	if err := os.WriteFile(path, nativeZipFixture(t), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}
