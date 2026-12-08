package services

// fakejava_fixture_test.go provides the "fake java" the spec 0012 §8 acceptance
// tests start instead of a real runtime. Two fixture kinds exist so every
// assertion can run natively where a process can run:
//
//   - helper: internal/services/testdata/fakejava, compiled once per test
//     binary and copied next to a JSON sidecar. Works on Windows and POSIX
//     without /proc, POSIX permission bits or shell string concatenation.
//   - script: the repo's existing POSIX shell-script pattern. Kept for the
//     cases a shell really is needed for (sending itself a signal); on Windows
//     those subtests skip with that reason instead of passing vacuously.
//
// Both kinds express the same fakeJavaSpec, so a case that runs on both
// platforms proves the launcher path and the fixture agree.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Fixture kind names.
const (
	fakeJavaScript = "script"
	fakeJavaHelper = "helper"
)

// fakeJavaSource is the package that holds the helper's main. The test binary
// runs with this package directory as its working directory, so the path is
// relative and identical on every OS.
const fakeJavaSource = "./testdata/fakejava"

// fakeJavaSpec is what the stand-in process does when the launcher runs it.
// scriptBody bypasses the spec for the POSIX-only cases the helper cannot
// express (self-signalling).
type fakeJavaSpec struct {
	exitCode   int
	argvDump   string
	stdout     []string
	stderr     []string
	delay      time.Duration
	scriptBody string
}

// fakeJavaKinds lists the fixture kinds usable on this OS.
func fakeJavaKinds() []string {
	if runtime.GOOS == "windows" {
		return []string{fakeJavaHelper}
	}
	return []string{fakeJavaScript, fakeJavaHelper}
}

// fakeJavaKindsFor narrows the kinds to those that can express spec.
func fakeJavaKindsFor(spec fakeJavaSpec) []string {
	if spec.scriptBody != "" {
		return []string{fakeJavaScript}
	}
	return fakeJavaKinds()
}

// newFakeJava builds one fixture of the given kind and returns its path.
func newFakeJava(t *testing.T, kind string, spec fakeJavaSpec) string {
	t.Helper()
	switch kind {
	case fakeJavaScript:
		return writeFakeJavaScript(t, spec)
	case fakeJavaHelper:
		if spec.scriptBody != "" {
			t.Fatalf("the helper fixture cannot run script body %q", spec.scriptBody)
		}
		return writeFakeJavaHelper(t, spec)
	default:
		t.Fatalf("unknown fake java fixture kind %q", kind)
		return ""
	}
}

func writeFakeJavaScript(t *testing.T, spec fakeJavaSpec) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture: a /bin/sh script is not an executable on Windows")
	}
	var body strings.Builder
	if spec.scriptBody != "" {
		body.WriteString(spec.scriptBody)
	} else {
		if spec.argvDump != "" {
			fmt.Fprintf(&body, "printf '%%s\\0' \"$@\" > %s\n", shellQuote(spec.argvDump))
		}
		for _, line := range spec.stdout {
			fmt.Fprintf(&body, "printf '%%s\\n' %s\n", shellQuote(line))
		}
		for _, line := range spec.stderr {
			fmt.Fprintf(&body, "printf '%%s\\n' %s >&2\n", shellQuote(line))
		}
		if spec.delay > 0 {
			fmt.Fprintf(&body, "sleep %s\n", strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", spec.delay.Seconds()), "0"), "."))
		}
		fmt.Fprintf(&body, "exit %d\n", spec.exitCode)
	}
	path := filepath.Join(t.TempDir(), "java")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body.String()), 0o755); err != nil {
		t.Fatalf("write fake java script: %v", err)
	}
	return path
}

// shellQuote wraps a value in single quotes so the script never depends on how
// the launcher spelled the argument list.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func writeFakeJavaHelper(t *testing.T, spec fakeJavaSpec) string {
	t.Helper()
	source, err := os.ReadFile(compiledFakeJava(t))
	if err != nil {
		t.Fatalf("read compiled fake java: %v", err)
	}
	name := "java"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, source, 0o755); err != nil {
		t.Fatalf("stage fake java helper: %v", err)
	}
	// The helper reads its behaviour from a sidecar named after itself, so two
	// fixtures with different exits never share state.
	cfg := struct {
		ExitCode int      `json:"exit_code"`
		ArgvDump string   `json:"argv_dump"`
		Stdout   []string `json:"stdout"`
		Stderr   []string `json:"stderr"`
		DelayMS  int64    `json:"delay_ms"`
	}{
		ExitCode: spec.exitCode,
		ArgvDump: spec.argvDump,
		Stdout:   spec.stdout,
		Stderr:   spec.stderr,
		DelayMS:  spec.delay.Milliseconds(),
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("encode fake java config: %v", err)
	}
	if err := os.WriteFile(path+".json", raw, 0o600); err != nil {
		t.Fatalf("write fake java config: %v", err)
	}
	return path
}

// fakeJavaBuild compiles the helper once per test binary; TestMain removes the
// directory through cleanupFakeJava.
var (
	fakeJavaBuild    = sync.OnceValues(compileFakeJava)
	fakeJavaBuildDir string
)

func compiledFakeJava(t *testing.T) string {
	t.Helper()
	path, err := fakeJavaBuild()
	if err != nil {
		t.Fatalf("build fake java helper: %v", err)
	}
	return path
}

func compileFakeJava() (string, error) {
	goTool, err := goToolPath()
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "samuelclient-fakejava")
	if err != nil {
		return "", err
	}
	fakeJavaBuildDir = dir
	path := filepath.Join(dir, "fakejava"+exeSuffix())
	// -buildvcs=false: this checkout is a worktree and must not stamp VCS info.
	cmd := exec.Command(goTool, "build", "-buildvcs=false", "-o", path, fakeJavaSource)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s build %s: %v: %s", goTool, fakeJavaSource, err, strings.TrimSpace(string(out)))
	}
	return path, nil
}

func cleanupFakeJava() {
	if fakeJavaBuildDir != "" {
		_ = os.RemoveAll(fakeJavaBuildDir)
	}
}

func goToolPath() (string, error) {
	if path, err := exec.LookPath("go"); err == nil {
		return path, nil
	}
	if root := strings.TrimSpace(os.Getenv("GOROOT")); root != "" {
		candidate := filepath.Join(root, "bin", "go"+exeSuffix())
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("go tool is neither on PATH nor under GOROOT")
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}
