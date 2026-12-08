package services

// opendir_test.go covers the guarded "open folder" capability (spec 0012 §5.4):
// a row-scoped open must target exactly the clicked root (A1) and must refuse
// anything that is not a registered, existing, safely-formed game root (A5).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFileOpen replaces the file-manager seam, recording every path argument.
func fakeFileOpen(t *testing.T, fn func(dir string) error) *[]string {
	t.Helper()
	original := OpenFileManager
	var calls []string
	OpenFileManager = func(dir string) error {
		calls = append(calls, dir)
		if fn != nil {
			return fn(dir)
		}
		return nil
	}
	t.Cleanup(func() { OpenFileManager = original })
	return &calls
}

// A1: with the same version id present in two roots, opening one row hands the
// file manager exactly that root and nothing else.
func TestA1OpenGameDirTargetsTheClickedRoot(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	root := t.TempDir()
	swapDataDir(t, root)

	first := makeGameDir(t, root, "folder-a", "1.99")
	second := makeGameDir(t, root, "folder-b", "1.99")
	svc := NewLauncherService()
	registerRoots(t, svc, first, second)

	calls := fakeFileOpen(t, nil)
	if res := svc.OpenGameDir(second); !res.Success {
		t.Fatalf("OpenGameDir(registered root) failed: %s", res.Error)
	}
	if len(*calls) != 1 || (*calls)[0] != second {
		t.Fatalf("file manager received %v, want exactly [%s]", *calls, second)
	}
}

// A5: "open folder" only accepts a registered, existing, absolute game root and
// never runs a shell.
func TestA5OpenGameDirRejectsUnregisteredAndUnsafePaths(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	root := t.TempDir()
	swapDataDir(t, root)
	registered := makeGameDir(t, root, ".minecraft", "1.20")
	elsewhere := makeGameDir(t, root, "elsewhere", "1.20")
	missing := filepath.Join(root, "not-on-disk")

	svc := NewLauncherService()
	registerRoots(t, svc, registered)
	calls := fakeFileOpen(t, nil)

	for _, tc := range []struct{ name, dir string }{
		{"relative path", "versions/1.20"},
		{"dot-dot escape", filepath.Join(registered, "..", "elsewhere")},
		{"unregistered folder", elsewhere},
		{"missing folder", missing},
		{"shell chaining", registered + "; touch " + filepath.Join(root, "pwned")},
		{"command substitution", "$(touch " + filepath.Join(root, "pwned2") + ")"},
		{"pipe and background", registered + " | cat &"},
		{"newline injection", registered + "\n/etc"},
		{"backtick substitution", registered + "; `touch pwned3`"},
		{"output redirect", registered + " > pwned4"},
		{"input redirect", registered + " < /etc/passwd"},
	} {
		res := svc.OpenGameDir(tc.dir)
		if res.Success {
			t.Errorf("%s: OpenGameDir(%q) must fail", tc.name, tc.dir)
		}
		if res.Error == "" {
			t.Errorf("%s: OpenGameDir(%q) must report a readable error", tc.name, tc.dir)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("rejected paths must never reach the file manager, got %v", *calls)
	}
	for _, name := range []string{"pwned", "pwned2", "pwned3", "pwned4"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Fatalf("%s: the launcher must not evaluate shell metacharacters", name)
		}
	}

	// A registered, existing root opens with the exact normalized path.
	res := svc.OpenGameDir(registered + string(filepath.Separator))
	if !res.Success {
		t.Fatalf("OpenGameDir(trailing separator) failed: %s", res.Error)
	}
	if len(*calls) != 1 || (*calls)[0] != registered {
		t.Fatalf("file manager received %v, want exactly [%s]", *calls, registered)
	}
	if data, ok := res.Data.(map[string]interface{}); !ok || data["path"] != registered || data["opened"] != true {
		t.Fatalf("success payload = %+v, want the resolved path", res.Data)
	}

	// When the platform has no file manager, the error stays readable and the
	// path is still returned for copy-and-paste.
	calls = fakeFileOpen(t, func(string) error { return errors.New("no file manager handler (xdg-open) is available") })
	res = svc.OpenGameDir(registered)
	if res.Success {
		t.Fatal("a failing file manager backend must be reported as a failure")
	}
	if !strings.Contains(res.Error, "xdg-open") {
		t.Errorf("error = %q, want it to name the missing backend", res.Error)
	}
	if data, ok := res.Data.(map[string]interface{}); !ok || data["path"] != registered || data["opened"] != false {
		t.Fatalf("failure payload = %+v, want the copyable path with opened=false", res.Data)
	}
	if len(*calls) != 1 {
		t.Fatalf("the fallback path must still attempt one open, got %v", *calls)
	}
}
