package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRejectUnsafeSessionStorage(t *testing.T) {
	s := Store{t.TempDir(), "issuer", "client"}
	account := Account{"player", "first", time.Now().Add(time.Hour), "family", "one"}
	if err := s.Login(account); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(s.DataDir, "auth")
	file := filepath.Join(auth, "session.json")
	for path, mode := range map[string]os.FileMode{auth: 0700, file: 0600, filepath.Join(auth, "session.lock"): 0600} {
		stat, err := os.Stat(path)
		if err != nil || stat.Mode().Perm() != mode {
			t.Fatal("incorrect session permissions", path)
		}
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(); err != os.ErrPermission {
		t.Fatal("accepted public session file")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	copy := filepath.Join(s.DataDir, "other")
	if err := os.Link(file, copy); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(); err != os.ErrPermission {
		t.Fatal("accepted hard link")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(copy, file); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(); err != os.ErrPermission {
		t.Fatal("accepted symlink")
	}
}
