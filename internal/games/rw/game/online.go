package game

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed all:agent
var agent embed.FS

func HasAgent() bool {
	_, err := agent.ReadFile("agent/rw.jar")
	return err == nil
}

// ArmorialCredential is written only to the game's anonymous stdin pipe.
type ArmorialCredential struct {
	Issuer    string `json:"issuer"`
	ProfileID string `json:"profile_id"`
	LaunchID  string `json:"launch_id"`
	Token     string `json:"rw_token"`
}

func (i Installation) StartArmorial(ctx context.Context, root string, credential ArmorialCredential, lock *os.File) (*GameProcess, error) {
	if err := i.CheckOnlineRuntime(); err != nil {
		return nil, err
	}
	if ctx.Err() != nil || !strings.HasPrefix(root, "https://") || strings.ContainsAny(root, " \t\n\r\\") {
		return nil, errNotReady
	}
	jar, err := agent.ReadFile("agent/rw.jar")
	if err != nil {
		return nil, errNotReady
	}
	dir, err := os.MkdirTemp("", fmt.Sprintf("samuel-rw-%.12x-*", sha256.Sum256(jar)))
	if err != nil {
		return nil, errNotReady
	}
	var child *GameProcess
	defer func() {
		if child == nil {
			os.RemoveAll(dir)
			return
		}
		go func() { <-child.Done(); os.RemoveAll(dir) }()
	}()
	adapter := filepath.Join(dir, "agent.jar")
	settings := filepath.Join(dir, "rw.properties")
	if !filepath.IsAbs(dir) || strings.Contains(dir, "=") || os.WriteFile(adapter, jar, 0600) != nil ||
		os.WriteFile(settings, []byte("api_root="+root+"\ncredential_input=stdin\n"), 0600) != nil {
		return nil, errNotReady
	}
	cmd := exec.Command(filepath.Join(i.root, "jvm-linux", "bin", "java"),
		"-Dfile.encoding=UTF-8", "-Djava.library.path=.",
		"-javaagent:"+adapter+"=armorial-rw="+settings,
		"-cp", "game-lib.jar:libs/*", "com.corrodinggames.rts.java.Main", "-nologfile")
	cmd.Dir = i.root
	cmd.ExtraFiles = []*os.File{lock}
	cmd.Env = enhancedEnvironment(cmd.Environ())
	child, err = handoff(ctx, cmd, credential)
	return child, err
}

func handoff(ctx context.Context, cmd *exec.Cmd, credential ArmorialCredential) (*GameProcess, error) {
	frame := struct {
		Version int    `json:"v"`
		Type    string `json:"type"`
		ArmorialCredential
	}{1, "rw.launch", credential}
	data, err := json.Marshal(frame)
	if err != nil || len(data) > 4096 {
		return nil, errNotReady
	}
	defer clear(data)
	packet := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	packet = append(packet, data...)
	defer clear(packet)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, errNotReady
	}
	defer stdin.Close()
	ready := &armorialReadiness{done: make(chan struct{})}
	cmd.Stdout = ready
	if ctx.Err() != nil || cmd.Start() != nil {
		return nil, errNotReady
	}
	game := trackProcess(cmd)
	keep := false
	defer func() {
		if !keep {
			_ = cmd.Process.Kill()
			_ = game.Wait()
		}
	}()
	// The frame fits the bounded Linux pipe. Closing the writer is part of
	// the credential handoff and lets premain enforce exactly one frame.
	if ctx.Err() != nil {
		return nil, errNotReady
	}
	n, err := stdin.Write(packet)
	closeErr := stdin.Close()
	if err != nil || n != len(packet) || closeErr != nil {
		return nil, errNotReady
	}
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-game.Done():
		return nil, errNotReady
	case <-timeout.C:
		return nil, errNotReady
	case <-ready.done:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		keep = true
		return game, nil
	}
}

type armorialReadiness struct {
	done     chan struct{}
	line     []byte
	reported bool
}

func (r *armorialReadiness) Write(data []byte) (int, error) {
	const ready = "[RW-Mod-Injector] Armorial RW ready."
	if r.reported {
		return len(data), nil
	}
	for _, b := range data {
		if b == '\n' {
			if bytes.Equal(bytes.TrimSuffix(r.line, []byte("\r")), []byte(ready)) {
				close(r.done)
				r.reported = true
				return len(data), nil
			}
			r.line = r.line[:0]
		} else if len(r.line) <= len(ready)+1 {
			r.line = append(r.line, b)
		}
	}
	return len(data), nil
}
