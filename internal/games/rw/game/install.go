package game

import (
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	supportedGameSHA256 = "8a550a37e2d8a5430866090d4e7d5892f9010b47f52a5a09350fc66c620deec9"
	maxGameJarSize      = 32 << 20
)

type Installation struct {
	root string
}

// FindInstallation validates the minimum layout needed for stock startup.
// It does not restrict stock startup to the pinned enhanced build.
func FindInstallation(dir string) (Installation, error) {
	if runtime.GOOS != "linux" {
		return Installation{}, errors.New("RW launch is available only on Linux")
	}
	if dir == "" {
		return Installation{}, errors.New("select a Rusted Warfare installation")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return Installation{}, errors.New("invalid Rusted Warfare installation path")
	}
	i := Installation{root: root}
	if err := i.requireFile("rustedWarfareLinux.sh", true); err != nil {
		return Installation{}, err
	}
	if err := i.requireFile("game-lib.jar", false); err != nil {
		return Installation{}, err
	}
	return i, nil
}

func (i Installation) OriginalCommand() (*exec.Cmd, error) {
	if err := i.requireFile("rustedWarfareLinux.sh", true); err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(i.root, "rustedWarfareLinux.sh"))
	cmd.Dir = i.root
	return cmd, nil
}

// CheckOnlineRuntime verifies the version-pinned game and the bundled JVM.
// Actual hook readiness is checked separately by per-launch authentication.
func (i Installation) CheckOnlineRuntime() error {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("online RW launch requires Linux x86-64")
	}
	if err := i.requireFile("game-lib.jar", false); err != nil {
		return err
	}
	for _, dir := range []string{"libs", "assets", "font", "res"} {
		info, err := os.Stat(filepath.Join(i.root, dir))
		if err != nil || !info.IsDir() {
			return fmt.Errorf("RW installation is missing directory %s", dir)
		}
	}
	jar, err := os.Open(filepath.Join(i.root, "game-lib.jar"))
	if err != nil {
		return errors.New("cannot read RW game-lib.jar")
	}
	defer jar.Close()
	hash := sha256.New()
	if n, err := io.Copy(hash, io.LimitReader(jar, maxGameJarSize+1)); err != nil || n > maxGameJarSize {
		return errors.New("cannot fingerprint RW game-lib.jar")
	}
	if hex.EncodeToString(hash.Sum(nil)) != supportedGameSHA256 {
		return errors.New("online RW launch requires Rusted Warfare 1.15 build 176")
	}
	java := filepath.Join("jvm-linux", "bin", "java")
	if err := i.requireFile(java, true); err != nil {
		return err
	}
	runtimeFile, err := elf.Open(filepath.Join(i.root, java))
	if err != nil {
		return errors.New("RW bundled JVM is not a Linux executable")
	}
	defer runtimeFile.Close()
	if runtimeFile.Machine != elf.EM_X86_64 || runtimeFile.Class != elf.ELFCLASS64 ||
		(runtimeFile.Type != elf.ET_EXEC && runtimeFile.Type != elf.ET_DYN) {
		return errors.New("RW bundled JVM is not a Linux x86-64 executable")
	}
	return nil
}

func (i Installation) requireFile(relative string, executable bool) error {
	if i.root == "" {
		return errors.New("no Rusted Warfare installation selected")
	}
	info, err := os.Stat(filepath.Join(i.root, relative))
	if err != nil || !info.Mode().IsRegular() || (executable && info.Mode().Perm()&0111 == 0) {
		return fmt.Errorf("RW installation has a missing or unusable %s", relative)
	}
	return nil
}
func enhancedEnvironment(parent []string) []string {
	env := make([]string, 0, len(parent)+1)
	for _, entry := range parent {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "_JAVA_OPTIONS", "JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS",
			"LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT":
			continue
		}
		env = append(env, entry)
	}
	return append(env, "LD_LIBRARY_PATH=.")
}
