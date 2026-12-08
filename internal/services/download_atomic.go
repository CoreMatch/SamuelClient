package services

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"HRPMLW/internal/models"
)

// downloadTempPattern prefixes the staging files the download pipeline writes
// next to their final name. Keeping the temp file on the same volume is what
// makes the publish step an atomic rename instead of a copy.
const downloadTempPattern = ".samuel-dl-*"

// publishFile replaces dest with the verified temp file. It is a package-level
// seam so the tests can inject the Windows conditions that make a rename fail
// (target held open by another process, read-only target) without a Windows
// runner; production always uses the platform rename.
var publishFile = os.Rename

// fileVerify records the trustworthy facts a manifest gives about one artifact.
// A zero field means "the manifest does not say", never "any value is fine".
type fileVerify struct {
	size int64
	sha1 string
}

// hasLength reports whether the manifest pins an exact byte length.
func (v fileVerify) hasLength() bool { return v.size > 0 }

// hasHash reports whether the manifest pins a SHA-1 we are allowed to judge a
// file against. Only hashes that came from the installed recipe or from the
// content-addressed asset index qualify.
func (v fileVerify) hasHash() bool { return len(v.sha1) == 40 }

// stageStream streams body into an exclusive file inside dir and verifies it,
// but does not publish it: the caller owns the returned path and must either
// publishStaged it or remove it. Any failure removes the staging file and
// returns an error, so a partial transfer can never be mistaken for an artifact.
func stageStream(ctx context.Context, body io.Reader, contentLength int64, dir, pattern string, verify fileVerify, progress func(downloaded, total int64)) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrInstallCancelled, err)
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", 0, fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", 0, fmt.Errorf("create staging file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()

	var want int64 = verify.size
	if want <= 0 && contentLength > 0 {
		want = contentLength
	}

	hasher := sha1.New()
	buf := make([]byte, 32*1024)
	var written int64
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			if _, writeErr := tmp.Write(buf[:n]); writeErr != nil {
				tmp.Close()
				_ = os.Remove(tmpPath)
				return "", written, fmt.Errorf("write %s: %w", tmpPath, writeErr)
			}
			if verify.hasHash() {
				hasher.Write(buf[:n])
			}
			written += int64(n)
			if progress != nil {
				progress(written, want)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			tmp.Close()
			_ = os.Remove(tmpPath)
			return "", written, cancelled(ctx, fmt.Errorf("read stream: %w", readErr))
		}
	}

	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", written, fmt.Errorf("close %s: %w", tmpPath, err)
	}
	if err := ctx.Err(); err != nil {
		_ = os.Remove(tmpPath)
		return "", written, fmt.Errorf("%w: %v", ErrInstallCancelled, err)
	}
	if want > 0 && written != want {
		_ = os.Remove(tmpPath)
		return "", written, fmt.Errorf("incomplete transfer: expected %d bytes, received %d", want, written)
	}
	if verify.hasHash() {
		if got := hex.EncodeToString(hasher.Sum(nil)); got != verify.sha1 {
			_ = os.Remove(tmpPath)
			return "", written, fmt.Errorf("sha1 mismatch: manifest expects %s, received %s", verify.sha1, got)
		}
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		_ = os.Remove(tmpPath)
		return "", written, fmt.Errorf("chmod %s: %w", tmpPath, err)
	}
	return tmpPath, written, nil
}

// publishStaged moves a verified staging file onto its final name with a single
// rename. The final path is therefore never observed half-written, and a failure
// (Windows reports a sharing violation while the game still maps the old file)
// leaves the previous bytes in place and removes the staging file. There is
// deliberately no delete-then-rename fallback: it would destroy the old file.
func publishStaged(tmpPath, destPath string) error {
	if tmpPath == "" {
		return errors.New("nothing staged to publish")
	}
	if err := publishFile(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("publish %s: %w (existing file left unchanged)", destPath, err)
	}
	return nil
}

// writeVerifiedStream streams body straight onto destPath through the staging
// and publish steps described above.
func writeVerifiedStream(ctx context.Context, body io.Reader, contentLength int64, destPath string, verify fileVerify, progress func(downloaded, total int64)) (int64, error) {
	tmpPath, written, err := stageStream(ctx, body, contentLength, filepath.Dir(destPath), downloadTempPattern, verify, progress)
	if err != nil {
		return written, err
	}
	if err := publishStaged(tmpPath, destPath); err != nil {
		return written, err
	}
	return written, nil
}

// downloadToFile performs one GET and hands the body to writeVerifiedStream, so
// every artifact this launcher installs goes through the same staging,
// verification and atomic publish pipeline.
func (b *BMCLAPIService) downloadToFile(ctx context.Context, url, destPath string, verify fileVerify, progress func(downloaded, total int64)) *models.ApiResponse {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	written, err := writeVerifiedStream(ctx, resp.Body, resp.ContentLength, destPath, verify, progress)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	recordArtifact(ctx, ArtifactReceipt{
		Path:   destPath,
		Name:   filepath.Base(destPath),
		Size:   written,
		Hash:   verify.sha1,
		Action: ArtifactDownloaded,
	})
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"path": destPath,
		"size": written,
	}}
}

// downloadToStaging performs one GET and hands back the verified bytes in a
// staging file the caller must publish or remove. It exists for inputs that are
// never published under their own name, such as a natives archive that is only
// extracted; the transfer still gets the same length, hash and cancellation
// checks as any artifact download.
func (b *BMCLAPIService) downloadToStaging(ctx context.Context, url, dir, pattern string, verify fileVerify) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return "", cancelled(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmpPath, _, err := stageStream(ctx, resp.Body, resp.ContentLength, dir, pattern, verify, nil)
	return tmpPath, cancelled(ctx, err)
}

// DownloadFileVerified downloads one artifact described by a manifest entry and
// enforces the length and SHA-1 that entry declares. It is the strict variant of
// DownloadFile used where a trustworthy hash exists.
func (b *BMCLAPIService) DownloadFileVerified(ctx context.Context, url, destPath string, artifact BMCLArtifact, progress func(downloaded, total int64)) *models.ApiResponse {
	return b.downloadToFile(ctx, url, destPath, fileVerify{size: artifact.Size, sha1: artifact.SHA1}, progress)
}

// aggregateFailures turns the per-file failures of one stage into a single
// message that names every affected artifact. Reporting only the last failure
// let a stage that dropped twelve libraries out of thirteen read as a small
// problem, and a task that downloaded nothing could still look successful.
func aggregateFailures(kind string, failures []string) string {
	switch len(failures) {
	case 0:
		return ""
	case 1:
		return failures[0]
	default:
		return fmt.Sprintf("%d %s artifacts failed: %s", len(failures), kind, strings.Join(failures, "; "))
	}
}

// sha1OfFile hashes a file on disk. Callers use it to decide whether an existing
// artifact matches the manifest before trusting or replacing it.
func sha1OfFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// artifactOnDisk reports whether path already satisfies a manifest entry.
//
// A cache hit at minimum requires a regular file whose length matches the size
// the manifest records, so a leftover truncated or directory-shaped artifact can
// never be counted as installed. When hashRequired is set — which is what an
// explicit repair does — the SHA-1 is compared too, because "the name exists" is
// not evidence that the bytes are right. An entry with neither size nor hash can
// only ever prove existence.
func artifactOnDisk(path string, verify fileVerify, hashRequired bool) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if verify.hasLength() && info.Size() != verify.size {
		return false
	}
	if verify.hasHash() && (hashRequired || !verify.hasLength()) {
		got, err := sha1OfFile(path)
		return err == nil && got == verify.sha1
	}
	return true
}
