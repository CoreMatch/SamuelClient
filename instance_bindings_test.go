package main

// Binding-level acceptance for slice B (spec 0012 §6): registering an instance
// root must never move the default install destination, the new bindings must
// reject bad input before touching the network, and a copied instance root must
// reach the managed-pack repair path.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"HRPMLW/internal/services"
)

// B1: AddGameDir-based registration makes the instance visible while the default
// download target stays exactly where the user put it.
func TestB1RegisterInstanceDirKeepsDefaultTarget(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	shared := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := app.SetGameDir(shared); !res.Success {
		t.Fatalf("SetGameDir: %s", res.Error)
	}
	before := append([]string(nil), app.launcherService.GameDirs()...)

	isolated := filepath.Join(dataDir, "instances", "instance-1.20.1-fabric-revolution-6946763db9")
	if err := os.MkdirAll(isolated, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := app.registerInstanceDir()(isolated); err != nil {
		t.Fatalf("register: %v", err)
	}

	after := app.launcherService.GameDirs()
	if len(after) == 0 || !sameDir(after[0], before[0]) {
		t.Fatalf("default download target moved from %v to %v", before, after)
	}
	if sameDir(after[0], isolated) {
		t.Fatalf("registering an instance must not make it the default target: %v", after)
	}
	found := false
	for _, dir := range after {
		if sameDir(dir, isolated) {
			found = true
		}
	}
	if !found {
		t.Fatalf("instance root %s is not registered for scanning: %v", isolated, after)
	}
}

// B1/B2: invalid requests fail through the bindings without creating anything.
func TestB1B2InstanceBindingsRejectInvalidRequests(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	missing := filepath.Join(dataDir, "instances", "does-not-exist")
	if res := app.CreateInstance("t-blank", "   ", "1.20.1", "vanilla", ""); res.Success {
		t.Fatal("an empty instance name was accepted")
	} else if res.Error == "" {
		t.Fatal("rejection carried no message")
	}
	if res := app.CreateInstance("t-version", "Ok", "not a version!", "vanilla", ""); res.Success {
		t.Fatal("an invalid Minecraft version was accepted")
	}
	if res := app.CreateInstance("t-loader", "Ok", "1.20.1", "quilt", "1.2"); res.Success {
		t.Fatal("an unsupported loader was accepted")
	}
	if res := app.CreateInstance("t-loader-version", "Ok", "1.20.1", "fabric", ""); res.Success {
		t.Fatal("a Fabric request without a loader version was accepted")
	}
	if res := app.CopyInstance("t-copy", services.InstanceCopyRequest{
		SourceDir: missing, Name: "Copy", VersionID: "1.20.1",
	}); res.Success {
		t.Fatal("a missing source directory was accepted")
	}
	if res := app.CopyInstance("t-copy-self", services.InstanceCopyRequest{
		SourceDir: filepath.Join(dataDir, "instances"), Name: "Copy", VersionID: "1.20.1",
	}); res.Success {
		t.Fatal("copying the instances root onto itself was accepted")
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "instances"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Fatalf("a rejected request left %q behind", entry.Name())
	}
}

// B2: a copied instance root (instance-* prefix) reaches the modpack repair
// gate, while a look-alike outside the instances root keeps the user's Java.
func TestB2CopiedInstanceRootReachesRepairGate(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	parent := filepath.Join(dataDir, "instances")
	copied := filepath.Join(parent, "instance-1.20.1-fabric-revolution-6946763db9")
	outside := filepath.Join(dataDir, "elsewhere", "instance-1.20.1-fabric-revolution-6946763db9")
	for _, dir := range []string{copied, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		marker, _ := json.Marshal(services.ModpackInstance{Name: "Revolution 副本", VersionID: "fabric-loader-0.16.0-1.20.1", Managed: true})
		if err := os.WriteFile(filepath.Join(dir, ".samuel-modpack.json"), marker, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Both roots must be registered or the gate short-circuits before the prefix.
	for _, dir := range []string{copied, outside, app.launcherService.GetMinecraftDir()} {
		if res := app.AddGameDir(dir); !res.Success {
			t.Fatalf("AddGameDir %s: %s", dir, res.Error)
		}
	}

	// The marker says "managed" but the repair inventory is absent, so an
	// admitted root fails loudly instead of quietly returning the preferred Java.
	if _, err := app.prepareModpackLaunch(copied, "fabric-loader-0.16.0-1.20.1", "/jdk/bin/java"); err == nil {
		t.Fatal("an instance-* managed root was not admitted to the repair path")
	}
	launchDir, err := app.prepareModpackLaunch(outside, "fabric-loader-0.16.0-1.20.1", "/jdk/bin/java")
	if err != nil || launchDir != "/jdk/bin/java" {
		t.Fatalf("root outside the instances dir was modified: %q, %v", launchDir, err)
	}
	// A different profile id in the same root is not this pack; keep the Java.
	launchDir, err = app.prepareModpackLaunch(copied, "other-profile", "/jdk/bin/java")
	if err != nil || launchDir != "/jdk/bin/java" {
		t.Fatalf("mismatched profile changed the launch: %q, %v", launchDir, err)
	}
}

// B1: a managed pack root keeps the prefix behaviour it always had.
func TestB1ManagedPackRootStillReachesRepairGate(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	pack := filepath.Join(dataDir, "instances", "pack-0123456789abcdef")
	if err := os.MkdirAll(pack, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(services.ModpackInstance{Name: "Origin", VersionID: "1.20.1-forge-47.2.0", Managed: true})
	if err := os.WriteFile(filepath.Join(pack, ".samuel-modpack.json"), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := app.AddGameDir(pack); !res.Success {
		t.Fatalf("AddGameDir: %s", res.Error)
	}
	if _, err := app.prepareModpackLaunch(pack, "1.20.1-forge-47.2.0", "/jdk/bin/java"); err == nil {
		t.Fatal("a pack-* root lost its repair path")
	}
}

func sameDir(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}
