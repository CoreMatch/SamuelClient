// Command fakejava is the launch tests' stand-in for the java binary.
//
// It exists so the spec 0012 §8 acceptance tests can run a real, short-lived
// process on Windows as well as on POSIX: a shell script cannot do that, and
// the behaviour must not depend on /proc, POSIX permission bits or command
// string concatenation.
//
// The test copies this binary to a unique path and writes the JSON below next
// to it as "<binary path>.json"; the launcher then starts it with the real
// Minecraft argument list, which fakejava ignores apart from the dump.
//
//	{"exit_code": 7, "argv_dump": "/tmp/argv", "stdout": ["a"], "stderr": ["b"],
//	 "delay_ms": 250}
//
// A missing config means "do nothing and exit 0" so an unconfigured fixture is
// still a usable java stub.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

type config struct {
	ExitCode int      `json:"exit_code"`
	ArgvDump string   `json:"argv_dump"`
	Stdout   []string `json:"stdout"`
	Stderr   []string `json:"stderr"`
	DelayMS  int64    `json:"delay_ms"`
}

// fixtureFailure is the exit code fakejava uses when the fixture itself is
// broken. No launch assertion accepts it, so a misconfiguration fails loudly
// instead of masquerading as a game exit.
const fixtureFailure = 97

func main() {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fakejava: resolve own path: %v\n", err)
		os.Exit(fixtureFailure)
	}
	cfg := readConfig(self + ".json")

	if cfg.ArgvDump != "" {
		// NUL-separated, the same shape the POSIX shell fixture writes.
		if err := os.WriteFile(cfg.ArgvDump, []byte(strings.Join(os.Args[1:], "\x00")), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "fakejava: write argv dump: %v\n", err)
			os.Exit(fixtureFailure)
		}
	}
	for _, line := range cfg.Stdout {
		fmt.Fprintln(os.Stdout, line)
	}
	for _, line := range cfg.Stderr {
		fmt.Fprintln(os.Stderr, line)
	}
	if cfg.DelayMS > 0 {
		time.Sleep(time.Duration(cfg.DelayMS) * time.Millisecond)
	}
	os.Exit(cfg.ExitCode)
}

func readConfig(path string) config {
	cfg := config{}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cfg
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fakejava: read config: %v\n", err)
		os.Exit(fixtureFailure)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "fakejava: parse config: %v\n", err)
		os.Exit(fixtureFailure)
	}
	return cfg
}
