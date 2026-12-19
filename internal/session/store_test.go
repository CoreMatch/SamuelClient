package session

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotationAndRevocation(t *testing.T) {
	s := Store{t.TempDir(), "issuer", "client"}
	a := Account{"player", "first", time.Now().Add(time.Hour), "family", "1"}
	if err := s.Login(a); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 2)
	for range 2 {
		go func() {
			result <- s.Rotate("1", func(old Account) (Account, error) {
				old.RefreshToken = "second"
				old.Generation = "2"
				return old, nil
			})
		}()
	}
	first, second := <-result, <-result
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrChanged) {
		t.Fatalf("concurrent rotations: %v, %v", first, second)
	}
	if err := s.Logout("1"); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	lost := errors.New("response lost")
	if err := s.Rotate("2", func(Account) (Account, error) { return Account{}, lost }); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if _, err := s.Current(); !errors.Is(err, ErrLoginRequired) {
		t.Fatal(err)
	}
	handles, err := s.Pending()
	if err != nil || len(handles) != 1 || handles[0] != "family" {
		t.Fatal("missing pending revocation")
	}
	a.Subject = "replacement"
	a.RevokeHandle = "replacement-family"
	if err := s.Login(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Acknowledge("family"); err != nil {
		t.Fatal(err)
	}
	current, err := s.Current()
	if err != nil || current.Subject != a.Subject {
		t.Fatal("replacement lost")
	}
	if err := s.Logout(a.Generation); err != nil {
		t.Fatal(err)
	}
	if err := s.Acknowledge(a.RevokeHandle); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.DataDir, "auth", "session.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("session file survived logout")
	}
}

func TestRejectInvalidSession(t *testing.T) {
	s := Store{t.TempDir(), "issuer", "client"}
	if _, err := s.Current(); !errors.Is(err, ErrLoginRequired) {
		t.Fatal(err)
	}
	file := filepath.Join(s.DataDir, "auth", "session.json")
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestMoveAndInterruptedRotation(t *testing.T) {
	root := t.TempDir()
	s := Store{filepath.Join(root, "portable"), "issuer", "client"}
	if err := os.Mkdir(s.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	a := Account{"player", "first", time.Now().Add(time.Hour), "family", "one"}
	if err := s.Login(a); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(root, "moved")
	if err := os.Rename(s.DataDir, moved); err != nil {
		t.Fatal(err)
	}
	s.DataDir = moved
	if got, err := s.Current(); err != nil || got.RefreshToken != a.RefreshToken {
		t.Fatal("move lost session")
	}
	wrong := s
	wrong.Issuer = "another issuer"
	if _, err := wrong.Current(); err != ErrInvalid {
		t.Fatal("trusted another issuer")
	}
	if err := s.Rotate("one", func(Account) (Account, error) { return Account{}, errUnsent }); err != errUnsent {
		t.Fatal(err)
	}
	// Simulate process loss after the durable precommit but before receiving a reply.
	interrupted := false
	func() {
		defer func() {
			if recover() == "power loss" {
				interrupted = true
			}
		}()
		_ = s.Rotate("one", func(Account) (Account, error) { panic("power loss") })
	}()
	if !interrupted {
		t.Fatal("unsent generation was not restored")
	}
	if _, err := s.Current(); err != ErrLoginRequired {
		t.Fatal("replayed interrupted generation")
	}
	pending, err := s.Pending()
	if err != nil || len(pending) != 1 || pending[0] != a.RevokeHandle {
		t.Fatal("lost revocation handle")
	}
}

func TestFailedLogoutRemainsBlockedUntilCleanup(t *testing.T) {
	c := New(t.TempDir())
	c.store.Issuer = "http://127.0.0.1:1"
	a := Account{"player", "first", time.Now().Add(time.Hour), "family", "one"}
	if err := c.store.Login(a); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.store.DataDir, "auth", "session.lock")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := c.Logout(t.Context()); err != errCleanup {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Subject(); err != errCleanup {
		t.Fatal("reopened failed logout")
	}
	if err := c.RetryRevocations(t.Context()); err == nil {
		t.Fatal("expected offline revocation")
	}
	if _, err := c.Subject(); err != ErrLoginRequired {
		t.Fatal("restored old user")
	}
	data, err := os.ReadFile(filepath.Join(c.store.DataDir, "auth", "session.json"))
	if err != nil || strings.Contains(string(data), "first") || !strings.Contains(string(data), "family") {
		t.Fatal("offline logout must retain only the revoke handle")
	}
}

func TestProcessDeathDuringRotation(t *testing.T) {
	if dir := os.Getenv("SC_ROTATION_TEST_DIR"); dir != "" {
		s := New(dir).store
		err := s.Rotate("1", func(old Account) (Account, error) {
			if os.Getenv("SC_ROTATION_PHASE") == "before" {
				os.Exit(42)
			}
			old.Generation = "2"
			old.RefreshToken = "next"
			return old, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(42)
	}
	for _, phase := range []string{"before", "after"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			s := New(dir).store
			if err := s.Login(Account{"owner", "first", time.Now().Add(time.Hour), "family", "1"}); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestProcessDeathDuringRotation$")
			cmd.Env = append(os.Environ(), "SC_ROTATION_TEST_DIR="+dir, "SC_ROTATION_PHASE="+phase)
			out, err := cmd.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 42 {
				t.Fatalf("child: %v %s", err, out)
			}
			current, err := s.Current()
			if phase == "before" {
				if err != ErrLoginRequired {
					t.Fatal("retired token survived crash")
				}
				if handles, err := s.Pending(); err != nil || len(handles) != 1 || handles[0] != "family" {
					t.Fatal("missing revocation")
				}
			} else if err != nil || current.RefreshToken != "next" {
				t.Fatal("lost replacement")
			}
		})
	}
}
