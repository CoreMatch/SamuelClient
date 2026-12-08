package interop

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// samePath reports whether two spellings address the same location. Windows CI
// hands out the user profile in 8.3 short form (C:\Users\RUNNER~1) while the
// long form (C:\Users\runneradmin) is what path resolution returns, so exact
// string equality is not a valid test of "same directory" there: resolve
// reparse points, clean, and fold case (the Windows filesystem is
// case-insensitive). On Linux both operands are already the same clean string,
// so this behaves exactly like ==.
func samePath(got, want string) bool {
	if got == want {
		return true
	}
	norm := func(p string) string {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return filepath.Clean(p)
	}
	if norm(got) == norm(want) {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(norm(got), norm(want))
}

func TestDiscoveryRoundTrip(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())

	path, err := WriteDiscovery(AppReceiver, 39371, "tok-abc")
	if err != nil {
		t.Fatalf("WriteDiscovery: %v", err)
	}
	if filepath.Base(path) != AppReceiver+".json" {
		t.Errorf("discovery path = %q", path)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat discovery file: %v", err)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("stat discovery dir: %v", err)
	}
	// Windows has no POSIX permission bits: os.Chmod there only toggles the
	// read-only attribute, so 0600/0700 cannot round-trip and Stat reports
	// 0666/0777. The privacy intent is carried by the directory location and the
	// random token, both of which are asserted below on every platform.
	if runtime.GOOS != "windows" {
		if perm := fi.Mode().Perm(); perm != 0600 {
			t.Errorf("discovery file perms = %o, want 0600", perm)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0700 {
			t.Errorf("discovery dir perms = %o, want 0700", perm)
		}
	}

	doc, err := ReadDiscovery(AppReceiver)
	if err != nil {
		t.Fatalf("ReadDiscovery: %v", err)
	}
	if doc.App != AppReceiver || doc.Port != 39371 || doc.Token != "tok-abc" ||
		doc.ProtocolVersion != ProtocolVersion || doc.Pid != os.Getpid() {
		t.Errorf("discovery doc = %+v", doc)
	}

	RemoveDiscovery(AppReceiver)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("discovery file still present after removal (err=%v)", err)
	}
}

func TestDiscoveryFallsBackToHomeConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("HOME", home)
	// os.UserHomeDir consults USERPROFILE on Windows and ignores HOME, so without
	// this the fallback would resolve to the CI user profile instead of the home
	// directory this test is standing in for. It is inert on Unix.
	t.Setenv("USERPROFILE", home)

	dir, err := DiscoveryDir()
	if err != nil {
		t.Fatalf("DiscoveryDir: %v", err)
	}
	want := filepath.Join(home, ".config", "matchcore-interop")
	if !samePath(dir, want) {
		t.Errorf("DiscoveryDir = %q, want %q", dir, want)
	}
}

func TestPidAlive(t *testing.T) {
	if !PidAlive(os.Getpid()) {
		t.Error("own pid reported dead")
	}
	if PidAlive(0) || PidAlive(-5) {
		t.Error("non-positive pid reported alive")
	}
	// A pid that almost certainly does not exist on any sane system. The value is
	// odd, which Windows never assigns (its pids are multiples of 4), and far
	// above the range a fresh runner reaches.
	if PidAlive(1<<30 + 7) {
		t.Error("implausible pid reported alive")
	}
}

func TestNewTokenShape(t *testing.T) {
	tok, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if len(tok) != 64 {
		t.Errorf("token length = %d, want 64 hex chars", len(tok))
	}
	other, _ := NewToken()
	if tok == other {
		t.Error("two tokens are identical")
	}
}
