// Package snapshot stores owner-scoped Minecraft presentation snapshots used
// only during a confirmed Armorial Core connection outage. A snapshot carries
// presentation data (name, model, skin and cape) and never credentials or
// online authority.
package snapshot

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const recordVersion = 1

var (
	componentPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	profilePattern   = regexp.MustCompile(`^[a-f0-9]{32}$`)
	ErrNotFound      = errors.New("no offline snapshot for this profile")
	ErrIncomplete    = errors.New("offline snapshot is incomplete")
)

// Texture describes one cached appearance asset.
type Texture struct {
	Hash   string `json:"hash"`
	File   string `json:"file"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Record is the committed snapshot metadata for one profile.
type Record struct {
	Version    int       `json:"version"`
	Issuer     string    `json:"issuer"`
	Owner      string    `json:"owner"`
	Game       string    `json:"game"`
	ProfileID  string    `json:"profile_id"`
	Name       string    `json:"name"`
	Model      string    `json:"model"`
	Family     string    `json:"family"`
	Generation string    `json:"generation"`
	Skin       *Texture  `json:"skin,omitempty"`
	Cape       *Texture  `json:"cape,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Snapshot is a validated record together with its cached asset bytes.
type Snapshot struct {
	Record
	SkinData []byte
	CapeData []byte
}

// Store keeps snapshots under a private data directory.
type Store struct {
	Dir string
}

func (s Store) gameDir(issuer, owner, game string) (string, error) {
	if !componentPattern.MatchString(owner) || !componentPattern.MatchString(game) || issuer == "" {
		return "", ErrIncomplete
	}
	sum := sha256.Sum256([]byte(issuer))
	return filepath.Join(s.Dir, game, hex.EncodeToString(sum[:8]), owner), nil
}

func (s Store) profileDir(issuer, owner, game, profileID string) (string, error) {
	if !profilePattern.MatchString(profileID) {
		return "", ErrIncomplete
	}
	base, err := s.gameDir(issuer, owner, game)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, profileID), nil
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	if err := os.Chmod(path, 0700); err != nil {
		return err
	}
	return nil
}

func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func syncDir(path string) {
	if d, err := os.Open(path); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Save publishes one complete revision atomically and replaces the current
// pointer only after every file is durable.
func (s Store) Save(rec Record, skin, cape []byte) error {
	if rec.Issuer == "" || !componentPattern.MatchString(rec.Owner) || !componentPattern.MatchString(rec.Game) ||
		!profilePattern.MatchString(rec.ProfileID) || rec.Name == "" || len(rec.Name) > 32 ||
		(rec.Model != "" && rec.Model != "default" && rec.Model != "slim") || rec.Family == "" || rec.Generation == "" {
		return ErrIncomplete
	}
	profileDir, err := s.profileDir(rec.Issuer, rec.Owner, rec.Game, rec.ProfileID)
	if err != nil {
		return err
	}
	revisions := filepath.Join(profileDir, "revisions")
	if err := privateDir(revisions); err != nil {
		return err
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	revID := fmt.Sprintf("%d-%s", time.Now().UnixNano(), hex.EncodeToString(nonce[:]))
	revDir := filepath.Join(revisions, revID)
	tmpDir, err := os.MkdirTemp(revisions, ".tmp-*")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	if err := os.Chmod(tmpDir, 0700); err != nil {
		return err
	}
	rec.Version = recordVersion
	rec.UpdatedAt = time.Now().UTC()
	if skin != nil {
		rec.Skin = textureMeta("skin.png", skin)
		if err := writeFile(filepath.Join(tmpDir, "skin.png"), skin); err != nil {
			return err
		}
	} else {
		rec.Skin = nil
	}
	if cape != nil {
		rec.Cape = textureMeta("cape.png", cape)
		if err := writeFile(filepath.Join(tmpDir, "cape.png"), cape); err != nil {
			return err
		}
	} else {
		rec.Cape = nil
	}
	encoded, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(tmpDir, "record.json"), encoded); err != nil {
		return err
	}
	if err := os.Rename(tmpDir, revDir); err != nil {
		return err
	}
	cleanup = false
	syncDir(revisions)
	if err := writeFile(filepath.Join(profileDir, "current"), []byte(revID)); err != nil {
		return err
	}
	syncDir(profileDir)
	// Older revisions are no longer referenced; remove them best-effort.
	entries, _ := os.ReadDir(revisions)
	for _, entry := range entries {
		if entry.Name() != revID {
			_ = os.RemoveAll(filepath.Join(revisions, entry.Name()))
		}
	}
	return nil
}

func textureMeta(file string, data []byte) *Texture {
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	return &Texture{Hash: digest, File: file, Size: len(data), SHA256: digest}
}

// Load returns the committed snapshot and validates its assets.
func (s Store) Load(issuer, owner, game, profileID string) (Snapshot, error) {
	profileDir, err := s.profileDir(issuer, owner, game, profileID)
	if err != nil {
		return Snapshot{}, err
	}
	current, err := os.ReadFile(filepath.Join(profileDir, "current"))
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	revID := string(current)
	if revID == "" || filepath.Base(revID) != revID {
		return Snapshot{}, ErrIncomplete
	}
	revDir := filepath.Join(profileDir, "revisions", revID)
	raw, err := os.ReadFile(filepath.Join(revDir, "record.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{}, ErrIncomplete
	}
	if err != nil {
		return Snapshot{}, err
	}
	var rec Record
	if json.Unmarshal(raw, &rec) != nil || rec.Version != recordVersion || rec.Issuer != issuer || rec.Owner != owner ||
		rec.Game != game || rec.ProfileID != profileID || rec.Name == "" || rec.Family == "" || rec.Generation == "" {
		return Snapshot{}, ErrIncomplete
	}
	snap := Snapshot{Record: rec}
	if rec.Skin != nil {
		data, err := readAsset(revDir, rec.Skin)
		if err != nil {
			return Snapshot{}, err
		}
		snap.SkinData = data
	}
	if rec.Cape != nil {
		data, err := readAsset(revDir, rec.Cape)
		if err != nil {
			return Snapshot{}, err
		}
		snap.CapeData = data
	}
	return snap, nil
}

func readAsset(dir string, meta *Texture) ([]byte, error) {
	if meta.File == "" || filepath.Base(meta.File) != meta.File {
		return nil, ErrIncomplete
	}
	data, err := os.ReadFile(filepath.Join(dir, meta.File))
	if err != nil {
		return nil, ErrIncomplete
	}
	sum := sha256.Sum256(data)
	if len(data) != meta.Size || hex.EncodeToString(sum[:]) != meta.SHA256 {
		return nil, ErrIncomplete
	}
	return data, nil
}

// DeleteProfile removes one profile's snapshot.
func (s Store) DeleteProfile(issuer, owner, game, profileID string) error {
	dir, err := s.profileDir(issuer, owner, game, profileID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// InvalidateOwner removes every snapshot for one owner across games.
func (s Store) InvalidateOwner(issuer, owner string) error {
	if issuer == "" || !componentPattern.MatchString(owner) {
		return nil
	}
	sum := sha256.Sum256([]byte(issuer))
	issuerDir := hex.EncodeToString(sum[:8])
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var firstErr error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(s.Dir, entry.Name(), issuerDir, owner)
		if err := os.RemoveAll(path); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// AdoptGeneration re-binds eligible snapshots to the new generation produced by
// a successful refresh rotation. Snapshots of another family are untouched.
func (s Store) AdoptGeneration(issuer, owner, oldGeneration, newGeneration string) error {
	if oldGeneration == "" || newGeneration == "" || oldGeneration == newGeneration {
		return nil
	}
	base, err := s.gameDir(issuer, owner, "minecraft")
	if err != nil {
		return nil
	}
	profiles, err := os.ReadDir(base)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, profile := range profiles {
		if !profile.IsDir() {
			continue
		}
		snap, err := s.Load(issuer, owner, "minecraft", profile.Name())
		if err != nil || snap.Generation != oldGeneration {
			continue
		}
		profileDir := filepath.Join(base, profile.Name())
		current, err := os.ReadFile(filepath.Join(profileDir, "current"))
		if err != nil {
			continue
		}
		revDir := filepath.Join(profileDir, "revisions", string(current))
		snap.Record.Generation = newGeneration
		encoded, err := json.MarshalIndent(snap.Record, "", "  ")
		if err != nil {
			continue
		}
		if err := writeFile(filepath.Join(revDir, "record.json"), encoded); err != nil {
			return err
		}
		syncDir(revDir)
	}
	return nil
}
