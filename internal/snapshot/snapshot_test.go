package snapshot

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

const (
	testIssuer = "https://ha.mcnb.dev"
	testOwner  = "0123456789abcdef0123456789abcdef"
	testProf   = "fedcba9876543210fedcba9876543210"
)

func TestSaveLoadAndExplicitAbsence(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	skin := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, []byte("skin")...)
	rec := Record{
		Issuer: testIssuer, Owner: testOwner, Game: "minecraft", ProfileID: testProf,
		Name: "Steve", Model: "slim", Family: "family", Generation: "gen1",
	}
	if err := store.Save(rec, skin, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Load(testIssuer, testOwner, "minecraft", testProf)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Name != "Steve" || snap.Model != "slim" || !bytes.Equal(snap.SkinData, skin) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.Record.Cape != nil || snap.CapeData != nil {
		t.Fatal("explicit texture absence was not preserved")
	}
	if snap.Family != "family" || snap.Generation != "gen1" {
		t.Fatalf("eligibility binding lost: %+v", snap.Record)
	}

	// A newer complete revision replaces the old one.
	skin2 := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, []byte("skin2")...)
	rec.Name = "Alex"
	rec.Model = "default"
	if err := store.Save(rec, skin2, nil); err != nil {
		t.Fatal(err)
	}
	snap, err = store.Load(testIssuer, testOwner, "minecraft", testProf)
	if err != nil || snap.Name != "Alex" || !bytes.Equal(snap.SkinData, skin2) {
		t.Fatalf("revision not replaced: %+v %v", snap, err)
	}
	// Only the current revision directory remains.
	entries, _ := os.ReadDir(filepath.Join(store.Dir, "minecraft"))
	if len(entries) != 1 {
		t.Fatalf("unexpected store layout: %v", entries)
	}
}

func TestIncompleteSnapshotAndInvalidation(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	skin := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, []byte("skin")...)
	rec := Record{
		Issuer: testIssuer, Owner: testOwner, Game: "minecraft", ProfileID: testProf,
		Name: "Steve", Model: "default", Family: "family", Generation: "gen1",
	}
	if err := store.Save(rec, skin, nil); err != nil {
		t.Fatal(err)
	}
	profileDir, _ := store.profileDir(testIssuer, testOwner, "minecraft", testProf)
	current, _ := os.ReadFile(filepath.Join(profileDir, "current"))
	asset := filepath.Join(profileDir, "revisions", string(current), "skin.png")
	if err := os.Remove(asset); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(testIssuer, testOwner, "minecraft", testProf); err == nil {
		t.Fatal("missing asset must make the snapshot incomplete")
	}

	if err := store.Save(rec, skin, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.AdoptGeneration(testIssuer, testOwner, "gen1", "gen2"); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Load(testIssuer, testOwner, "minecraft", testProf)
	if err != nil || snap.Generation != "gen2" {
		t.Fatalf("generation was not adopted: %+v %v", snap, err)
	}
	if err := store.InvalidateOwner(testIssuer, testOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(testIssuer, testOwner, "minecraft", testProf); err != ErrNotFound {
		t.Fatalf("invalidation left a snapshot: %v", err)
	}
}

func TestSaveRejectsInvalidInput(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	base := Record{
		Issuer: testIssuer, Owner: testOwner, Game: "minecraft", ProfileID: testProf,
		Name: "Steve", Model: "default", Family: "family", Generation: "gen1",
	}
	bad := base
	bad.ProfileID = "../escape"
	if err := store.Save(bad, nil, nil); err == nil {
		t.Fatal("accepted traversal profile id")
	}
	bad = base
	bad.Generation = ""
	if err := store.Save(bad, nil, nil); err == nil {
		t.Fatal("accepted snapshot without generation")
	}
	if _, err := store.Load(testIssuer, testOwner, "minecraft", testProf); err != ErrNotFound {
		t.Fatalf("load of missing snapshot = %v", err)
	}
}
