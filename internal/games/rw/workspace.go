package rw

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"HRPMLW/internal/database"
	"HRPMLW/internal/games/rw/game"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/session"
)

type Workspace struct {
	mu          sync.Mutex
	running     *game.GameProcess
	exitIssue   string
	dir         string
	initialized bool
	cancelMu    sync.Mutex
	cancel      context.CancelFunc
	launching   bool
	launchID    string
	launchState string
}

type State struct {
	Supported      bool   `json:"supported"`
	Directory      string `json:"directory"`
	Installed      bool   `json:"installed"`
	Compatible     bool   `json:"compatible"`
	Running        bool   `json:"running"`
	OperationID    string `json:"operation_id,omitempty"`
	OperationState string `json:"operation_state,omitempty"`
	Issue          string `json:"issue"`
	Selected       string `json:"selected"`
}

func setting(key string) string {
	if database.GetDB() != nil {
		if value, err := repository.NewSettingRepository().Get(key); err == nil {
			return value.Value
		}
	}
	return ""
}

func save(key, value string) error {
	if database.GetDB() == nil {
		return errors.New("settings database unavailable")
	}
	return repository.NewSettingRepository().Set(key, value, "string", "Rusted Warfare")
}

func profileKey(subject string) string { return "rw.gyllir.mcnb.dev.profile." + subject }

func (a *Workspace) SelectProfile(ctx context.Context, auth *session.Client, subject, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	profiles, err := Profiles(ctx, auth, subject)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		if p.ID == id {
			owner, err := auth.Subject()
			if err != nil || owner != subject {
				return session.ErrLoginRequired
			}
			return save(profileKey(subject), id)
		}
	}
	return errors.New("请重新选择铁锈战争角色")
}

func (a *Workspace) reap() {
	if a.running == nil {
		return
	}
	select {
	case <-a.running.Done():
		if a.running.Wait() != nil {
			a.exitIssue = "游戏异常退出，请检查安装文件和图形驱动。"
			a.launchState = "failed"
		} else {
			a.launchState = "exited"
		}
		a.running = nil
	default:
	}
}

func (a *Workspace) State(subject string) State {
	a.mu.Lock()
	defer a.mu.Unlock()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return State{}
	}
	if !a.initialized {
		a.initialized = true
		a.dir = setting("rw.installation")
		if a.dir == "" {
			if dir, err := os.UserConfigDir(); err == nil {
				raw, _ := os.ReadFile(filepath.Join(dir, "rw-launcher", "installation"))
				if _, err = game.FindInstallation(string(raw)); err == nil && filepath.IsAbs(string(raw)) {
					a.dir = string(raw)
				}
			}
			if a.dir == "" {
				a.dir = discover()
			}
			if a.dir != "" {
				_ = save("rw.installation", a.dir)
			}
		}
	}
	installation, err := game.FindInstallation(a.dir)
	return State{Supported: true, Directory: a.dir, Installed: err == nil, Compatible: err == nil && game.HasAgent() && installation.CheckOnlineRuntime() == nil, Running: a.gameRunning(), OperationID: a.launchID, OperationState: a.launchState, Issue: a.exitIssue, Selected: setting(profileKey(subject))}
}

func discover() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return game.Discover(home)
}

func (a *Workspace) Choose(dir string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gameRunning() {
		return errRunning
	}
	if dir == "" {
		dir = discover()
	}
	if _, err := game.FindInstallation(dir); err != nil || !filepath.IsAbs(dir) {
		return errors.New("请选择包含 game-lib.jar 和 rustedWarfareLinux.sh 的游戏目录。")
	}
	if err := save("rw.installation", dir); err != nil {
		return err
	}
	a.dir = dir
	a.initialized = true
	a.exitIssue = ""
	return nil
}

func (a *Workspace) Cancel() {
	a.cancelMu.Lock()
	defer a.cancelMu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

// Launching reports whether an online launch is still preparing.
func (a *Workspace) Launching() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.launching
}

// Launch starts Rusted Warfare through Gyllir for the Armorial owner. There is
// no offline or Original launch path.
func (a *Workspace) Launch(ctx context.Context, auth *session.Client, subject, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reap()
	if a.running != nil {
		return errRunning
	}
	if id == "" {
		return errors.New("请选择有效的铁锈战争角色。")
	}
	lock, err := a.acquire()
	if err != nil {
		return err
	}
	defer lock.Close()
	installation, err := game.FindInstallation(a.dir)
	if err != nil {
		return err
	}
	a.exitIssue = ""
	if err = installation.CheckOnlineRuntime(); err != nil {
		return err
	}
	if !game.HasAgent() {
		return errors.New("missing bundled RW injector")
	}
	ctx, cancel := context.WithCancel(ctx)
	a.cancelMu.Lock()
	a.cancel = cancel
	a.cancelMu.Unlock()
	defer func() { cancel(); a.cancelMu.Lock(); a.cancel = nil; a.cancelMu.Unlock() }()
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	a.launching = true
	a.launchID = hex.EncodeToString(nonce[:])
	a.launchState = "preparing"
	defer func() { a.launching = false }()
	err = launchOnline(ctx, auth, subject, id, func(cred game.ArmorialCredential) error {
		a.running, err = installation.StartArmorial(ctx, root, cred, lock)
		return err
	})
	if err != nil {
		a.launchState = "failed"
	} else {
		a.launchState = "running"
	}
	return err
}
