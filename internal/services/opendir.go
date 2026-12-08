package services

// "Open folder" for the instance library (spec 0012 §5.4).
//
// Only a game root the launcher already knows about can be opened: the path
// must be absolute and normalizable, registered in GameDirs(), and present on
// disk. The folder is handed to the platform file manager as a single argv
// entry — never through a shell — so metacharacters in a path cannot turn the
// feature into command execution. When no file manager backend answers, the
// caller still gets the resolved path back so it can be copied manually.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"HRPMLW/internal/models"
)

// unsupportedPathChars are shell control characters rejected outright. They are
// never needed in a registered game root and rejecting them keeps the
// validation honest even if a future caller assembles paths from text.
const unsupportedPathChars = ";|&$`><\n\r\x00"

// OpenFileManager launches the platform file manager on dir. It is a variable
// so binding tests can replace the real spawn with a fake.
var OpenFileManager = openFileManager

func openFileManager(dir string) error {
	var cmdName string
	switch runtime.GOOS {
	case "windows":
		cmdName = "explorer.exe"
	case "darwin":
		cmdName = "open"
	default:
		cmdName = "xdg-open"
	}
	path, err := exec.LookPath(cmdName)
	if err != nil {
		return fmt.Errorf("no file manager handler (%s) is available on this system", cmdName)
	}
	// One argument, no shell: dir is passed to the child process verbatim.
	err = exec.Command(path, dir).Run()
	if err == nil && runtime.GOOS == "windows" {
		return nil
	}
	if err != nil {
		// explorer.exe reports a non-zero exit code even when it opened the
		// folder, so only a "file not found" style failure is surfaced.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		return err
	}
	return nil
}

// OpenGameDir validates dir against the registered game roots and opens it in
// the system file manager. The resolved path is always part of the payload so
// the UI can offer it for copy-and-paste when opening fails.
func (l *LauncherService) OpenGameDir(dir string) *models.ApiResponse {
	failure := func(path, reason string) *models.ApiResponse {
		return &models.ApiResponse{
			Success: false,
			Error:   reason,
			Data:    map[string]interface{}{"path": path, "opened": false},
		}
	}

	if strings.ContainsAny(dir, unsupportedPathChars) {
		return failure("", "game folder path contains unsupported characters")
	}
	path, err := normalizeGameDir(dir)
	if err != nil {
		return failure(dir, err.Error())
	}

	resolved := ""
	for _, root := range l.GameDirs() {
		if sameGameDir(root, path) {
			resolved = root
			break
		}
	}
	if resolved == "" {
		return failure(path, "game folder is not one of the registered game folders")
	}
	if fi, err := os.Stat(resolved); err != nil || !fi.IsDir() {
		return failure(resolved, "game folder does not exist on disk")
	}

	if err := OpenFileManager(resolved); err != nil {
		return failure(resolved, fmt.Sprintf("could not open the game folder: %v", err))
	}
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"path": resolved, "opened": true,
	}}
}
