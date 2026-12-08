package services

// Isolated instance roots (spec 0012 §6.1). An instance created through the
// library lives in its own folder under DataDir()/instances, beside the managed
// pack folders (which keep the "pack-" prefix) but never inside a shared
// .minecraft root. Registration uses AddGameDir only, so the default install
// destination is left untouched.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	"HRPMLW/internal/database"
)

const (
	// instanceMarker is the launcher-owned metadata file inside an isolated
	// instance root. It carries the display name, which is deliberately not
	// encoded verbatim in the folder path.
	instanceMarker = ".samuel-instance.json"
	// instanceDirPrefix keeps created instances distinguishable from managed
	// packs ("pack-") and from staging folders (".instance-*.copy-"/".import-").
	instanceDirPrefix = "instance-"
	// maxInstanceName and maxInstanceDirLen bound user-visible and on-disk
	// lengths; the directory cap keeps <root>/<dir>/versions/<id>/<id>.jar
	// inside the Windows MAX_PATH budget even for a deep launcher install.
	maxInstanceName   = 80
	maxInstanceDirLen = 96
	// maxWindowsPath is the classic Windows path budget; the effective limit
	// with \\?\ long-path support is far larger, so this only guards against
	// the common case where a portable install already sits deep on disk.
	maxWindowsPath = 260
)

// instanceFolder is the shape every generated instance root must keep: one
// ASCII path segment, prefixed, with no separator and no traversal.
var instanceFolder = regexp.MustCompile(`^instance-[a-z0-9][a-z0-9._-]{0,95}$`)

// dotRun matches the dot sequences that must never reach a folder name.
var dotRun = regexp.MustCompile(`\.{2,}`)

// InstancesParent is the launcher-managed root holding isolated instances and
// their staging folders.
func InstancesParent() (string, error) {
	return filepath.Abs(filepath.Join(database.DataDir(), "instances"))
}

// onWindows is a seam so the platform-specific branches below (case-insensitive
// name collisions, path length budget, reparse points) can be unit tested on a
// Linux host. Production reads the real GOOS.
var onWindows = func() bool { return runtime.GOOS == "windows" }

// InstanceName validates and normalizes a display name (spec 0012 §6.1):
// trimmed, 1-80 characters, no control characters or path separators. The name
// is presentation metadata only; it never becomes a path component verbatim.
func InstanceName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("instance name is required")
	}
	if len([]rune(name)) > maxInstanceName {
		return "", fmt.Errorf("instance name must be at most %d characters", maxInstanceName)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", errors.New("instance name cannot contain control characters")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errors.New("instance name cannot contain path separators")
	}
	return name, nil
}

// normalizeLoaderKind maps the accepted loader spellings to the three ids the
// instance metadata and naming scheme use.
func normalizeLoaderKind(loader string) string {
	switch strings.ToLower(strings.TrimSpace(loader)) {
	case "", "vanilla", "none", "original":
		return "vanilla"
	case "fabric", "fabric-loader", "fabric_loader":
		return "fabric"
	case "forge":
		return "forge"
	}
	return ""
}

// DeriveInstanceDirName returns the folder base name for a new instance under
// the instances root. The name is display-only: the folder is always
// `instance-<opaque-id>` derived from a random token, so no user text ever
// reaches a path (knowledge/0012 §6.1). `taken` reports names that are already
// used (on disk or registered) and the caller supplies a Windows-aware
// implementation, so identical names and versions always produce two distinct,
// case-safe roots.
func DeriveInstanceDirName(mcVersion, loader, name string, taken func(string) bool) (string, error) {
	if !packVersion.MatchString(strings.TrimSpace(mcVersion)) {
		return "", fmt.Errorf("invalid Minecraft version %q", mcVersion)
	}
	if kind := normalizeLoaderKind(loader); kind == "" {
		return "", fmt.Errorf("unsupported loader %q", loader)
	}
	if _, err := InstanceName(name); err != nil {
		return "", err
	}
	for i := 0; i < 16; i++ {
		candidate := instanceDirPrefix + newToken()
		if taken == nil || !taken(candidate) {
			return candidate, nil
		}
	}
	// The token space never realistically saturates; fail loudly rather than
	// publish a colliding root.
	return "", errors.New("could not allocate an instance folder name")
}

// newToken returns a short random hex token used for staging and opaque names.
func newToken() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprint(os.Getpid(), os.TempDir())))
		return hex.EncodeToString(sum[:])[:6]
	}
	return hex.EncodeToString(buf)
}

// instanceNameTaken builds the collision test for the instances root: an exact
// or (on Windows) case-folded name that already exists on disk, or that is
// already a registered game root, counts as taken.
func instanceNameTaken(parent string, registered map[string]bool) func(string) bool {
	return func(name string) bool {
		if _, err := os.Lstat(filepath.Join(parent, name)); err == nil {
			return true
		}
		if onWindows() {
			if entries, err := os.ReadDir(parent); err == nil {
				for _, entry := range entries {
					if strings.EqualFold(entry.Name(), name) {
						return true
					}
				}
			}
			for path := range registered {
				if strings.EqualFold(filepath.Base(path), name) {
					return true
				}
			}
			return false
		}
		return registered[name]
	}
}

// checkInstancePathLength rejects a destination whose full path exceeds the
// Windows budget, before any bytes are written (spec 0012 §6.2 platform rule).
func checkInstancePathLength(path string) error {
	if onWindows() && len(path) > maxWindowsPath {
		return fmt.Errorf("instance path is %d characters, over the %d character Windows limit: %s",
			len(path), maxWindowsPath, filepath.Base(path))
	}
	return nil
}
