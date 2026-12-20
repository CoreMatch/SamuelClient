package main

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"time"

	"HRPMLW/internal/database"
	"HRPMLW/internal/models"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/session"

	ipc "github.com/CoreMatch/SamuelClient/desktopipc"
)

const (
	gameMinecraft = "minecraft"
	gameRW        = "rw"
)

const (
	settingActiveGame        = "shell.active_game"
	settingMinecraftProvider = "minecraft.provider"
	settingMicrosoftAccount  = "microsoft.account"
)

// GameOperation is the host-visible state of one game-owned background task.
type GameOperation struct {
	ID       string    `json:"id"`
	GameID   string    `json:"game_id"`
	Kind     string    `json:"kind"`
	State    string    `json:"state"`
	Target   string    `json:"target,omitempty"`
	Progress *float64  `json:"progress,omitempty"`
	Message  string    `json:"message,omitempty"`
	Started  time.Time `json:"-"`
}

// GameSnapshot is the host-owned view of one peer game workspace.
type GameSnapshot struct {
	ID              string         `json:"id"`
	Available       bool           `json:"available"`
	Installed       bool           `json:"installed"`
	Compatible      bool           `json:"compatible,omitempty"`
	Running         bool           `json:"running"`
	Version         string         `json:"version,omitempty"`
	Directory       string         `json:"directory,omitempty"`
	Issue           string         `json:"issue,omitempty"`
	SelectedProfile string         `json:"selected_profile,omitempty"`
	Operation       *GameOperation `json:"operation,omitempty"`
}

// MicrosoftAccount is the independent Microsoft Minecraft identity metadata.
type MicrosoftAccount struct {
	ID       string `json:"id"`
	UUID     string `json:"uuid"`
	Username string `json:"username"`
}

// AccountSnapshot is the single Armorial owner surface of the shell.
type AccountSnapshot struct {
	SignedIn     bool              `json:"signed_in"`
	Subject      string            `json:"subject,omitempty"`
	CleanupError string            `json:"cleanup_error,omitempty"`
	Microsoft    *MicrosoftAccount `json:"microsoft,omitempty"`
}

// ShellSnapshot is published by the host and restored after navigation or a
// WebView reload.
type ShellSnapshot struct {
	ActiveGame         string          `json:"active_game,omitempty"`
	MinecraftProvider  string          `json:"minecraft_provider"`
	MicrosoftAvailable bool            `json:"microsoft_available"`
	Games              []GameSnapshot  `json:"games"`
	Account            AccountSnapshot `json:"account"`
}

// microsoftLoginAvailable gates the independent Microsoft identity entry. The
// public release hides it until real Azure credentials are configured;
// development builds keep it for local mock testing.
var microsoftLoginAvailable = ipc.Channel == "development"

func getSetting(key string) string {
	if database.GetDB() == nil {
		return ""
	}
	setting, err := repository.NewSettingRepository().Get(key)
	if err != nil {
		return ""
	}
	return setting.Value
}

func setSetting(key, value, settingType, description string) error {
	if database.GetDB() == nil {
		return errors.New("settings database unavailable")
	}
	return repository.NewSettingRepository().Set(key, value, settingType, description)
}

func (a *App) microsoftAccount() *MicrosoftAccount {
	raw := getSetting(settingMicrosoftAccount)
	if raw == "" {
		return nil
	}
	var acc MicrosoftAccount
	if json.Unmarshal([]byte(raw), &acc) != nil || acc.ID == "" || acc.UUID == "" || acc.Username == "" {
		return nil
	}
	if a.tokenStore == nil {
		return nil
	}
	pair, err := a.tokenStore.Get(acc.ID)
	if err != nil || normalizeProfileID(pair.Profile) != normalizeProfileID(acc.UUID) {
		return nil
	}
	return &acc
}

func (a *App) saveMicrosoftAccount(acc MicrosoftAccount) error {
	raw, err := json.Marshal(acc)
	if err != nil {
		return err
	}
	return setSetting(settingMicrosoftAccount, string(raw), "json", "Independent Microsoft Minecraft account")
}

func (a *App) clearMicrosoftAccount() {
	_ = repository.NewSettingRepository().Delete(settingMicrosoftAccount)
}

func (a *App) minecraftProvider() string {
	provider := getSetting(settingMinecraftProvider)
	if provider != "microsoft" || !microsoftLoginAvailable {
		return "armorial"
	}
	return provider
}

func (a *App) shellSnapshot() ShellSnapshot {
	snap := ShellSnapshot{
		ActiveGame:         getSetting(settingActiveGame),
		MinecraftProvider:  a.minecraftProvider(),
		MicrosoftAvailable: microsoftLoginAvailable,
	}
	if snap.ActiveGame != gameMinecraft && snap.ActiveGame != gameRW {
		snap.ActiveGame = ""
	}
	owner := ""
	account := AccountSnapshot{Microsoft: a.microsoftAccount()}
	if a.desktop != nil {
		subject, err := a.desktop.Subject()
		switch {
		case err == nil:
			owner = subject
			account.SignedIn = true
			account.Subject = subject
		case errors.Is(err, session.ErrLoginRequired):
		default:
			account.CleanupError = err.Error()
		}
	}
	snap.Account = account
	snap.Games = []GameSnapshot{a.minecraftGameSnapshot(owner), a.rwGameSnapshot(owner)}
	return snap
}

func (a *App) minecraftGameSnapshot(owner string) GameSnapshot {
	g := GameSnapshot{
		ID:        gameMinecraft,
		Available: runtime.GOOS == "linux" || runtime.GOOS == "windows",
	}
	if owner != "" {
		g.SelectedProfile = getSetting(minecraftKey(owner))
	}
	if a.launcherService != nil {
		for _, dir := range a.launcherService.GameDirs() {
			if len(scanInstalledVersions(dir)) > 0 {
				g.Installed = true
				break
			}
		}
		runs := a.launcherService.RunningRuns()
		if len(runs) > 0 {
			run := runs[0]
			for _, candidate := range runs[1:] {
				if candidate.StartedAt.Before(run.StartedAt) {
					run = candidate
				}
			}
			g.Running = true
			g.Version = run.VersionID
			g.Directory = run.GameDir
			g.Operation = &GameOperation{
				ID: run.LaunchID, GameID: gameMinecraft, Kind: "launch", State: "running",
				Target: run.VersionID + " @ " + run.GameDir,
			}
		}
	}
	if g.Operation == nil {
		a.opMu.Lock()
		var preparing, failed *GameOperation
		for _, op := range a.launchOps {
			if op.State == "preparing" && (preparing == nil || op.Started.After(preparing.Started)) {
				preparing = op
			}
			if op.State == "failed" && (failed == nil || op.Started.After(failed.Started)) {
				failed = op
			}
		}
		chosen := preparing
		if chosen == nil {
			chosen = failed
		}
		if chosen != nil {
			copyOp := *chosen
			g.Operation = &copyOp
			if g.Version == "" {
				g.Version = stringsBeforeSpace(copyOp.Target)
			}
		}
		a.opMu.Unlock()
	}
	if g.Operation == nil {
		a.taskMu.Lock()
		for i := len(a.taskOrder) - 1; i >= 0; i-- {
			task := a.tasks[a.taskOrder[i]]
			if task == nil || (task.Status != taskStatusRunning && task.Status != taskStatusCancelling) {
				continue
			}
			op := &GameOperation{
				ID: task.ID, GameID: gameMinecraft, Kind: "install", State: task.Status,
				Target: task.VersionID, Message: task.Error,
			}
			if task.Total > 0 {
				progress := float64(task.Downloaded) / float64(task.Total)
				op.Progress = &progress
			}
			g.Operation = op
			break
		}
		a.taskMu.Unlock()
	}
	return g
}

func stringsBeforeSpace(value string) string {
	for i := 0; i < len(value); i++ {
		if value[i] == ' ' {
			return value[:i]
		}
	}
	return value
}

func (a *App) rwGameSnapshot(owner string) GameSnapshot {
	state := a.warfare.State(owner)
	g := GameSnapshot{
		ID: gameRW, Available: state.Supported, Installed: state.Installed, Compatible: state.Compatible,
		Running: state.Running, Directory: state.Directory, Issue: state.Issue, SelectedProfile: state.Selected,
	}
	if state.OperationID != "" && state.OperationState != "" {
		g.Operation = &GameOperation{
			ID: state.OperationID, GameID: gameRW, Kind: "launch", State: state.OperationState,
			Target: state.Directory, Message: state.Issue,
		}
	}
	return g
}

// publishGameSnapshot emits the host snapshot whenever its serialized value
// changes. It is called after mutations and from the host ticker so process
// exits are observed independently of any mounted view.
func (a *App) publishGameSnapshot() {
	if a.ctx == nil {
		return
	}
	snap := a.shellSnapshot()
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	a.snapshotMu.Lock()
	if string(raw) == a.snapshotJSON {
		a.snapshotMu.Unlock()
		return
	}
	a.snapshotJSON = string(raw)
	a.snapshotMu.Unlock()
	a.emit("game:snapshot", snap)
}

func (a *App) startGameHostLoop(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(700 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.publishGameSnapshot()
			}
		}
	}()
}

// GetShellSnapshot returns the host-owned workspace and operation snapshot.
func (a *App) GetShellSnapshot() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: a.shellSnapshot()}
}

// SetActiveGame persists the last deliberately visited game workspace.
func (a *App) SetActiveGame(gameID string) *models.ApiResponse {
	if gameID != gameMinecraft && gameID != gameRW {
		return &models.ApiResponse{Success: false, Error: "unknown game workspace"}
	}
	if err := setSetting(settingActiveGame, gameID, "string", "Last visited game workspace"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	a.publishGameSnapshot()
	return &models.ApiResponse{Success: true, Data: map[string]any{"active_game": gameID}}
}

// SetMinecraftProvider persists the explicitly selected Minecraft identity
// provider ("armorial" or "microsoft").
func (a *App) SetMinecraftProvider(provider string) *models.ApiResponse {
	if provider != "armorial" && provider != "microsoft" {
		return &models.ApiResponse{Success: false, Error: "unknown Minecraft provider"}
	}
	if provider == "microsoft" && !microsoftLoginAvailable {
		return &models.ApiResponse{Success: false, Error: "Microsoft 登录在当前版本不可用"}
	}
	if err := setSetting(settingMinecraftProvider, provider, "string", "Selected Minecraft identity provider"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	a.publishGameSnapshot()
	return &models.ApiResponse{Success: true, Data: map[string]any{"provider": provider}}
}

// CancelGameOperation routes cancellation to the owning game module.
func (a *App) CancelGameOperation(gameID, operationID string) *models.ApiResponse {
	if operationID == "" {
		return &models.ApiResponse{Success: false, Error: "operation id is required"}
	}
	switch gameID {
	case gameMinecraft:
		a.opMu.Lock()
		cancel := a.launchCancels[operationID]
		a.opMu.Unlock()
		if cancel != nil {
			cancel()
			return &models.ApiResponse{Success: true, Data: map[string]any{"cancelled": true}}
		}
		result := a.CancelInstall(operationID)
		if result.Success {
			if data, ok := result.Data.(map[string]interface{}); ok {
				return &models.ApiResponse{Success: true, Data: data}
			}
		}
		return &models.ApiResponse{Success: true, Data: map[string]any{"cancelled": false}}
	case gameRW:
		owner, _ := a.desktop.Subject()
		state := a.warfare.State(owner)
		if state.OperationID == operationID && state.OperationState == "preparing" {
			a.warfare.Cancel()
			return &models.ApiResponse{Success: true, Data: map[string]any{"cancelled": true}}
		}
		return &models.ApiResponse{Success: true, Data: map[string]any{"cancelled": false}}
	default:
		return &models.ApiResponse{Success: false, Error: "unknown game workspace"}
	}
}
