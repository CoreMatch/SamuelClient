package database

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadOnlyInstallation(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses mode bits")
	}
	install, home := t.TempDir(), t.TempDir()
	defer os.Chmod(install, 0700)
	if err := os.Chmod(install, 0500); err != nil {
		t.Fatal(err)
	}
	if chooseDataDir(filepath.Join(install, "SamuelClient"), home) != home {
		t.Fatal("did not use per-user directory")
	}
}
