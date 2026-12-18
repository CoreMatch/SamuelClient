package game

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestOriginalDoesNotRequirePinnedBuild(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("RW Linux launcher")
	}
	root := filepath.Join(t.TempDir(), "Rusted Warfare")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := FindInstallation(root); err == nil {
		t.Fatal("accepted a missing launcher")
	}
	script := filepath.Join(root, "rustedWarfareLinux.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n[ \"$#\" -eq 0 ] && pwd\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "game-lib.jar"), []byte("another build"), 0644); err != nil {
		t.Fatal(err)
	}
	i, err := FindInstallation(root)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := i.OriginalCommand()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != root {
		t.Fatalf("stock script did not run in the game directory: %q, %v", out, err)
	}
	for _, dir := range []string{"libs", "assets", "font", "res"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := i.CheckOnlineRuntime(); err == nil ||
		(runtime.GOARCH == "amd64" && !strings.Contains(err.Error(), "build 176")) {
		t.Fatalf("unexpected enhanced compatibility result: %v", err)
	}
}

func TestInstalledEnhancedRuntime(t *testing.T) {
	root := os.Getenv("RW_TEST_INSTALLATION")
	if root == "" {
		t.Skip("RW_TEST_INSTALLATION does not point to a local game")
	}
	i, err := FindInstallation(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.CheckOnlineRuntime(); err != nil {
		t.Fatal(err)
	}
}

func TestEnhancedEnvironmentIgnoresJVMAndLoaderOverrides(t *testing.T) {
	parent := []string{"DISPLAY=:1", "HOME=/home/player", "JAVA_TOOL_OPTIONS=-Djavax.net.ssl.trustStore=/other",
		"_JAVA_OPTIONS=-javaagent:other.jar", "JDK_JAVA_OPTIONS=other", "LD_LIBRARY_PATH=/other",
		"LD_PRELOAD=other.so", "LD_AUDIT=other.so"}
	want := []string{"DISPLAY=:1", "HOME=/home/player", "LD_LIBRARY_PATH=."}
	if got := enhancedEnvironment(parent); !slices.Equal(got, want) {
		t.Fatalf("unexpected game environment: %v", got)
	}
}

func TestSecondSteamLibrary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Steam discovery checks Linux shell executable permissions")
	}
	home := t.TempDir()
	primary := filepath.Join(home, ".local/share/Steam/steamapps")
	library := filepath.Join(home, "Steam Library")
	dir := filepath.Join(library, "steamapps/common/游戏")
	for _, p := range []string{primary, dir} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for p, data := range map[string]string{
		filepath.Join(primary, "libraryfolders.vdf"):               "\t\"path\"\t\t\"" + library + "\"\r\n",
		filepath.Join(library, "steamapps/appmanifest_647960.acf"): `"installdir" "游戏"`,
		filepath.Join(dir, "game-lib.jar"):                         "fixture",
		filepath.Join(dir, "rustedWarfareLinux.sh"):                "#!/bin/sh\n",
	} {
		if err := os.WriteFile(p, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if got := Discover(home); got != dir {
		t.Fatalf("Steam path %q", got)
	}
}
