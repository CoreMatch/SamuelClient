// Package session manages the launcher's single Armorial authorization.
package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

var (
	errUnsent        = errors.New("cannot connect to Armorial Core")
	ErrLoginRequired = errors.New("sign in to SamuelClient")
	ErrChanged       = errors.New("the SamuelClient account changed")
	ErrInvalid       = errors.New("invalid local session file")
)

type Account struct {
	Subject      string    `json:"subject"`
	RefreshToken string    `json:"refresh_token"`
	RefreshUntil time.Time `json:"refresh_until"`
	RevokeHandle string    `json:"revoke_handle"`
	Generation   string    `json:"generation"`
}

type record struct {
	Version int      `json:"version"`
	Issuer  string   `json:"issuer"`
	Client  string   `json:"client_id"`
	Active  *Account `json:"active,omitempty"`
	Pending []string `json:"pending_revocations,omitempty"`
}

type Store struct {
	DataDir  string
	Issuer   string
	ClientID string
}

func valid(a Account) bool {
	return a.Subject != "" && a.RefreshToken != "" && !a.RefreshUntil.IsZero() && a.RevokeHandle != "" && a.Generation != ""
}

func (s Store) locked(fn func(*record, func() error) error) error {
	dir := filepath.Join(s.DataDir, "auth")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := private(dir, true); err != nil {
		return err
	}
	path := filepath.Join(dir, "session.json")
	lockPath := filepath.Join(dir, "session.lock")
	if err := checkFile(lockPath); err != nil {
		return err
	}
	lock, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = lockExclusive(lock); err != nil {
		return err
	}
	// The stable lock excludes all active writers. Only discard our regular,
	// private remnants, never import a partial rotation.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if ok, _ := filepath.Match(".session-[0-9]*", entry.Name()); !ok {
			continue
		}
		tmp := filepath.Join(dir, entry.Name())
		if private(tmp, false) == nil {
			if err = os.Remove(tmp); err != nil {
				return err
			}
		}
	}
	if err = checkFile(path); err != nil {
		return err
	}
	state := record{Version: 1, Issuer: s.Issuer, Client: s.ClientID}
	data, err := os.ReadFile(path)
	if err == nil {
		var saved record
		if json.Unmarshal(data, &saved) != nil || saved.Version != 1 || saved.Issuer != s.Issuer || saved.Client != s.ClientID || (saved.Active != nil && !valid(*saved.Active)) {
			return ErrInvalid
		}
		state = saved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fn(&state, func() error { return write(path, state) })
}

func checkFile(path string) error {
	err := private(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func write(path string, r record) error {
	dir := filepath.Dir(path)
	if r.Active == nil && len(r.Pending) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return syncDir(dir)
	}
	f, err := os.CreateTemp(dir, ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func (s Store) Login(a Account) error {
	if !valid(a) {
		return ErrInvalid
	}
	return s.locked(func(r *record, save func() error) error {
		if r.Active != nil || slices.Contains(r.Pending, a.RevokeHandle) {
			return ErrChanged
		}
		r.Active = &a
		return save()
	})
}

func (s Store) Current() (Account, error) {
	var active Account
	err := s.locked(func(r *record, _ func() error) error {
		if r.Active == nil {
			return ErrLoginRequired
		}
		active = *r.Active
		return nil
	})
	return active, err
}

// Retire the current secret durably before submitting it. After a crash the
// only surviving authority is a revocation handle, never a replayable token.
func (s Store) Rotate(generation string, exchange func(Account) (Account, error)) error {
	return s.locked(func(r *record, save func() error) error {
		if r.Active == nil {
			return ErrLoginRequired
		}
		if r.Active.Generation != generation {
			return ErrChanged
		}
		old := *r.Active
		r.retire()
		if err := save(); err != nil {
			return err
		}
		if !time.Now().Before(old.RefreshUntil) {
			return ErrLoginRequired
		}
		next, err := exchange(old)
		if errors.Is(err, errUnsent) {
			r.Active = &old
			r.Pending = r.Pending[:len(r.Pending)-1]
			if restoreErr := save(); restoreErr != nil {
				return restoreErr
			}
		}
		if err != nil {
			return err
		}
		if !valid(next) || next.Subject != old.Subject || next.RevokeHandle != old.RevokeHandle || next.Generation == old.Generation || next.RefreshToken == old.RefreshToken {
			return ErrInvalid
		}
		r.Active = &next
		r.Pending = r.Pending[:len(r.Pending)-1]
		return save()
	})
}

func (r *record) retire() {
	r.Pending = append(r.Pending, r.Active.RevokeHandle)
	r.Active = nil
}

func (s Store) Logout(generation string) error {
	return s.locked(func(r *record, save func() error) error {
		if r.Active == nil {
			return nil
		}
		if r.Active.Generation != generation {
			return ErrChanged
		}
		r.retire()
		return save()
	})
}

func (s Store) Pending() ([]string, error) {
	var pending []string
	err := s.locked(func(r *record, _ func() error) error {
		pending = r.Pending
		return nil
	})
	return pending, err
}

func (s Store) Acknowledge(handle string) error {
	return s.locked(func(r *record, save func() error) error {
		if i := slices.Index(r.Pending, handle); i >= 0 {
			r.Pending = slices.Delete(r.Pending, i, i+1)
			return save()
		}
		return nil
	})
}
