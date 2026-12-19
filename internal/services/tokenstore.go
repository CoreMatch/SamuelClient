package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// TokenPair is the secret payload stored per account. Microsoft-login
// accounts additionally carry the MSA refresh token (90-day rolling, equal to
// account control — ADR-0007 §5); HRPAuth-only accounts leave it empty.
type TokenPair struct {
	Profile         string `json:"profile,omitempty"`
	Username        string `json:"username,omitempty"`
	AccessToken     string `json:"accessToken"`
	ClientToken     string `json:"clientToken"`
	MSARefreshToken string `json:"msaRefreshToken,omitempty"`
}

type TokenStore interface {
	RemoveLegacy([]string) error
	Set(accountID string, pair TokenPair) error
	Get(accountID string) (TokenPair, error)
	Delete(accountID string) error
}

// ErrTokenNotFound distinguishes a missing entry from a broken backend so the
// frontend can ask for re-login instead of showing a storage error.
var ErrTokenNotFound = errors.New("token entry not found")

type FileTokenStore struct {
	path string
	mu   sync.Mutex
}

func NewFileTokenStore(path string) *FileTokenStore {
	return &FileTokenStore{path: path}
}

func (f *FileTokenStore) load() (map[string]TokenPair, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]TokenPair{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	var entries map[string]TokenPair
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("parse token file: %w", err)
	}
	return entries, nil
}

func (f *FileTokenStore) store(entries any) error {
	payload, err := json.Marshal(entries)
	if err != nil {
		return fmt.Errorf("marshal token file: %w", err)
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create token dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".tokens-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp token file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename succeeded
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		return fmt.Errorf("write token file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close token file: %w", err)
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		return fmt.Errorf("chmod token file: %w", err)
	}
	if err := os.Rename(tmpName, f.path); err != nil {
		return fmt.Errorf("install token file: %w", err)
	}
	return nil
}

func (f *FileTokenStore) Set(accountID string, pair TokenPair) error {
	if accountID == "" {
		return errors.New("account id is required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	entries, err := f.load()
	if err != nil {
		return err
	}
	entries[accountID] = pair
	return f.store(entries)
}

func (f *FileTokenStore) Get(accountID string) (TokenPair, error) {
	if accountID == "" {
		return TokenPair{}, errors.New("account id is required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	entries, err := f.load()
	if err != nil {
		return TokenPair{}, err
	}
	pair, ok := entries[accountID]
	if !ok {
		return TokenPair{}, ErrTokenNotFound
	}
	return pair, nil
}

func (f *FileTokenStore) Delete(accountID string) error {
	if accountID == "" {
		return errors.New("account id is required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	entries, err := f.load()
	if err != nil {
		return err
	}
	if _, ok := entries[accountID]; !ok {
		return nil
	}
	delete(entries, accountID)
	return f.store(entries)
}

// RemoveLegacy removes only IDs classified as old Armorial logins. Preserve
// opaque records from other clients and any Microsoft refresh credentials.
func (f *FileTokenStore) RemoveLegacy(ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var entries map[string]json.RawMessage
	if err = json.Unmarshal(data, &entries); err != nil {
		return err
	}
	changed := false
	for _, id := range ids {
		raw, ok := entries[id]
		if !ok || id == "" {
			continue
		}
		var pair TokenPair
		if json.Unmarshal(raw, &pair) != nil || pair.MSARefreshToken != "" {
			continue
		}
		delete(entries, id)
		changed = true
	}
	if changed {
		return f.store(entries)
	}
	return nil
}
