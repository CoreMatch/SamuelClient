package services

// B1 (spec 0012 §6.1): creating an instance must land in its own isolated root
// under DataDir()/instances, never inside a shared .minecraft, and must publish
// atomically. These tests cover the naming scheme and the create flow.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"HRPMLW/internal/models"
)

// instanceTestInstaller writes the same shape of profile tree the real BMCL
// installers produce (JSON always, client JAR only for the non-inheriting
// vanilla profile) and, unlike testPackInstaller, records a main class so the
// pre-publish launch check has something to verify.
type instanceTestInstaller struct {
	vanillaFails bool
	loaderFails  bool
	noMainClass  bool
}

func (i instanceTestInstaller) InstallVersion(_ context.Context, game, dir string, _ func(string, string, int64, int64)) *models.ApiResponse {
	if i.vanillaFails {
		return &models.ApiResponse{Error: "client jar unavailable"}
	}
	mainClass := "net.minecraft.client.main.Main"
	if i.noMainClass {
		mainClass = ""
	}
	return instanceWriteProfile(dir, game, "", mainClass)
}

func (i instanceTestInstaller) InstallFabricLoader(_ context.Context, game, loader, dir string, _ func(string, string, int64, int64)) *models.ApiResponse {
	if i.loaderFails {
		return &models.ApiResponse{Error: "fabric meta unreachable"}
	}
	return instanceWriteProfile(dir, "fabric-loader-"+loader+"-"+game, game, "net.fabricmc.loader.impl.launch.knot.KnotClient")
}

func (i instanceTestInstaller) InstallForgeLoader(_ context.Context, game, loader, dir, _ string, _ func(string, string), _ func(string, string, int64, int64)) *models.ApiResponse {
	if i.loaderFails {
		return &models.ApiResponse{Error: "forge installer unreachable"}
	}
	return instanceWriteProfile(dir, game+"-forge-"+loader, game, "net.minecraftforge.client.Forge")
}

func instanceWriteProfile(dir, id, parent, mainClass string) *models.ApiResponse {
	dest := filepath.Join(dir, "versions", id)
	if err := os.MkdirAll(dest, 0755); err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	data, _ := json.Marshal(BMCLVersionJSON{
		ID: id, InheritsFrom: parent, MainClass: mainClass,
		JavaVersion: BMCLJavaVersion{MajorVersion: 17},
	})
	if err := os.WriteFile(filepath.Join(dest, id+".json"), data, 0644); err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	if parent == "" {
		if err := os.WriteFile(filepath.Join(dest, id+".jar"), []byte("client-bytes"), 0644); err != nil {
			return &models.ApiResponse{Error: err.Error()}
		}
	}
	return &models.ApiResponse{Success: true, Data: map[string]any{"version_id": id}}
}

func quietPackProgress() PackProgress { return func(string, string, int64, int64) {} }

// B1: the instance folder is opaque; the display name, version and loader never
// participate in the path, and identical inputs still allocate two roots.
func TestB1DeriveInstanceDirNameIsOpaqueAndNeverUsesTheName(t *testing.T) {
	taken := func(string) bool { return false }
	first, err := DeriveInstanceDirName("1.20.1", "fabric", "Revolution", taken)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	if !instanceFolder.MatchString(first) || !strings.HasPrefix(first, instanceDirPrefix) {
		t.Fatalf("name %q is not an opaque instance-<id> folder", first)
	}
	for _, leak := range []string{"Revolution", "revolution", "1.20.1", "fabric"} {
		if strings.Contains(first, leak) {
			t.Fatalf("folder %q leaks the input %q", first, leak)
		}
	}
	second, err := DeriveInstanceDirName("1.20.1", "fabric", "Revolution", taken)
	if err != nil || second == first {
		t.Fatalf("identical inputs reused the folder: %q vs %q, %v", first, second, err)
	}
	for _, loader := range []string{"", "Vanilla", "Fabric", "forge"} {
		if _, err := DeriveInstanceDirName("1.20.1", loader, "x", taken); err != nil {
			t.Fatalf("loader %q rejected: %v", loader, err)
		}
	}
	for _, loader := range []string{"quilt", "optifine", "for ge"} {
		if _, err := DeriveInstanceDirName("1.20.1", loader, "x", taken); err == nil {
			t.Fatalf("unsupported loader %q accepted", loader)
		}
	}
	if _, err := DeriveInstanceDirName("../escape", "vanilla", "x", taken); err == nil {
		t.Fatal("invalid Minecraft version accepted")
	}
}

// B1: only the display name is validated; the folder is an opaque token that
// never carries user text, and a taken name always yields a different one.
func TestB1DeriveInstanceDirNameNeverLeaksNamesAndAvoidsCollisions(t *testing.T) {
	for _, name := range []string{
		"  hello world  ",
		"Revolution: 十年之约 #2",
		"...hidden...",
		"v1.20*final?",
		"$(rm -rf ~)",
		";reboot",
		"|whoami",
		strings.Repeat("x", 80),
	} {
		got, err := DeriveInstanceDirName("1.20.1", "vanilla", name, func(string) bool { return false })
		if err != nil {
			t.Fatalf("name %q: %v", name, err)
		}
		if !instanceFolder.MatchString(got) || strings.Contains(got, "..") {
			t.Fatalf("name %q produced the unsafe folder %q", name, got)
		}
		if len(got) > maxInstanceDirLen {
			t.Fatalf("folder %q exceeds the %d cap", got, maxInstanceDirLen)
		}
		for _, leak := range []string{"hello", "hidden", "final", "rm", "reboot", "whoami"} {
			if strings.Contains(got, leak) {
				t.Fatalf("folder %q leaks the display name %q", got, leak)
			}
		}
	}
	for _, rejected := range []string{"", "a/b", "a\\b", ".", "..", "tab\tname"} {
		if _, err := DeriveInstanceDirName("1.20.1", "vanilla", rejected, func(string) bool { return false }); err == nil {
			t.Fatalf("DeriveInstanceDirName accepted the name %q", rejected)
		}
	}
	seen := map[string]bool{}
	used := func(name string) bool { return seen[name] }
	for i := 0; i < 120; i++ {
		name, err := DeriveInstanceDirName("1.20.1", "fabric", "Dup", used)
		if err != nil {
			t.Fatalf("allocation %d: %v", i, err)
		}
		if seen[name] {
			t.Fatalf("allocation %d collided on %q", i, name)
		}
		seen[name] = true
	}
	if len(seen) != 120 {
		t.Fatalf("only %d distinct folders allocated", len(seen))
	}
}

// B1: InstanceName bounds the display name; the raw name is metadata only.
func TestB1InstanceNameValidation(t *testing.T) {
	for _, invalid := range []string{"", "   ", strings.Repeat("x", maxInstanceName+1), "a/b", "a\\b", ".", "..", "tab\tname"} {
		if _, err := InstanceName(invalid); err == nil {
			t.Fatalf("name %q accepted", invalid)
		}
	}
	name, err := InstanceName("  十年之约 服务器整合  ")
	if err != nil || name != "十年之约 服务器整合" {
		t.Fatalf("InstanceName = %q, %v", name, err)
	}
	if _, err := InstanceName(strings.Repeat("x", maxInstanceName)); err != nil {
		t.Fatalf("boundary-length name rejected: %v", err)
	}
}

// fsCaseSensitive reports whether dir's filesystem keeps names apart by letter
// case. It writes one probe file and looks for it under a differently-cased
// spelling: a hit means the filesystem folds case (Windows/NTFS, macOS/APFS by
// default), so tests that need two entries differing only in case cannot build
// their premise there.
func fsCaseSensitive(t *testing.T, dir string) bool {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "CaseProbe-aBc"), []byte("probe"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(dir, "CaseProbe-aBc")) })
	_, err := os.Lstat(filepath.Join(dir, "caseprobe-abc"))
	return err != nil
}

// B1: an existing folder that only differs by case is taken on Windows, but not
// on a case-sensitive filesystem.
func TestB1InstanceNameTakenWindowsSemantics(t *testing.T) {
	parent := t.TempDir()
	if err := os.Mkdir(filepath.Join(parent, "Instance-AbC-1234567890"), 0755); err != nil {
		t.Fatal(err)
	}
	restore := onWindows
	t.Cleanup(func() { onWindows = restore })

	// The no-collision expectation (onWindows=false) and the EqualFold scan
	// (onWindows=true) both need the two spellings to be distinguishable on disk.
	// A case-insensitive host resolves "instance-abc-..." to the existing
	// "Instance-AbC-..." directory, so that premise cannot be constructed there;
	// it is a property of the runner, not a product defect. Windows semantics are
	// covered by Linux CI driving the same seam against a fixture whose names differ
	// only in case, so only the case-sensitive host skips these two checks while the
	// checks that do not depend on the distinction still run everywhere.
	caseSensitive := fsCaseSensitive(t, parent)

	onWindows = func() bool { return false }
	if !caseSensitive {
		t.Log("case-insensitive filesystem: skipping the case-sensitive no-collision check")
	} else if instanceNameTaken(parent, nil)("instance-abc-1234567890") {
		t.Fatal("case-sensitive filesystem reported a collision")
	}
	if !instanceNameTaken(parent, nil)("Instance-AbC-1234567890") {
		t.Fatal("exact name not reported as taken")
	}

	onWindows = func() bool { return true }
	if !caseSensitive {
		t.Log("case-insensitive filesystem: skipping the EqualFold collision check")
	} else if !instanceNameTaken(parent, nil)("instance-abc-1234567890") {
		t.Fatal("Windows semantics missed the case-insensitive collision")
	}
	if instanceNameTaken(parent, nil)("instance-other") {
		t.Fatal("unrelated folder reported as taken")
	}
	if !instanceNameTaken(parent, map[string]bool{"INSTANCE-XYZ": true})("instance-xyz") {
		t.Fatal("registered root was not considered on Windows")
	}
}

// B1: vanilla, Fabric and Forge each get their own isolated, launchable root.
func TestB1CreateInstanceIsolatesEveryLoader(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	shared := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(filepath.Join(shared, "versions", "1.20.1"), 0755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		loader        string
		loaderVersion string
		wantProfile   string
	}{
		{"vanilla", "", "1.20.1"},
		{"fabric", "0.16.0", "fabric-loader-0.16.0-1.20.1"},
		{"forge", "47.2.0", "1.20.1-forge-47.2.0"},
	}
	roots := map[string]bool{}
	for _, tc := range cases {
		var registered []string
		result, err := CreateInstance(context.Background(), InstanceCreateRequest{
			Name: "Test " + tc.loader, MCVersion: "1.20.1", Loader: tc.loader, LoaderVersion: tc.loaderVersion,
		}, instanceTestInstaller{}, testPackJava, func(dir string) error {
			registered = append(registered, dir)
			return nil
		}, quietPackProgress(), nil)
		if err != nil {
			t.Fatalf("create %s: %v", tc.loader, err)
		}
		parent, err := InstancesParent()
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(result.GameDir) != parent {
			t.Fatalf("%s landed in %s, want it under %s", tc.loader, result.GameDir, parent)
		}
		if !strings.HasPrefix(filepath.Base(result.GameDir), instanceDirPrefix) {
			t.Fatalf("%s folder %q is not an instance root", tc.loader, result.GameDir)
		}
		if len(registered) != 1 || registered[0] != result.GameDir {
			t.Fatalf("%s registered %v, want exactly %s", tc.loader, registered, result.GameDir)
		}
		if result.VersionID != tc.wantProfile {
			t.Fatalf("%s profile = %q, want %q", tc.loader, result.VersionID, tc.wantProfile)
		}
		if roots[result.GameDir] {
			t.Fatalf("two instances share the folder %s", result.GameDir)
		}
		roots[result.GameDir] = true
		// The launch target is the instance's own root: its profile JSON parses,
		// carries a main class and a client jar is reachable through inheritance.
		meta, err := NewLauncherService().loadVersionJSON(result.VersionID, result.GameDir)
		if err != nil || meta.MainClass == "" {
			t.Fatalf("%s launch profile %s: %+v, %v", tc.loader, result.VersionID, meta, err)
		}
		if err := verifyInstanceLaunchable(result.GameDir, result.VersionID); err != nil {
			t.Fatalf("%s instance not launchable: %v", tc.loader, err)
		}
		stored, ok := ReadInstanceMeta(result.GameDir)
		if !ok || stored.Name != "Test "+tc.loader || stored.Origin != "created" || stored.Loader != tc.loader {
			t.Fatalf("%s marker = %+v (ok=%v)", tc.loader, stored, ok)
		}
	}
	entries, err := os.ReadDir(filepath.Join(shared, "versions"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "1.20.1" {
		t.Fatalf("shared root changed: %v", entries)
	}
}

// B1: identical names get distinct roots and neither install is skipped.
func TestB1CreateInstanceSameNameGetsTwoRoots(t *testing.T) {
	swapDataDir(t, t.TempDir())
	clearLauncherSettings(t)
	first, err := CreateInstance(context.Background(), InstanceCreateRequest{
		Name: "Twin", MCVersion: "1.20.1", Loader: "vanilla",
	}, instanceTestInstaller{}, testPackJava, func(string) error { return nil }, quietPackProgress(), nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CreateInstance(context.Background(), InstanceCreateRequest{
		Name: "Twin", MCVersion: "1.20.1", Loader: "vanilla",
	}, instanceTestInstaller{}, testPackJava, func(string) error { return nil }, quietPackProgress(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.GameDir == second.GameDir {
		t.Fatalf("both instances published to %s", first.GameDir)
	}
	if err := verifyInstanceLaunchable(second.GameDir, second.VersionID); err != nil {
		t.Fatal(err)
	}
}

// B1: a failed or cancelled create leaves no half-built instance behind.
func TestB1CreateFailureAndCancelLeaveNoRoot(t *testing.T) {
	for _, scenario := range []string{"install", "loader", "verify", "register", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			dataDir := t.TempDir()
			swapDataDir(t, dataDir)
			clearLauncherSettings(t)
			parent, err := InstancesParent()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(parent, 0755); err != nil {
				t.Fatal(err)
			}
			installer := instanceTestInstaller{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			loader := "vanilla"
			switch scenario {
			case "install":
				installer.vanillaFails = true
			case "loader":
				installer.loaderFails = true
				loader = "fabric"
			case "verify":
				// The profile installs but declares no main class, so the
				// pre-publish launch check is what rejects the instance.
				installer.noMainClass = true
			}
			progress := quietPackProgress()
			if scenario == "cancel" {
				progress = func(stage, _ string, _, _ int64) {
					if stage == "jar" {
						cancel()
					}
				}
			}
			registered := ""
			_, err = CreateInstance(ctx, InstanceCreateRequest{
				Name: "Broken", MCVersion: "1.20.1", Loader: loader, LoaderVersion: "0.16.0",
			}, installer, testPackJava, func(dir string) error {
				if scenario == "register" {
					registered = dir
					return fmt.Errorf("registration failed")
				}
				registered = dir
				return nil
			}, progress, nil)
			if err == nil {
				t.Fatalf("a %s create must not report success", scenario)
			}
			if scenario == "register" && registered == "" {
				t.Fatal("register hook never ran")
			}
			if scenario != "register" && registered != "" {
				t.Fatalf("broken instance was registered as %s", registered)
			}
			entries, readErr := os.ReadDir(parent)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".instance-") || entry.IsDir() {
					t.Fatalf("leftover %q after %s", entry.Name(), scenario)
				}
			}
		})
	}
}
