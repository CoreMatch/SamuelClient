package services

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFileTokenStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	store := NewFileTokenStore(path)

	want := TokenPair{AccessToken: "access-1", ClientToken: "client-1", MSARefreshToken: "msa-1"}
	if err := store.Set("acc-1", want); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := store.Get("acc-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != want {
		t.Fatalf("Get = %+v, want %+v", got, want)
	}

	// The file must be owner-only: it holds session secrets.
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat token file: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != 0600 {
			t.Errorf("token file mode = %o, want 0600", perm)
		}
	}

	// Overwrite replaces the pair (login refresh path).
	want2 := TokenPair{AccessToken: "access-2", ClientToken: "client-2"}
	if err := store.Set("acc-1", want2); err != nil {
		t.Fatalf("Set overwrite: %v", err)
	}
	if got, err = store.Get("acc-1"); err != nil || got != want2 {
		t.Fatalf("Get after overwrite = %+v err=%v, want %+v", got, err, want2)
	}

	if err := store.Delete("acc-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get("acc-1"); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrTokenNotFound", err)
	}
	if err := store.Delete("acc-1"); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
}

func TestFileTokenStoreRejectsEmptyID(t *testing.T) {
	store := NewFileTokenStore(filepath.Join(t.TempDir(), "tokens.json"))

	if err := store.Set("", TokenPair{}); err == nil {
		t.Fatal("Set with empty id accepted")
	}
	if _, err := store.Get(""); err == nil {
		t.Fatal("Get with empty id accepted")
	}
	if err := store.Delete(""); err == nil {
		t.Fatal("Delete with empty id accepted")
	}
}

func TestFileTokenStoreCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(path, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	store := NewFileTokenStore(path)
	if _, err := store.Get("acc-1"); err == nil || errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("Get on corrupt file = %v, want a parse error", err)
	}
}

func TestLegacyPurge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	f := NewFileTokenStore(path)
	if err := os.WriteFile(path, []byte(`{"a":{"accessToken":"old"},"b":{"clientToken":"old"},"ms":{"msaRefreshToken":"keep"},"other":{"custom":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.RemoveLegacy([]string{"a", "ms", "b"}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != `{"ms":{"msaRefreshToken":"keep"},"other":{"custom":true}}` {
			t.Fatal("migration failed", err)
		}
	}
}
