package game

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// Steam writes one quoted library path per entry in libraryfolders.vdf.
// Read the installation name from the game's own manifest (AppID 647960).
var paths = regexp.MustCompile(`(?mi)^\s*"path"\s+("(?:[^"\\]|\\.)*")`)
var installDir = regexp.MustCompile(`(?mi)^\s*"installdir"\s+"([^"/]+)"`)

func Discover(home string) string {
	for _, folder := range []string{".local/share/Steam", ".steam/steam", ".var/app/com.valvesoftware.Steam/.local/share/Steam"} {
		base := filepath.Join(home, folder)
		libs := []string{base}
		vdf, _ := os.ReadFile(filepath.Join(base, "steamapps", "libraryfolders.vdf"))
		for _, m := range paths.FindAllSubmatch(vdf, -1) {
			if p, err := strconv.Unquote(string(m[1])); err == nil && filepath.IsAbs(p) {
				libs = append(libs, p)
			}
		}
		for _, lib := range libs {
			apps := filepath.Join(lib, "steamapps")
			manifest, _ := os.ReadFile(filepath.Join(apps, "appmanifest_647960.acf"))
			name := "Rusted Warfare"
			if m := installDir.FindSubmatch(manifest); m != nil && string(m[1]) != ".." && string(m[1]) != "." {
				name = string(m[1])
			}
			dir := filepath.Join(apps, "common", name)
			if _, err := FindInstallation(dir); err == nil {
				return dir
			}
		}
	}
	return ""
}
