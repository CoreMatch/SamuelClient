package game

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPipe(t *testing.T) {
	cred := ArmorialCredential{"issuer", "id", "launch", "secret"}
	out := t.TempDir() + "/packet"
	cmd := exec.Command("sh", "-c", `cat > "$1"; echo '[RW-Mod-Injector] Armorial RW ready.'`, "sh", out)
	p, err := handoff(t.Context(), cmd, cred)
	if err != nil || p.Wait() != nil {
		t.Fatal("handoff failed", err)
	}
	packet, err := os.ReadFile(out)
	if err != nil || len(packet) < 5 || int(binary.BigEndian.Uint32(packet)) != len(packet)-4 {
		t.Fatal("invalid frame")
	}
	var decoded map[string]any
	if json.Unmarshal(packet[4:], &decoded) != nil || len(decoded) != 6 || decoded["v"] != float64(1) || decoded["type"] != "rw.launch" || decoded["issuer"] != "issuer" || decoded["profile_id"] != "id" || decoded["launch_id"] != "launch" || decoded["rw_token"] != "secret" {
		t.Fatal("invalid frame shape")
	}
	if strings.Contains(strings.Join(append(cmd.Args, cmd.Env...), " "), "secret") {
		t.Fatal("secret leaked outside pipe")
	}
}

func TestFailedValidation(t *testing.T) {
	for _, script := range []string{`cat >/dev/null; echo '[RW-Mod-Injector] Armorial RW ready. extra'`, `exec sleep 10`} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		cmd := exec.Command("sh", "-c", script)
		p, err := handoff(ctx, cmd, ArmorialCredential{})
		cancel()
		if p != nil || err == nil || cmd.ProcessState == nil {
			t.Fatal("failed premain must reap child")
		}
	}
}
