package session

import (
	"errors"
	"os"
	"path/filepath"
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
