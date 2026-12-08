package services

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wantSHA1(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// leftoverStaging lists the staging files a failed transfer left beside dest.
func leftoverStaging(t *testing.T, dest string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(dest))
	if err != nil {
		t.Fatalf("read staging dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".samuel-dl-") {
			names = append(names, e.Name())
		}
	}
	return names
}

// E2 §7.2: a broken transfer must not touch the final path. The old behaviour
// opened the destination and deleted it on failure, which truncated a working
// file down to nothing whenever a download died mid-stream.
func TestDownloadFileFailureLeavesOldFileIntact(t *testing.T) {
	const previous = "known-good-jar-bytes"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "trunc")
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "old.jar")
	if err := os.WriteFile(dest, []byte(previous), 0644); err != nil {
		t.Fatalf("seed destination: %v", err)
	}

	result := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadFile(context.Background(), srv.URL+"/x.jar", dest, 100, nil)
	if result.Success {
		t.Fatal("expected failure for a truncated response")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != previous {
		t.Errorf("old file changed: content=%q err=%v, want it untouched", got, err)
	}
	if left := leftoverStaging(t, dest); len(left) != 0 {
		t.Errorf("staging files survived a failed download: %v", left)
	}
}

func TestDownloadFileCancelsWithoutTouchingOldFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		io.WriteString(w, strings.Repeat("a", 10))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "old.jar")
	if err := os.WriteFile(dest, []byte("keep"), 0644); err != nil {
		t.Fatalf("seed destination: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-time.After(50 * time.Millisecond)
		cancel()
	}()

	result := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadFile(ctx, srv.URL+"/x.jar", dest, 1000, nil)
	if result.Success {
		t.Fatal("expected the cancelled download to fail")
	}
	if !strings.Contains(result.Error, "install cancelled") {
		t.Errorf("error = %q, want it to report the cancellation", result.Error)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "keep" {
		t.Errorf("cancelled download changed the old file: %q (%v)", got, err)
	}
	if left := leftoverStaging(t, dest); len(left) != 0 {
		t.Errorf("staging files survived a cancelled download: %v", left)
	}
}

// The final name must not exist while bytes are still in flight: a launcher that
// scans the directory (or Minecraft itself) must never observe a partial jar.
func TestDownloadFileStagesBesideTargetBeforePublishing(t *testing.T) {
	body := strings.Repeat("z", 200*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "out.jar")
	var sawStaging, sawFinal bool
	result := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadFile(context.Background(), srv.URL+"/out.jar", dest, int64(len(body)), func(downloaded, total int64) {
		if _, err := os.Stat(dest); err == nil {
			sawFinal = true
		}
		if len(leftoverStaging(t, dest)) > 0 {
			sawStaging = true
		}
	})
	if !result.Success {
		t.Fatalf("DownloadFile failed: %s", result.Error)
	}
	if !sawStaging {
		t.Error("transfer never used a staging file beside the target")
	}
	if sawFinal {
		t.Error("the final path appeared before the transfer completed")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != body {
		t.Errorf("published content wrong (err=%v, len=%d), want %d bytes", err, len(got), len(body))
	}
	if left := leftoverStaging(t, dest); len(left) != 0 {
		t.Errorf("staging files survived a successful download: %v", left)
	}
	if info, err := os.Stat(dest); err != nil || info.Mode().Perm()&0111 != 0 {
		t.Errorf("published file mode = %v, want a non-executable regular file", info)
	}
}

func TestDownloadFileVerifiedChecksManifestSHA1(t *testing.T) {
	good := "correct-bytes"
	// Same length as the good payload, so only the hash can catch it.
	badContent := "wrong??bytes!"
	if len(badContent) != len(good) {
		t.Fatalf("fixture must keep the bad payload the same length as %q", good)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			io.WriteString(w, badContent)
			return
		}
		io.WriteString(w, good)
	}))
	defer srv.Close()

	svc := NewBMCLAPIServiceWithBaseURL(srv.URL)
	artifact := BMCLArtifact{Size: int64(len(good)), SHA1: wantSHA1(good)}

	dest := filepath.Join(t.TempDir(), "lib.jar")
	if res := svc.DownloadFileVerified(context.Background(), srv.URL+"/good", dest, artifact, nil); !res.Success {
		t.Fatalf("verified download of matching bytes failed: %s", res.Error)
	}

	// Same length, wrong hash: the manifest is authoritative, so this must be
	// rejected rather than published.
	bad := filepath.Join(t.TempDir(), "other.jar")
	if err := os.MkdirAll(filepath.Dir(bad), 0755); err != nil {
		t.Fatal(err)
	}
	res := svc.DownloadFileVerified(context.Background(), srv.URL+"/bad", bad, artifact, nil)
	if res.Success {
		t.Fatal("expected a sha1 mismatch to fail")
	}
	if !strings.Contains(res.Error, "sha1 mismatch") {
		t.Errorf("error = %q, want it to name the hash mismatch", res.Error)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Errorf("mismatched artifact was published anyway")
	}
	if left := leftoverStaging(t, bad); len(left) != 0 {
		t.Errorf("staging files survived a hash mismatch: %v", left)
	}
}

// E5 §7: the Windows rename failure modes are simulated by injecting the publish
// seam, because cross-compiling cannot reproduce Windows file locking. The old
// file must survive byte-for-byte and the staging file must be cleaned; a
// delete-then-rename fallback is forbidden by the spec.
func TestDownloadFilePublishFailureWindowsSemantics(t *testing.T) {
	const served = "fresh-content"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, served)
	}))
	defer srv.Close()

	const previous = "old-content"
	cases := []struct {
		name string
		err  error
	}{
		{"target held open by the game", errors.New("Access is denied.")},
		{"read-only target", os.ErrPermission},
		{"disk full", errors.New("no space left on device")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := publishFile
			t.Cleanup(func() { publishFile = original })
			publishFile = func(string, string) error { return tc.err }

			dest := filepath.Join(t.TempDir(), "held.jar")
			if err := os.WriteFile(dest, []byte(previous), 0644); err != nil {
				t.Fatal(err)
			}
			res := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadFile(context.Background(), srv.URL+"/held.jar", dest, int64(len(served)), nil)
			if res.Success {
				t.Fatal("a failed publish must not report success")
			}
			if !strings.Contains(res.Error, "publish") {
				t.Errorf("error = %q, want it to identify the publish step", res.Error)
			}
			if got, err := os.ReadFile(dest); err != nil || string(got) != previous {
				t.Errorf("old file was not preserved: %q (%v)", got, err)
			}
			if left := leftoverStaging(t, dest); len(left) != 0 {
				t.Errorf("staging file leaked after a publish failure: %v", left)
			}
		})
	}
}

func TestFabricAndForgeInstallersUseTheStagedPipeline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "profile/jar"):
			io.WriteString(w, "installer-body")
		case strings.Contains(r.URL.Path, "forge-installer"):
			w.Header().Set("Content-Length", "999")
			io.WriteString(w, "short")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewBMCLAPIServiceWithBaseURL(srv.URL)

	dir := t.TempDir()
	if res := svc.GetFabricInstaller(context.Background(), "1.99", "0.15.0", dir); !res.Success {
		t.Fatalf("GetFabricInstaller failed: %s", res.Error)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "fabric-loader-0.15.0.jar")); err != nil || string(got) != "installer-body" {
		t.Errorf("fabric installer content = %q (%v)", got, err)
	}
	if left := leftoverStaging(t, filepath.Join(dir, "fabric-loader-0.15.0.jar")); len(left) != 0 {
		t.Errorf("staging files survived the fabric installer download: %v", left)
	}

	// A truncated forge installer must fail loudly and leave nothing behind.
	forgeDir := t.TempDir()
	seam := filepath.Join(forgeDir, "forge-installer-47.2.0.jar")
	if err := os.WriteFile(seam, []byte("previous-installer"), 0644); err != nil {
		t.Fatal(err)
	}
	res := svc.DownloadForgeInstaller(context.Background(), "1.99", "47.2.0", forgeDir)
	if res.Success {
		t.Fatal("expected the truncated forge installer to fail")
	}
	if got, err := os.ReadFile(seam); err != nil || string(got) != "previous-installer" {
		t.Errorf("previous forge installer was damaged: %q (%v)", got, err)
	}
	if left := leftoverStaging(t, seam); len(left) != 0 {
		t.Errorf("staging files survived the forge failure: %v", left)
	}
}

func TestArtifactOnDiskRequiresRegularFileAndLength(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.jar")
	if err := os.WriteFile(good, []byte("12345"), 0644); err != nil {
		t.Fatal(err)
	}
	short := filepath.Join(dir, "short.jar")
	if err := os.WriteFile(short, []byte("12"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "dir.jar"), 0755); err != nil {
		t.Fatal(err)
	}

	bySize := fileVerify{size: 5}
	if !artifactOnDisk(good, bySize, false) {
		t.Error("matching regular file should be a cache hit")
	}
	if artifactOnDisk(short, bySize, false) {
		t.Error("a truncated leftover must not count as installed")
	}
	if artifactOnDisk(filepath.Join(dir, "dir.jar"), bySize, false) {
		t.Error("a directory must not count as installed")
	}
	if artifactOnDisk(filepath.Join(dir, "missing.jar"), bySize, false) {
		t.Error("a missing file must not count as installed")
	}

	// Hash authority only comes from the manifest; without a hash the file is
	// never judged corrupt on size alone.
	withHash := fileVerify{size: 5, sha1: wantSHA1("12345")}
	if !artifactOnDisk(good, withHash, true) {
		t.Error("hash match should be a cache hit")
	}
	if artifactOnDisk(good, fileVerify{size: 5, sha1: wantSHA1("other")}, true) {
		t.Error("hash mismatch must not be a cache hit")
	}
	if artifactOnDisk(filepath.Join(dir, "missing.jar"), fileVerify{}, false) {
		t.Error("an unknown entry still requires the file to exist")
	}
}
