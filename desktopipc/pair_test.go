//go:build peerintegration && (linux || windows)

package desktopipc

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Compile a throwaway development pair without giving CI access to signing keys.
func TestPeerPair(t *testing.T) {
	dir := t.TempDir()
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	original, err := filepath.Abs("development.go")
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "development.go")
	source := fmt.Sprintf("package desktopipc\nconst Channel = \"development\"\nconst pinnedKey = \"%x\"\n", pub)
	if err = os.WriteFile(replacement, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"Replace": map[string]string{original: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	if err = os.WriteFile(overlay, data, 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "peer.exe")
	if out, err := exec.Command("go", "test", "-overlay", overlay, "-tags", "peerdev", "-c", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	raw, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	command := func(product string) *exec.Cmd {
		path := filepath.Join(dir, product+".exe")
		if err := os.WriteFile(path, raw, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = seal(f, product, "test", runtime.GOOS+"-"+runtime.GOARCH, private, fmt.Sprintf("%x", pub), "development"); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(path, "-test.run", "^TestSignedTransport$", "-test.timeout", "12s")
		cmd.Env = append(os.Environ(), "HA_TEST_PEER="+product)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd
	}
	server, client := command(Launcher), command(Arena)
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if err = client.Run(); err != nil {
		t.Error(err)
	}
	if err = server.Wait(); err != nil {
		t.Fatal(err)
	}

	for _, op := range []string{rejected, handoff} {
		t.Run(op, func(t *testing.T) {
			marker := filepath.Join(dir, op+".ready")
			run := func(original *exec.Cmd) *exec.Cmd {
				cmd := exec.Command(original.Path, "-test.run", "^TestSignedDisconnect$", "-test.timeout", "12s")
				cmd.Env = append(original.Env, "HA_PENDING_OP="+op, "HA_START_MARKER="+marker)
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
				return cmd
			}
			host := run(server)
			if err := host.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if host.ProcessState == nil {
					host.Process.Kill()
					host.Wait()
				}
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("launcher failed to start")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := run(client).Run(); err != nil {
				t.Fatal(err)
			}
			if exit, ok := host.Wait().(*exec.ExitError); !ok || exit.ExitCode() != 42 {
				t.Fatal("launcher did not exit in operation")
			}
		})
	}
}
