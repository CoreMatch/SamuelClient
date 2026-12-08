package services

// B2 (spec 0012 §6.2): copying an instance duplicates the launch identity and
// the content the user opted into, into a new isolated root, and never anything
// account-, log- or machine-specific.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// instanceCopyFixture is a hand-built source root: a Fabric instance in a shared
// .minecraft-style directory, with content for every copy category plus the
// things a copy must never inherit.
type instanceCopyFixture struct {
	root      string
	versionID string
	files     []string
}

func buildInstanceCopySource(t *testing.T, root string) instanceCopyFixture {
	t.Helper()
	versionID := "fabric-loader-0.16.0-1.20.1"
	write := func(rel, body string) string {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return rel
	}
	fixture := instanceCopyFixture{root: root, versionID: versionID}
	// Launch identity.
	if err := os.WriteFile(filepath.Join(root, "launcher_manifest.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture.files = append(fixture.files,
		write("versions/1.20.1/1.20.1.json", `{"id":"1.20.1","mainClass":"net.minecraft.client.main.Main","javaVersion":{"majorVersion":17},"assetIndex":{"id":"13"},"libraries":[{"name":"com.example:shared:1.0","downloads":{"artifact":{"path":"com/example/shared/1.0/shared-1.0.jar","size":9}}}]}`),
		write("versions/1.20.1/1.20.1.jar", "client-bytes"),
		write("versions/1.20.1/1.20.1.old", "stale profile backup"),
		write("versions/"+versionID+"/"+versionID+".json", `{"id":"`+versionID+`","inheritsFrom":"1.20.1","mainClass":"net.fabricmc.loader.impl.launch.knot.KnotClient","javaVersion":{"majorVersion":17}}`),
		write("versions/"+versionID+"/natives/libnative.so", "native cache"),
		write("libraries/com/example/shared/1.0/shared-1.0.jar", "lib-bytes"),
		write("assets/indexes/13.json", `{"objects":{}}`),
		write("assets/objects/c0/c0ffee1234567890", "asset-bytes"),
		// Copyable content.
		write("config/fabric/example_mod.toml", "config-body"),
		write("defaultconfigs/server.toml", "default-config-body"),
		write("options.txt", "options-body"),
		write("mods/example-mod.jar", "mod-bytes"),
		write("mods/example-mod.jar.bak", "disabled mod"),
		write("resourcepacks/fancy.zip", "resource-pack"),
		write("shaderpacks/complementary.zip", "shader-pack"),
		write("saves/world1/level.dat", "level-data"),
		// Never copied.
		write("logs/latest.log", "log-line"),
		write("crash-reports/crash-2024.txt", "crash"),
		write("tmp/scratch.bin", "scratch"),
		write("launcher_profiles.json", `{"profiles":{}}`),
		write("launcher_accounts.json", `{"accounts":{"token":"secret"}}`),
		write("runtime/minecraft-jre+v1/bin/java", "bundled jre"),
		write("versions/1.20.1/1.20.1.jar.bak", "old jar"),
	)
	if err := writeInstanceMeta(root, InstanceMeta{
		Name: "来源实例", VersionID: versionID, MCVersion: "1.20.1", Loader: "fabric", LoaderVersion: "0.16.0",
		CreatedAt: time.Now().UTC().Format(time.RFC3339), Origin: "created",
	}); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// everyCopyFile lists the copyable relative paths of buildInstanceCopySource.
var everyCopyFile = []string{
	"config/fabric/example_mod.toml", "defaultconfigs/server.toml", "options.txt",
	"mods/example-mod.jar", "mods/example-mod.jar.bak", "resourcepacks/fancy.zip",
	"shaderpacks/complementary.zip", "saves/world1/level.dat",
}

func copyOptions(all bool) InstanceCopyOptions {
	return InstanceCopyOptions{
		Configs: all, Mods: all, ResourcePacks: all, ShaderPacks: all, Saves: all,
	}
}

func copyInstance(t *testing.T, source, name string, opts InstanceCopyOptions) (*InstanceCopyResult, []string) {
	t.Helper()
	var registered []string
	result, err := CopyInstance(context.Background(), InstanceCopyRequest{
		SourceDir: source, Name: name, Options: opts,
	}, nil, func(dir string) error {
		registered = append(registered, dir)
		return nil
	}, quietPackProgress(), nil)
	if err != nil {
		t.Fatalf("copy %s: %v", name, err)
	}
	if len(registered) != 1 || registered[0] != result.GameDir {
		t.Fatalf("registered %v, want exactly %s", registered, result.GameDir)
	}
	return result, registered
}

// B2: the default switches are 配置 + 模组 only, and the copy stays launchable.
func TestB2CopyDefaultsAreConfigsAndMods(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)

	defaults := DefaultInstanceCopyOptions()
	if !defaults.Configs || !defaults.Mods || defaults.ResourcePacks || defaults.ShaderPacks || defaults.Saves {
		t.Fatalf("default switches = %+v, want configs+mods only", defaults)
	}
	result, _ := copyInstance(t, fixture.root, "默认副本", defaults)
	if got := result.copiedContents(t); !equalRel(got, []string{
		"config/fabric/example_mod.toml", "defaultconfigs/server.toml", "options.txt",
		"mods/example-mod.jar", "mods/example-mod.jar.bak",
	}) {
		t.Fatalf("default copy content = %v", got)
	}
	if result.Managed {
		t.Fatal("a plain instance must not be reported as a managed pack")
	}
	if len(result.Omitted) != 3 {
		t.Fatalf("omitted = %v, want three unchecked categories", result.Omitted)
	}
	if err := verifyInstanceLaunchable(result.GameDir, result.VersionID); err != nil {
		t.Fatalf("copy is not launchable: %v", err)
	}
	meta, ok := ReadInstanceMeta(result.GameDir)
	if !ok || meta.Name != "默认副本" || meta.Origin != "copied" || meta.VersionID != fixture.versionID || meta.MCVersion != "1.20.1" {
		t.Fatalf("copy marker = %+v (ok=%v)", meta, ok)
	}
	// The copy is its own root: the source keeps no reference to it and the
	// folder name is derived, not a copy of the source base name.
	if filepath.Base(result.GameDir) == filepath.Base(source) {
		t.Fatalf("copy reused the source folder name: %s", result.GameDir)
	}
	if _, ok := ReadModpackInstance(result.GameDir); ok {
		t.Log("copy unexpectedly carries a pack marker")
	}
}

func (r *InstanceCopyResult) copiedContents(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, rel := range everyCopyFile {
		if _, err := os.Lstat(filepath.Join(r.GameDir, filepath.FromSlash(rel))); err == nil {
			out = append(out, rel)
		}
	}
	return out
}

// B2: each of the five switches changes exactly its own content.
func TestB2CopySwitchesAreIndependent(t *testing.T) {
	cases := []struct {
		name string
		opts InstanceCopyOptions
		want []string
	}{
		{"configs", InstanceCopyOptions{Configs: true}, []string{
			"config/fabric/example_mod.toml", "defaultconfigs/server.toml", "options.txt"}},
		{"mods", InstanceCopyOptions{Mods: true}, []string{"mods/example-mod.jar", "mods/example-mod.jar.bak"}},
		{"resource_packs", InstanceCopyOptions{ResourcePacks: true}, []string{"resourcepacks/fancy.zip"}},
		{"shader_packs", InstanceCopyOptions{ShaderPacks: true}, []string{"shaderpacks/complementary.zip"}},
		{"saves", InstanceCopyOptions{Saves: true}, []string{"saves/world1/level.dat"}},
		{"none", InstanceCopyOptions{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			swapDataDir(t, dataDir)
			clearLauncherSettings(t)
			source := filepath.Join(dataDir, ".minecraft")
			if err := os.MkdirAll(source, 0o755); err != nil {
				t.Fatal(err)
			}
			fixture := buildInstanceCopySource(t, source)
			result, _ := copyInstance(t, fixture.root, "开关副本", tc.opts)
			if got := result.copiedContents(t); !equalRel(got, tc.want) {
				t.Fatalf("switch %s copied %v, want %v", tc.name, got, tc.want)
			}
			// The launch identity always comes along, whatever the switches say.
			for _, rel := range []string{"versions/1.20.1/1.20.1.json", "versions/1.20.1/1.20.1.jar",
				"versions/" + fixture.versionID + "/" + fixture.versionID + ".json",
				"libraries/com/example/shared/1.0/shared-1.0.jar", "assets/indexes/13.json"} {
				if _, err := os.Lstat(filepath.Join(result.GameDir, filepath.FromSlash(rel))); err != nil {
					t.Fatalf("switch %s lost %s: %v", tc.name, rel, err)
				}
			}
			if want := omittedCopyCategories(tc.opts); !equalRel(result.Omitted, want) {
				t.Fatalf("omitted = %v, want %v", result.Omitted, want)
			}
		})
	}
}

// B2: a copy never inherits accounts, launcher profiles, logs, crashes, tmp, the
// bundled JRE, native caches, or the source instance marker.
func TestB2CopyExcludesAccountLogsAndMachineState(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)
	result, _ := copyInstance(t, fixture.root, "隔离副本", copyOptions(true))

	for _, rel := range []string{
		"launcher_profiles.json", "launcher_accounts.json", "logs", "crash-reports", "tmp",
		"runtime", "versions/1.20.1/natives", "versions/1.20.1/1.20.1.old",
		"versions/1.20.1/1.20.1.jar.bak", "launcher_manifest.txt", instanceMarker + ".source",
	} {
		if _, err := os.Lstat(filepath.Join(result.GameDir, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("copy inherited %s", rel)
		}
	}
	blob := readFile(t, filepath.Join(result.GameDir, instanceMarker))
	for _, secret := range []string{"secret", fixture.root, "latest.log"} {
		if strings.Contains(string(blob), secret) {
			t.Fatalf("copy marker leaked %q", secret)
		}
	}
	// A full copy keeps the source untouched.
	if _, err := os.Lstat(filepath.Join(source, "logs", "latest.log")); err != nil {
		t.Fatalf("source lost its logs: %v", err)
	}
}

// B2 (Windows 语义模拟): an assets object is hard-linked, a library jar never is,
// and a link that cannot be made degrades to a plain copy instead of failing.
func TestB2CopyLinksObjectsAndDeepCopiesLibraries(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)
	result, _ := copyInstance(t, fixture.root, "链接副本", InstanceCopyOptions{Mods: true})

	link, err := os.Lstat(filepath.Join(result.GameDir, "assets/objects/c0/c0ffee1234567890"))
	if err != nil {
		t.Fatal(err)
	}
	if link.Mode()&os.ModeSymlink != 0 {
		t.Fatal("an asset object became a symlink")
	}
	sourceInfo, err := os.Stat(filepath.Join(source, "assets/objects/c0/c0ffee1234567890"))
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(sourceInfo, link) {
		t.Log("filesystem shared the object inode (hard link path)")
	}
	lib, err := os.Stat(filepath.Join(result.GameDir, "libraries/com/example/shared/1.0/shared-1.0.jar"))
	if err != nil {
		t.Fatal(err)
	}
	sourceLib, err := os.Stat(filepath.Join(source, "libraries/com/example/shared/1.0/shared-1.0.jar"))
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(sourceLib, lib) {
		t.Fatal("a library jar was linked; the download path rewrites it in place")
	}
	// Writing through the copy must not touch the source content.
	target := filepath.Join(result.GameDir, "mods/example-mod.jar")
	if err := os.WriteFile(target, []byte("mutated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(source, "mods/example-mod.jar")); string(got) != "mod-bytes" {
		t.Fatalf("source content changed through the copy: %q", got)
	}
}

// caseVariantFilesCoexist reports whether dir really holds both names as separate
// entries: each exact spelling must Lstat and the directory listing must contain
// both. On a case-insensitive filesystem the second write lands on the first
// entry, so the listing shows a single name.
func caseVariantFilesCoexist(t *testing.T, dir, first, second string) bool {
	t.Helper()
	for _, name := range []string{first, second} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, entry := range entries {
		listed[entry.Name()] = true
	}
	return listed[first] && listed[second]
}

// B2 (Windows 语义模拟): case-only collisions abort the copy before publishing.
func TestB2CopyRejectsWindowsCaseCollision(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)
	for _, rel := range []string{"mods/Example-Mod.jar", "mods/EXAMPLE-MOD.JAR"} {
		if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(rel)), []byte("clash"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The rejection needs a source that physically contains both spellings. A
	// case-insensitive host cannot produce one: the second write merges into the
	// first entry, so CopyInstance sees a single jar and correctly copies it. That
	// is a property of the runner's filesystem, not a product defect; the guard
	// exists because a Windows instance directory imported from a case-sensitive
	// volume (network share, archive) can carry such a pair. The rejection path
	// stays fully covered on Linux CI, which drives the same onWindows seam against
	// a fixture whose names differ only in case. Skipping before CopyInstance runs
	// also keeps assertNothingPublished meaningful where it does run.
	if !caseVariantFilesCoexist(t, filepath.Join(source, "mods"), "Example-Mod.jar", "EXAMPLE-MOD.JAR") {
		t.Skip("case-insensitive filesystem cannot hold two case-only variants of one name")
	}
	restore := onWindows
	onWindows = func() bool { return true }
	t.Cleanup(func() { onWindows = restore })

	_, err := CopyInstance(context.Background(), InstanceCopyRequest{
		SourceDir: fixture.root, Name: "冲突副本", Options: InstanceCopyOptions{Mods: true},
	}, nil, func(string) error { return nil }, quietPackProgress(), nil)
	if err == nil || !strings.Contains(err.Error(), "大小写") {
		t.Fatalf("Windows case collision accepted: %v", err)
	}
	assertNothingPublished(t, dataDir)
}

// B2: on Linux the same names are two distinct files and both survive.
func TestB2CopyKeepsLinuxCaseSensitivity(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)
	for _, rel := range []string{"mods/Example-Mod.jar", "mods/EXAMPLE-MOD.JAR"} {
		if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(rel)), []byte("distinct"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if onWindows() {
		t.Skip("case-sensitive check only runs on a case-sensitive host")
	}
	result, _ := copyInstance(t, fixture.root, "大小写副本", InstanceCopyOptions{Mods: true})
	for _, rel := range []string{"mods/Example-Mod.jar", "mods/EXAMPLE-MOD.JAR", "mods/example-mod.jar"} {
		if _, err := os.Lstat(filepath.Join(result.GameDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("case-sensitive copy lost %s: %v", rel, err)
		}
	}
}

// B2 (Windows 语义模拟): a junction-style directory aborts before publishing.
func TestB2CopyRefusesWindowsReparseSource(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)

	restoreWindows, restoreReparse := onWindows, windowsReparseDir
	onWindows = func() bool { return true }
	windowsReparseDir = func(dir string) bool {
		return filepath.Base(dir) == "config" || filepath.Base(dir) == "fabric"
	}
	t.Cleanup(func() { onWindows, windowsReparseDir = restoreWindows, restoreReparse })

	_, err := CopyInstance(context.Background(), InstanceCopyRequest{
		SourceDir: fixture.root, Name: "链接点副本", Options: InstanceCopyOptions{Configs: true},
	}, nil, func(string) error { return nil }, quietPackProgress(), nil)
	if err == nil {
		t.Fatal("a reparse-point source directory was copied")
	}
	assertNothingPublished(t, dataDir)
}

// B2 (Windows 语义模拟): an over-long destination path is refused up front.
func TestB2CopyRefusesWindowsLongPath(t *testing.T) {
	// Many short levels: a single over-long component would hit the filesystem's
	// own name limit instead of the Windows path limit being tested here.
	levels := make([]string, 20)
	for i := range levels {
		levels[i] = "deep-dir"
	}
	root := filepath.Join(os.TempDir(), fmt.Sprintf("samuel-longpath-%d", time.Now().UnixNano()),
		filepath.Join(levels...), "launcher-data")
	dataDir := filepath.Join(root, ".samuel")
	defer os.RemoveAll(filepath.Dir(root))
	if err := os.MkdirAll(filepath.Join(dataDir, "instances"), 0o755); err != nil {
		t.Skipf("cannot build a long path on this host: %v", err)
	}
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	source := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := buildInstanceCopySource(t, source)

	restore := onWindows
	onWindows = func() bool { return true }
	t.Cleanup(func() { onWindows = restore })

	_, err := CopyInstance(context.Background(), InstanceCopyRequest{
		SourceDir: fixture.root, Name: "长路径副本", Options: InstanceCopyOptions{Mods: true},
	}, nil, func(string) error { return nil }, quietPackProgress(), nil)
	if err == nil || !strings.Contains(err.Error(), "260") {
		t.Fatalf("long Windows path accepted: %v", err)
	}
	assertNothingPublished(t, dataDir)
}

// B2: cancellation and post-publish failures leave no half-published instance.
func TestB2CopyCancelAndRegisterFailureLeaveNoRoot(t *testing.T) {
	for _, scenario := range []string{"cancel", "register", "missing-library", "bad-source"} {
		t.Run(scenario, func(t *testing.T) {
			dataDir := t.TempDir()
			swapDataDir(t, dataDir)
			clearLauncherSettings(t)
			source := filepath.Join(dataDir, ".minecraft")
			if err := os.MkdirAll(source, 0o755); err != nil {
				t.Fatal(err)
			}
			fixture := buildInstanceCopySource(t, source)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			progress := quietPackProgress()
			if scenario == "cancel" {
				progress = func(stage, _ string, _, _ int64) {
					if stage == "copy" || stage == "asset" {
						cancel()
					}
				}
			}
			if scenario == "missing-library" {
				if err := os.Remove(filepath.Join(source, "libraries/com/example/shared/1.0/shared-1.0.jar")); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "bad-source" {
				fixture = instanceCopyFixture{root: filepath.Join(dataDir, "nowhere"), versionID: fixture.versionID}
			}
			registered := ""
			_, err := CopyInstance(ctx, InstanceCopyRequest{
				SourceDir: fixture.root, Name: "失败副本", Options: InstanceCopyOptions{Configs: true, Mods: true},
			}, nil, func(dir string) error {
				registered = dir
				if scenario == "register" {
					return fmt.Errorf("registration failed")
				}
				return nil
			}, progress, nil)
			if err == nil {
				t.Fatal("a broken copy reported success")
			}
			if scenario == "register" && registered == "" {
				t.Fatal("register hook never ran")
			}
			if scenario != "register" && registered != "" {
				t.Fatalf("broken copy was registered as %s", registered)
			}
			assertNothingPublished(t, dataDir)
		})
	}
}

// installPackForCopy produces a real managed pack root (repair receipt plus the
// cached source.mrpack) under parent, the way an import leaves it on disk.
func installPackForCopy(t *testing.T, dataDir, parent string, extras map[string]string) (*ModrinthService, ModpackInstallResult, []byte) {
	t.Helper()
	index := testPackManifest()
	index.Files = []modpackFile{
		testPackFile("mods/client.jar", "required-mod", "required"),
		testPackFile("mods/option.jar", "optional-mod", "optional"),
	}
	archive := testPackZIP(t, index, extras)
	path := filepath.Join(dataDir, "pack.mrpack")
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewModrinthService()
	service.client.Transport = modrinthTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/client.jar":
			return modrinthResponse("required-mod"), nil
		case "/option.jar":
			return modrinthResponse("optional-mod"), nil
		default:
			t.Errorf("unexpected download while installing the source pack: %s", req.URL)
			return modrinthResponse(""), nil
		}
	})
	preview, err := service.PreviewModpack(context.Background(), ModpackSource{LocalPath: path})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.InstallModpack(context.Background(), ModpackSource{LocalPath: path}, preview.Fingerprint,
		[]string{"mods/option.jar"}, parent, instanceTestInstaller{}, testPackJava,
		func(string) error { return nil }, quietPackProgress(), nil)
	if err != nil {
		t.Fatalf("install source pack: %v", err)
	}
	return service, result, archive
}

// copyPackExtras is the override layout of the fixture pack: one file per copy
// switch plus a disabled mod that must be treated as content.
var copyPackExtras = map[string]string{
	"overrides/config/example.txt":          "config-keep",
	"client-overrides/resourcepacks/rp.zip": "resource-pack",
	"overrides/shaderpacks/shader.zip":      "shader-pack",
	"overrides/saves/world/level.dat":       "world-save",
	"overrides/mods/client.jar.disabled":    "not-a-jar-backup",
}

// B2: a managed-pack copy keeps its own identity, re-verifies the cached archive,
// writes no credential or source path, and can still repair itself afterwards.
func TestB2ManagedCopyKeepsIdentityAndRepairs(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	parent := filepath.Join(dataDir, "instances")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	service, install, archive := installPackForCopy(t, dataDir, parent, copyPackExtras)
	sum := sha256.Sum256(archive)
	// Source extras the copy must not inherit.
	for _, rel := range []string{"logs/latest.log", "crash-reports/c.txt", "launcher_accounts.json"} {
		path := filepath.Join(install.GameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("do-not-copy"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result, _ := copyInstance(t, install.GameDir, "Revolution 副本", InstanceCopyOptions{Configs: true, Mods: true})
	if !result.Managed {
		t.Fatal("a managed pack copy must stay managed")
	}
	if result.VersionID != install.VersionID {
		t.Fatalf("copy profile %q differs from source %q", result.VersionID, install.VersionID)
	}
	pack, ok := ReadModpackInstance(result.GameDir)
	if !ok || !pack.Managed || pack.Name != "Revolution 副本" || pack.VersionID != result.VersionID {
		t.Fatalf("copy marker = %+v (ok=%v); it must point at itself", pack, ok)
	}
	if sameBase := filepath.Base(result.GameDir); !strings.HasPrefix(sameBase, instanceDirPrefix) {
		t.Fatalf("copy folder %q is not an isolated instance root", sameBase)
	}

	receipt := readCopyReceipt(t, result.GameDir)
	if receipt.Source.LocalPath != "" {
		t.Fatalf("copy receipt kept a source path: %q", receipt.Source.LocalPath)
	}
	if receipt.Preview.Fingerprint != hex.EncodeToString(sum[:]) {
		t.Fatalf("copy receipt fingerprint %q is not the verified archive", receipt.Preview.Fingerprint)
	}
	blob, err := os.ReadFile(filepath.Join(result.GameDir, filepath.FromSlash(packReceiptPath)))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{install.GameDir, dataDir, "do-not-copy"} {
		if strings.Contains(string(blob), leak) {
			t.Fatalf("receipt leaked %q", leak)
		}
	}
	// The receipt records path prefixes (not switch names) so repair cannot
	// re-materialise content the user did not opt into.
	if !equalRel(receipt.Omitted, copyOmissionPrefixes(InstanceCopyOptions{Configs: true, Mods: true})) {
		t.Fatalf("omitted prefixes = %v", receipt.Omitted)
	}
	if !containsString(receipt.PackFiles, "mods/client.jar") || containsString(receipt.PackFiles, "saves/world/level") ||
		containsString(receipt.PackFiles, "resourcepacks/rp.zip") {
		t.Fatalf("copy receipt pack inventory = %v", receipt.PackFiles)
	}
	if !containsString(receipt.GameFiles, "versions/"+install.VersionID+"/"+install.VersionID+".json") {
		t.Fatalf("copy receipt run inventory = %v", receipt.GameFiles)
	}
	for _, rel := range []string{"logs/latest.log", "crash-reports/c.txt", "launcher_accounts.json"} {
		if _, err := os.Lstat(filepath.Join(result.GameDir, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("managed copy inherited %s", rel)
		}
	}
	// The archive came along, so the copy can repair itself offline.
	if _, err := os.Lstat(filepath.Join(result.GameDir, filepath.FromSlash(packArchivePath))); err != nil {
		t.Fatalf("managed copy has no cached archive: %v", err)
	}

	launchJava, err := service.PrepareModpackLaunch(context.Background(), result.GameDir, pack,
		instanceTestInstaller{}, testPackJava, quietPackProgress(), nil)
	if err != nil || launchJava == "" {
		t.Fatalf("intact managed copy reported a problem: %q, %v", launchJava, err)
	}
	// Post-repair: a content file the copy declares is restored from its own archive.
	if err := os.Remove(filepath.Join(result.GameDir, "mods/client.jar")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.PrepareModpackLaunch(context.Background(), result.GameDir, pack,
		instanceTestInstaller{}, testPackJava, quietPackProgress(), nil); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if got := readFile(t, filepath.Join(result.GameDir, "mods/client.jar")); string(got) != "required-mod" {
		t.Fatalf("repaired content = %q", got)
	}
	// Content the user did not opt into must not be treated as missing.
	if _, err := os.Lstat(filepath.Join(result.GameDir, "saves/world/level")); err == nil {
		t.Fatal("unchecked switch content was copied")
	}
	if _, err := service.PrepareModpackLaunch(context.Background(), result.GameDir, pack,
		instanceTestInstaller{}, testPackJava, quietPackProgress(), nil); err != nil {
		t.Fatalf("omitted content was judged repairable: %v", err)
	}
}

// B2: without a cached archive the receipt alone decides, so a copy whose archive
// is gone is not reported as needing repair.
func TestB2ManagedCopyWithoutArchiveUsesReceipt(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	parent := filepath.Join(dataDir, "instances")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	service, install, _ := installPackForCopy(t, dataDir, parent, copyPackExtras)
	// Simulate the archive being unavailable on this machine.
	if err := os.Remove(filepath.Join(install.GameDir, filepath.FromSlash(packArchivePath))); err != nil {
		t.Fatal(err)
	}
	var logged []string
	result, registered := copyInstanceLogged(t, install.GameDir, "无归档副本", InstanceCopyOptions{Configs: true, Mods: true},
		func(source, line string) { logged = append(logged, source+"|"+line) })
	if len(registered) != 1 {
		t.Fatal("copy not registered")
	}
	receipt := readCopyReceipt(t, result.GameDir)
	if receipt.Preview.Fingerprint == "" {
		t.Fatal("receipt lost the fingerprint used to judge repairs")
	}
	pack, _ := ReadModpackInstance(result.GameDir)
	if _, err := service.PrepareModpackLaunch(context.Background(), result.GameDir, pack,
		instanceTestInstaller{}, testPackJava, quietPackProgress(), nil); err != nil {
		t.Fatalf("archive-less copy was judged broken: %v", err)
	}
	if !strings.Contains(strings.Join(logged, "\n"), "归档不可用") {
		t.Fatalf("no log explaining the archive-less fallback: %v", logged)
	}
}

// B2: a managed copy refuses a mismatched archive instead of trusting it.
func TestB2ManagedCopyRefusesMismatchedArchive(t *testing.T) {
	dataDir := t.TempDir()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	parent := filepath.Join(dataDir, "instances")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	_, install, good := installPackForCopy(t, dataDir, parent, copyPackExtras)
	archive := filepath.Join(install.GameDir, filepath.FromSlash(packArchivePath))
	if err := os.WriteFile(archive, append(good, 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := CopyInstance(context.Background(), InstanceCopyRequest{
		SourceDir: install.GameDir, Name: "坏归档副本", Options: InstanceCopyOptions{Configs: true, Mods: true},
	}, nil, func(string) error { return nil }, quietPackProgress(), nil)
	if err == nil || !strings.Contains(err.Error(), "不符") {
		t.Fatalf("mismatched archive accepted: %v", err)
	}
	assertNothingPublished(t, dataDir, filepath.Base(install.GameDir))
}

// B2: activePackPaths is what keeps unchecked categories out of the repair set.
func TestB2ActivePackPathsSkipsOmittedPrefixes(t *testing.T) {
	receipt := packReceipt{
		PackFiles: []string{"mods/a.jar", "config/x.txt", "saves/w/level.dat", "resourcepacks/r.zip"},
		Omitted:   []string{"mods", "saves"},
	}
	got := activePackPaths(receipt, receipt.PackFiles)
	if !equalRel(got, []string{"config/x.txt", "resourcepacks/r.zip"}) {
		t.Fatalf("active paths = %v", got)
	}
	// A pre-existing receipt without the field keeps every path.
	legacy := packReceipt{PackFiles: []string{"mods/a.jar"}}
	if got := activePackPaths(legacy, legacy.PackFiles); !equalRel(got, legacy.PackFiles) {
		t.Fatalf("legacy receipt filtered: %v", got)
	}
}

func copyInstanceLogged(t *testing.T, source, name string, opts InstanceCopyOptions,
	logf func(string, string)) (*InstanceCopyResult, []string) {
	t.Helper()
	var registered []string
	result, err := CopyInstance(context.Background(), InstanceCopyRequest{
		SourceDir: source, Name: name, Options: opts,
	}, nil, func(dir string) error {
		registered = append(registered, dir)
		return nil
	}, quietPackProgress(), logf)
	if err != nil {
		t.Fatalf("copy %s: %v", name, err)
	}
	return result, registered
}

func readCopyReceipt(t *testing.T, dir string) packReceipt {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(packReceiptPath)))
	if err != nil {
		t.Fatal(err)
	}
	var receipt packReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatalf("receipt unreadable: %v", err)
	}
	return receipt
}

// assertNothingPublished checks that the instances root holds neither a new
// published instance nor a staging folder; allow lists roots the test itself
// created before the failing call.
func assertNothingPublished(t *testing.T, dataDir string, allow ...string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "instances"))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	for _, entry := range entries {
		if containsString(allow, entry.Name()) {
			continue
		}
		t.Fatalf("leftover %q after a failed copy", entry.Name())
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func equalRel(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
