package main

// bindings.go is the Wails binding surface of SamuelClient (ADR-0004).
//
// Every method on App that the frontend may call lives here. The frontend
// reaches these methods exclusively through the generated Wails bindings
// (frontend/wailsjs); there is no local HTTP listener involved. All methods
// return *models.ApiResponse so the frontend keeps one uniform response
// shape: { success, data, error }.
//
// Streaming (live launch logs, download progress) is pushed from Go to the
// frontend via Wails runtime events instead of HTTP polling. The event
// contract (ADR-0004):
//
//   - "launcher:log" — one event per output line of the launched game
//     process, or of the Forge installer while InstallForgeLoader runs.
//     Payload: {"source": "stdout"|"stderr", "line": string}.
//     For the game process, emission starts after LaunchGame returns success
//     and ends when the process exits.
//   - "launcher:diagnostics" — the sanitized launch summary of one attempt
//     (spec 0012 §8). Payload: a services.LaunchDiagnostics object keyed by
//     "launch_id", the id LaunchGame returns. One event per stage:
//     stage "preparing" opens the attempt and repeats when a check fails,
//     "start_failed" means the game binary could not be exec'd, and "exited"
//     reports the status of a process that ran. exit_kind is "none" (no code
//     exists — the process never started), "code" (exit_code is the real
//     status), "signal" or "unknown" (exit_code stays null). Events from two
//     interleaving launches are told apart by launch_id, never by arrival
//     order. The record carries no argv, token, full local path or log line.
//   - "download:progress" — progress while DownloadVersion installs a
//     version. Payload: {"task_id": string, "version_id": string, "attempt":
//     number, "kind": "version"|"loader"|"java"|"modpack"|"modpack-repair"|
//     "instance-create"|"instance-copy", "retryable": bool, "stage": "started"|
//     "jar"|"library"|"native"|"asset"|"loader"|
//     "java-download"|"java-extract"|"cancelling"|
//     "completed"|"failed"|"cancelled", "name": string,
//     "downloaded": number, "total": number, "error"?: string}. kind and
//     retryable let the download centre label an entry and decide whether to
//     offer a retry without first fetching the list. task_id and
//     version_id carry the same value: the key the task was started under (a
//     Minecraft version id, a loader id, "java-<major>", an instance or modpack
//     task id), which is also what CancelInstall accepts. attempt counts task
//     starts, so a retry keeps the download-centre row and raises it instead of
//     starting a second one. Exactly one terminal event closes an attempt and
//     "started" opens it; "cancelling" marks the interrupt request itself.
//     The "loader" stage is emitted by InstallFabricLoader/InstallForgeLoader; total>0 means a real byte
//     percentage is available, total<=0 means an indeterminate stage.
//     downloaded/total are cumulative within a stage: downloaded grows toward
//     the stage total as each artifact completes and only equals it when the
//     stage is done (so the bar advances 0->100 instead of pinning at 100%
//     after the first file). Terminal stages let the app-wide task queue
//     finalize each task across page changes.
//   - "interop:handoff" — match handoff lifecycle (INTEROP-SPEC.md).
//     Payload: {"status": "pending"|"dismissed"|"gone"|"invalid"|
//     "version_mismatch"|"pull_timeout", "handoff": <payload when pending>,
//     "message": <readable text for degraded statuses>, ...}. Handoff
//     payloads never carry credentials; the receiver uses its own account.
//
// The match handoff arrives over a separate loopback-only, token-protected
// inter-process listener (INTEROP-SPEC.md) — not through the frontend. The
// frontend only sees the events and bindings below.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"HRPMLW/internal/games/minecraft"
	"HRPMLW/internal/interop"
	"HRPMLW/internal/models"
	"HRPMLW/internal/services"
	"HRPMLW/internal/session"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// emit sends a Wails runtime event to the frontend. Safe to call from any
// goroutine; a no-op before startup has provided the context.
func (a *App) emit(event string, payload interface{}) {
	if a.ctx == nil {
		return
	}
	wailsruntime.EventsEmit(a.ctx, event, payload)
}

const installRetryAttempts = 3

func waitForInstallRetry(ctx context.Context, attempt int) bool {
	timer := time.NewTimer(250 * time.Millisecond * time.Duration(1<<attempt))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func retryInstall(ctx context.Context, run func() *models.ApiResponse) *models.ApiResponse {
	var result *models.ApiResponse
	for attempt := 0; attempt < installRetryAttempts; attempt++ {
		result = run()
		if result != nil && result.Success {
			return result
		}
		if ctx.Err() != nil || attempt+1 == installRetryAttempts || !waitForInstallRetry(ctx, attempt) {
			return result
		}
	}
	return result
}

// beginInstall registers a cancellable, receipt-collecting install context for
// versionID and reports whether that key is already downloading.
//
// A second request for the same key is refused instead of cancelling the run in
// flight (spec 0012 §7 E1.1): an install dialog only knows about its own
// promise, so an accidental double start used to destroy work the user could not
// see from the new dialog.
// The caller defers finishInstall(versionID, entry) only when busy is false.
func (a *App) beginInstall(versionID string) (context.Context, *installCancel, bool) {
	ctx, cancel := context.WithCancel(context.Background())
	entry := &installCancel{cancel: cancel}
	a.installMu.Lock()
	if a.installCancels == nil {
		a.installCancels = map[string]*installCancel{}
	}
	if _, running := a.installCancels[versionID]; running {
		a.installMu.Unlock()
		cancel()
		return ctx, entry, true
	}
	a.installCancels[versionID] = entry
	a.installMu.Unlock()
	// Per-file receipts (E1.2) ride on the context so the download primitives
	// can report what they decided about each artifact without every service
	// method growing another callback parameter.
	return services.WithArtifactReceipts(ctx, func(r services.ArtifactReceipt) {
		a.addReceipt(versionID, r)
	}), entry, false
}

// finishInstall cancels and unregisters the install entry. It only deletes the
// map entry if it still refers to this install, so a finished (e.g. superseded)
// run never removes a newer install registered under the same version id.
func (a *App) finishInstall(versionID string, entry *installCancel) {
	entry.cancel()
	a.installMu.Lock()
	if cur, ok := a.installCancels[versionID]; ok && cur == entry {
		delete(a.installCancels, versionID)
	}
	a.installMu.Unlock()
}

// CancelInstall aborts the in-flight download/install registered under the id
// (PENDING-DECISIONS #10), which the frontend knows either as a download task id
// or as the version id that task installs. Idempotent: cancelling an id with no
// running install succeeds without side effects. The cancelled install returns
// from its own binding with an "install cancelled" error and runs its normal
// failure cleanup, so a retry stays safe.
func (a *App) CancelInstall(versionID string) *models.ApiResponse {
	if versionID == "" {
		return &models.ApiResponse{Success: false, Error: "version_id is required"}
	}
	key := a.cancelKeyFor(versionID)
	a.installMu.Lock()
	entry, ok := a.installCancels[key]
	a.installMu.Unlock()
	if !ok {
		return &models.ApiResponse{Success: true, Data: map[string]interface{}{"cancelled": false}}
	}
	// Announce the interruption before pulling the context so the download
	// centre can show "cancelling" while the running stage unwinds; the terminal
	// cancelled event follows from the binding itself.
	a.markCancelling(key)
	entry.cancel()
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{"cancelled": true}}
}

// cancelKeyFor maps a version id to the task key that installs it, so cancelling
// by either name reaches the same transfer. An unknown id is returned unchanged.
func (a *App) cancelKeyFor(versionID string) string {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	if _, ok := a.tasks[versionID]; ok {
		return versionID
	}
	for _, id := range a.taskOrder {
		if task, ok := a.tasks[id]; ok && task.VersionID == versionID &&
			(task.Status == taskStatusRunning || task.Status == taskStatusCancelling) {
			return id
		}
	}
	return versionID
}

// installResult normalizes a service result after a cancellable install and
// emits a terminal progress event for the app-wide task queue, recording the
// outcome on the tracked task so the download centre list survives a page change.
func (a *App) installResult(ctx context.Context, versionID string, result *models.ApiResponse) *models.ApiResponse {
	payload := map[string]interface{}{
		"stage":      "completed",
		"name":       "",
		"downloaded": int64(0),
		"total":      int64(0),
	}
	if ctx.Err() != nil {
		payload["stage"] = "cancelled"
		a.finishTask(versionID, taskStatusCancelled, "")
		a.emit("download:progress", a.downloadPayload(versionID, payload))
		return &models.ApiResponse{Success: false, Error: services.ErrInstallCancelled.Error()}
	}
	if result == nil {
		result = &models.ApiResponse{Success: false, Error: "install returned no result"}
	}
	if !result.Success {
		payload["stage"] = "failed"
		payload["error"] = result.Error
		a.finishTask(versionID, taskStatusFailed, result.Error)
	} else {
		a.finishTask(versionID, taskStatusCompleted, "")
	}
	a.emit("download:progress", a.downloadPayload(versionID, payload))
	return result
}

// ==================== Versions & loaders (read) ====================

func (a *App) downloadService() *services.BMCLAPIService {
	return a.bmclService.WithDownloadSettings(services.GetDownloadSettings())
}

func (a *App) GetDownloadSettings() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: services.GetDownloadSettings()}
}

func (a *App) SetDownloadSettings(source, customShape, customURL string, concurrency int) *models.ApiResponse {
	cfg, err := services.SaveDownloadSettings(services.DownloadSettings{
		Source: source, CustomShape: customShape, CustomURL: customURL, Concurrency: concurrency,
	})
	if err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	return &models.ApiResponse{Success: true, Data: cfg}
}

// GetVersions returns the version manifest list from the selected source.
func (a *App) GetVersions() *models.ApiResponse {
	return a.downloadService().GetVersionList(context.Background())
}

// GetFabricVersions returns available Fabric loader versions for a Minecraft
// version.
func (a *App) GetFabricVersions(mcVersion string) *models.ApiResponse {
	if mcVersion == "" {
		return &models.ApiResponse{Success: false, Error: "mc version is required"}
	}
	return a.downloadService().GetFabricVersions(mcVersion)
}

// GetForgeVersions returns available Forge loader versions for a Minecraft
// version.
func (a *App) GetForgeVersions(mcVersion string) *models.ApiResponse {
	if mcVersion == "" {
		return &models.ApiResponse{Success: false, Error: "mc version is required"}
	}
	return a.downloadService().GetForgeVersions(mcVersion)
}

// ==================== Java installations (read) ====================

// GetJavaInstallations lists all known Java installations. On first use (no
// rows yet) it auto-detects the system Java and stores it as the default,
// mirroring the previous GET /api/v1/db/java behaviour.
func (a *App) GetJavaInstallations() *models.ApiResponse {
	javas, err := a.javaRepo.GetAll()
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	if len(javas) == 0 {
		if systemJavaPath := services.DetectSystemJava(); systemJavaPath != "" {
			version, _ := services.DetectJavaVersion(systemJavaPath)
			defaultJava := &models.JavaInstallation{
				Path:         systemJavaPath,
				FriendlyName: "System Default Java",
				Version:      version,
				IsDefault:    true,
			}
			if err := a.javaRepo.Create(defaultJava); err == nil {
				javas = []models.JavaInstallation{*defaultJava}
			}
		}
	}

	return &models.ApiResponse{Success: true, Data: javas}
}

// ==================== Launcher config & local state (read) ====================

// GetLauncherConfig returns the merged launcher configuration (persisted
// user preferences plus auto-detected Java path and game directory).
func (a *App) GetLauncherConfig() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: a.launcherService.GetLauncherConfig()}
}

// ==================== Game directory (read / write) ====================

// GetGameDirStatus reports the default install destination and saved folders.
func (a *App) GetGameDirStatus() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: a.launcherService.GameDirStatus()}
}

// SetGameDir changes the install destination. An empty dir selects the built-in folder.
func (a *App) SetGameDir(dir string) *models.ApiResponse {
	return a.launcherService.SetGameDir(dir)
}

func (a *App) AddGameDir(dir string) *models.ApiResponse {
	return a.launcherService.AddGameDir(dir)
}

func (a *App) RemoveGameDir(dir string) *models.ApiResponse {
	return a.launcherService.RemoveGameDir(dir)
}

// ScanGameDirs walks common disk locations (home directory, plus drive roots
// on Windows) looking for Minecraft game directories. Data is
// {"dirs": []services.GameDirCandidate} with path and version_count per entry.
func (a *App) ScanGameDirs() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"dirs": services.ScanGameDirs(),
	}}
}

// OpenGameDir reveals one of the registered game roots in the system file
// manager (spec 0012 §5.4). Unregistered, relative, or missing paths are
// rejected; the path is passed to the file manager as a single argument, so no
// shell parsing happens. Data is {"path": string, "opened": bool} on both the
// success and failure paths so the UI can offer the path for copying.
func (a *App) OpenGameDir(dir string) *models.ApiResponse {
	return a.launcherService.OpenGameDir(dir)
}

// ==================== Instance library (read / write) ====================

// GetLastLaunchTimes reports the persisted last successful launch per instance
// row key (services.InstanceRowKey). Data is {"times": map[string]int64} with
// unix milliseconds; unreadable or corrupt data yields an empty map so the
// library falls back to its stable ordering.
func (a *App) GetLastLaunchTimes() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"times": a.launcherService.LastLaunchTimes(),
	}}
}

// ==================== Match handoff (INTEROP-SPEC) ====================

// GetPendingHandoff returns the currently pending match handoff, if any.
// Data is {"status": "idle"|"pending", "handoff": <payload|nil>}. The
// payload never contains credentials (protocol-enforced).
func (a *App) GetPendingHandoff() *models.ApiResponse {
	a.handoffMu.Lock()
	pending := a.pendingHandoff
	a.handoffMu.Unlock()

	if pending == nil {
		return &models.ApiResponse{Success: true, Data: map[string]interface{}{
			"status":  "idle",
			"handoff": nil,
		}}
	}
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"status":  "pending",
		"handoff": pending,
	}}
}

// DismissHandoff drops the pending handoff (user declined or acknowledged a
// failure). The frontend is notified via an interop:handoff event with
// status "dismissed".
func (a *App) DismissHandoff() *models.ApiResponse {
	a.handoffMu.Lock()
	a.pendingHandoff = nil
	a.pinned = nil
	a.handoffMu.Unlock()

	a.emit("interop:handoff", map[string]interface{}{"status": "dismissed"})
	return &models.ApiResponse{Success: true}
}

// GetInteropStatus reports the handoff listener state for UI display.
func (a *App) GetInteropStatus() *models.ApiResponse {
	running := a.interopServer != nil
	port := 0
	if running {
		port = a.interopServer.Port()
	}
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"running":          running,
		"port":             port,
		"protocol_version": interop.ProtocolVersion,
	}}
}

// InstalledVersion describes a version present on disk under
// <gameDir>/versions.
type InstalledVersion struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	HasJSON      bool   `json:"has_json"`
	HasJAR       bool   `json:"has_jar"`
	GameDir      string `json:"game_dir"`
	InheritsFrom string `json:"inherits_from,omitempty"`
	ModpackName  string `json:"modpack_name,omitempty"`
	// Name is the display name recorded by an isolated instance root created or
	// copied through the instance library; managed packs report ModpackName.
	Name       string `json:"name,omitempty"`
	Repairable bool   `json:"repairable,omitempty"`
}

// GetInstalledVersions scans each registered game directory. Versions with the
// same ID in different roots remain separate entries.
func (a *App) GetInstalledVersions() *models.ApiResponse {
	out := []InstalledVersion{}
	for _, gameDir := range a.launcherService.GameDirs() {
		out = append(out, scanInstalledVersions(gameDir)...)
	}
	return &models.ApiResponse{
		Success: true,
		Data:    map[string]interface{}{"versions": out},
	}
}

func scanInstalledVersions(gameDir string) []InstalledVersion {
	versionsDir := filepath.Join(gameDir, "versions")
	pack, isPack := services.ReadModpackInstance(gameDir)
	instanceName := ""
	if !isPack {
		if meta, ok := services.ReadInstanceMeta(gameDir); ok {
			instanceName = meta.Name
		}
	}

	entries, err := os.ReadDir(versionsDir)
	if err != nil && !pack.Managed {
		return nil
	}

	out := []InstalledVersion{}
	for _, e := range entries {
		if !e.IsDir() || (isPack && e.Name() != pack.VersionID) {
			continue
		}
		id := e.Name()
		dir := filepath.Join(versionsDir, id)
		jsonPath := filepath.Join(dir, id+".json")
		jarPath := filepath.Join(dir, id+".jar")
		hasJSON := false
		hasJAR := false
		if fi, err := os.Stat(jsonPath); err == nil && !fi.IsDir() {
			hasJSON = true
		}
		if fi, err := os.Stat(jarPath); err == nil && !fi.IsDir() {
			hasJAR = true
		}
		vType := "release"
		inheritsFrom := ""
		if hasJSON {
			if data, err := os.ReadFile(jsonPath); err == nil {
				var meta struct {
					Type         string `json:"type"`
					InheritsFrom string `json:"inheritsFrom"`
				}
				if json.Unmarshal(data, &meta) == nil {
					if meta.Type != "" {
						vType = meta.Type
					}
					inheritsFrom = meta.InheritsFrom
				}
			}
		}
		// Loader versions (Fabric/Forge) inherit the parent's client jar, so
		// they count as installed when the parent jar exists.
		if !hasJAR && inheritsFrom != "" {
			parentJar := filepath.Join(versionsDir, inheritsFrom, inheritsFrom+".jar")
			if fi, err := os.Stat(parentJar); err == nil && !fi.IsDir() {
				hasJAR = true
			}
		}
		out = append(out, InstalledVersion{
			ID: id, Type: vType, HasJSON: hasJSON, HasJAR: hasJAR,
			GameDir: gameDir, InheritsFrom: inheritsFrom, ModpackName: pack.Name,
			Name: instanceName, Repairable: isPack && pack.Managed,
		})
	}
	if len(out) == 0 && isPack && pack.Managed {
		return []InstalledVersion{{
			ID: pack.VersionID, Type: "release", GameDir: gameDir, ModpackName: pack.Name,
			Name: instanceName, Repairable: true,
		}}
	}

	return out
}

// Desktop profiles pass a non-secret account reference. Microsoft uses
// its independent native session. Never return the scoped grant to Wails.
func (a *App) textureGrant(ref string) (string, error) {
	owner, desktop := strings.CutPrefix(ref, "desktop:")
	if !desktop {
		id, ok := strings.CutPrefix(ref, "microsoft:")
		if !ok || id == "" {
			return "", errors.New("sign in again")
		}
		pair, err := a.microsoftPair(id, "")
		return pair.AccessToken, err
	}
	grant, err := a.desktop.Exchange(a.ctx, owner, minecraft.Resource, "minecraft.profiles", "")
	return grant.Access, err
}

func (a *App) GetProfileTextures(yggdrasilAccessToken string) *models.ApiResponse {
	access, err := a.textureGrant(yggdrasilAccessToken)
	if err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	return a.authService.GetHRPAuthTextures(access)
}

// UploadProfileTexture forwards a PNG to the Yggdrasil API without exposing
// the session token to a frontend HTTP request.
func (a *App) UploadProfileTexture(yggdrasilAccessToken, profileID, textureType, model, fileName, imageBase64 string) *models.ApiResponse {
	if len(imageBase64) > 3*1024*1024 {
		return &models.ApiResponse{Success: false, Error: "PNG file must be no larger than 2 MiB"}
	}
	imageData, err := base64.StdEncoding.DecodeString(imageBase64)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: "invalid image data"}
	}
	access, err := a.textureGrant(yggdrasilAccessToken)
	if err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	return a.authService.UploadHRPAuthTexture(access, profileID, textureType, model, fileName, imageData)
}

// DeleteProfileTexture removes the signed-in player's active skin or cape.
func (a *App) DeleteProfileTexture(yggdrasilAccessToken, profileID, textureType string) *models.ApiResponse {
	access, err := a.textureGrant(yggdrasilAccessToken)
	if err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	return a.authService.DeleteHRPAuthTexture(access, profileID, textureType)
}

// ==================== Microsoft login (ADR-0007) ====================
//
// The client walks the public Microsoft OAuth chain (endpoints swappable,
// defaulting to the local mcmock) and exchanges the resulting Minecraft
// Services token at the HA side. The MSA refresh token is persisted in the local
// token file alongside the Yggdrasil session tokens.

// Only the user-visible challenge and an opaque operation ID cross the bridge.
func (a *App) MicrosoftBeginDeviceCode() *models.ApiResponse {
	if !microsoftLoginAvailable {
		return &models.ApiResponse{Error: "Microsoft 登录在当前版本不可用"}
	}
	dc, err := a.microsoftService.StartDeviceCode()
	if err != nil {
		return &models.ApiResponse{Error: "Microsoft sign-in unavailable"}
	}
	a.microsoftMu.Lock()
	defer a.microsoftMu.Unlock()
	a.msDevice = dc
	a.msFlow = newClientToken()
	return &models.ApiResponse{Success: true, Data: map[string]any{
		"flow": a.msFlow, "user_code": dc.UserCode, "verification_uri": dc.VerificationURI,
		"expires_in": dc.ExpiresIn, "interval": dc.Interval,
	}}
}

func (a *App) MicrosoftCancel(flow string) {
	a.microsoftMu.Lock()
	defer a.microsoftMu.Unlock()
	if a.msFlow == flow {
		a.msDevice = nil
		a.msFlow = ""
	}
}

func (a *App) MicrosoftCompleteDeviceCode(flow string) *models.ApiResponse {
	failed := &models.ApiResponse{Error: "Microsoft sign-in failed"}
	if !microsoftLoginAvailable {
		return failed
	}
	a.microsoftMu.Lock()
	if flow == "" || flow != a.msFlow || a.msDevice == nil {
		a.microsoftMu.Unlock()
		return failed
	}
	dc := a.msDevice
	a.msDevice = nil
	a.microsoftMu.Unlock()
	msa, err := a.microsoftService.PollDeviceCode(dc)
	if err != nil {
		return failed
	}
	mc, err := a.microsoftService.FullChain(msa.AccessToken)
	if err != nil {
		return failed
	}
	exch, err := a.microsoftService.Exchange(mc, newClientToken())
	if err != nil || exch.SelectedProfile == nil || exch.SelectedProfile.ID == "" || exch.SelectedProfile.Name == "" || exch.AccessToken == "" || exch.ClientToken == "" {
		return failed
	}
	a.microsoftMu.Lock()
	defer a.microsoftMu.Unlock()
	if a.msFlow != flow {
		return failed
	}
	a.msFlow = ""
	profile := exch.SelectedProfile
	id := "ms-" + profile.ID
	if previous := a.microsoftAccount(); previous != nil && previous.ID != id {
		_ = a.tokenStore.Delete(previous.ID)
	}
	pair := services.TokenPair{
		AccessToken: exch.AccessToken, ClientToken: exch.ClientToken,
		MSARefreshToken: msa.RefreshToken, Profile: profile.ID, Username: profile.Name,
	}
	if err = a.tokenStore.Set(id, pair); err != nil {
		return &models.ApiResponse{Error: "Cannot save Microsoft session"}
	}
	if err = a.saveMicrosoftAccount(MicrosoftAccount{ID: id, UUID: profile.ID, Username: profile.Name}); err != nil {
		_ = a.tokenStore.Delete(id)
		return &models.ApiResponse{Error: "Cannot save Microsoft account"}
	}
	a.publishGameSnapshot()
	return &models.ApiResponse{Success: true, Data: map[string]any{"id": id, "uuid": profile.ID, "username": profile.Name}}
}

// Persist rotations under the same profile and preserve the independent MSA refresh token.
func (a *App) microsoftPair(id, profile string) (services.TokenPair, error) {
	a.microsoftMu.Lock()
	defer a.microsoftMu.Unlock()
	var empty services.TokenPair
	invalid := errors.New("sign in to Microsoft again")
	if id == "" || a.tokenStore == nil {
		return empty, invalid
	}
	profile = normalizeProfileID(profile)
	pair, err := a.tokenStore.Get(id)
	if err != nil || pair.ClientToken == "" || pair.AccessToken == "" || pair.Profile == "" && pair.MSARefreshToken == "" || profile != "" && normalizeProfileID(pair.Profile) != profile {
		return empty, invalid
	}
	if profile == "" {
		profile = normalizeProfileID(pair.Profile)
	}
	if profile == "" {
		return empty, invalid
	}
	if pair.Username == "" {
		if acc := a.microsoftAccount(); acc != nil && acc.ID == id && normalizeProfileID(acc.UUID) == profile {
			pair.Username = acc.Username
			_ = a.tokenStore.Set(id, pair)
		}
	}
	if pair.Username == "" {
		return empty, invalid
	}
	if a.authService.ValidateHRPAuthToken(pair.AccessToken, pair.ClientToken).Success {
		return pair, nil
	}
	result := a.authService.RefreshHRPAuthTokenWithProfile(pair.AccessToken, pair.ClientToken, profile)
	fresh, ok := result.Data.(services.AuthlibAuthResponse)
	if !result.Success || !ok || fresh.AccessToken == "" || normalizeProfileID(fresh.SelectedProfile.ID) != profile {
		return empty, invalid
	}
	pair.AccessToken = fresh.AccessToken
	pair.Profile = profile
	if fresh.ClientToken != "" {
		pair.ClientToken = fresh.ClientToken
	}
	if err = a.tokenStore.Set(id, pair); err != nil {
		return empty, err
	}
	return pair, nil
}

func (a *App) RestoreMicrosoft(id, profile string) bool {
	_, err := a.microsoftPair(id, profile)
	return err == nil
}

// newClientToken generates a random 32-character client token.
func newClientToken() string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// rand.Read on the system CSPRNG effectively never fails; fall back to
		// a deterministic value rather than aborting the login.
		return strings.Repeat("a", 32)
	}
	for i := range buf {
		buf[i] = charset[int(buf[i])%len(charset)]
	}
	return string(buf)
}

// DeleteAccountTokens removes the stored token pair of one account. Deleting
// a missing entry succeeds so account removal cannot fail on a token file that
// is already clean (or unavailable).
func (a *App) DeleteAccountTokens(id string) *models.ApiResponse {
	a.microsoftMu.Lock()
	defer a.microsoftMu.Unlock()
	if id == "" {
		return &models.ApiResponse{Success: false, Error: "account id is required"}
	}
	if err := a.tokenStore.Delete(id); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	return &models.ApiResponse{Success: true}
}

// ==================== Download (write, streaming) ====================

// DownloadVersion installs a Minecraft version (JSON + JAR + libraries +
// natives). Progress is pushed to the frontend as "download:progress" events
// (see the event contract at the top of this file); the method itself blocks
// until the install finishes and returns the final result.
func (a *App) DownloadVersion(versionID, gameDir string) *models.ApiResponse {
	if versionID == "" {
		return &models.ApiResponse{Success: false, Error: "version_id is required"}
	}
	if gameDir == "" {
		gameDir = a.launcherService.ResolveGameDir()
	}

	ctx, entry, busy := a.beginInstall(versionID)
	if busy {
		return busyResponse(versionID)
	}
	defer a.finishInstall(versionID, entry)
	// Only an accepted request may touch the download-centre row: a refused
	// second start must leave the first task's stage and counters untouched.
	a.trackTask(downloadTaskSpec{
		ID: versionID, Kind: taskKindVersion, VersionID: versionID,
		Name: "Minecraft " + versionID, GameDir: gameDir,
		Params: map[string]string{"version": versionID, "game_dir": gameDir},
		Retry:  func() *models.ApiResponse { return a.DownloadVersion(versionID, gameDir) },
	})

	progress := a.taskProgress(versionID)

	service := a.downloadService()
	return a.installResult(ctx, versionID, retryInstall(ctx, func() *models.ApiResponse {
		return service.InstallVersion(ctx, versionID, gameDir, progress)
	}))
}

// InstallFabricLoader installs the Fabric loader profile on top of an
// already installed vanilla version. The resulting version inherits the
// parent's client jar (inheritsFrom) and becomes selectable through
// GetInstalledVersions/LaunchGame. Progress is emitted as
// "download:progress" events with stage "loader".
func (a *App) InstallFabricLoader(mcVersion, loaderVersion, gameDir string) *models.ApiResponse {
	if mcVersion == "" {
		return &models.ApiResponse{Success: false, Error: "mc version is required"}
	}
	if loaderVersion == "" {
		return &models.ApiResponse{Success: false, Error: "loader version is required"}
	}
	if gameDir == "" {
		gameDir = a.launcherService.ResolveGameDir()
	}

	versionID := fmt.Sprintf("fabric-loader-%s-%s", loaderVersion, mcVersion)
	ctx, entry, busy := a.beginInstall(versionID)
	if busy {
		return busyResponse(versionID)
	}
	defer a.finishInstall(versionID, entry)
	a.trackTask(downloadTaskSpec{
		ID: versionID, Kind: taskKindLoader, VersionID: versionID,
		Name: "Fabric " + loaderVersion + " · " + mcVersion, GameDir: gameDir,
		Params: map[string]string{"minecraft": mcVersion, "loader": loaderVersion, "game_dir": gameDir},
		Retry:  func() *models.ApiResponse { return a.InstallFabricLoader(mcVersion, loaderVersion, gameDir) },
	})

	progress := a.taskProgress(versionID)

	service := a.downloadService()
	return a.installResult(ctx, versionID, retryInstall(ctx, func() *models.ApiResponse {
		return service.InstallFabricLoader(ctx, mcVersion, loaderVersion, gameDir, progress)
	}))
}

// InstallForgeLoader downloads the Forge installer and runs it headless
// (`java -jar <installer> --installClient`) with a timeout. The installer's
// output is streamed as "launcher:log" events; progress as
// "download:progress" with stage "loader".
func (a *App) InstallForgeLoader(mcVersion, forgeVersion, gameDir string) *models.ApiResponse {
	if mcVersion == "" {
		return &models.ApiResponse{Success: false, Error: "mc version is required"}
	}
	if forgeVersion == "" {
		return &models.ApiResponse{Success: false, Error: "forge version is required"}
	}
	if gameDir == "" {
		gameDir = a.launcherService.ResolveGameDir()
	}

	versionID := mcVersion + "-forge-" + forgeVersion
	ctx, entry, busy := a.beginInstall(versionID)
	if busy {
		return busyResponse(versionID)
	}
	defer a.finishInstall(versionID, entry)
	a.trackTask(downloadTaskSpec{
		ID: versionID, Kind: taskKindLoader, VersionID: versionID,
		Name: "Forge " + forgeVersion + " · " + mcVersion, GameDir: gameDir,
		Params: map[string]string{"minecraft": mcVersion, "loader": forgeVersion, "game_dir": gameDir},
		Retry:  func() *models.ApiResponse { return a.InstallForgeLoader(mcVersion, forgeVersion, gameDir) },
	})

	progress := a.taskProgress(versionID)
	logCallback := func(source, line string) {
		a.emit("launcher:log", map[string]interface{}{
			"source": source,
			"line":   line,
		})
	}

	javaPath := a.launcherService.GetJavaPath()
	service := a.downloadService()
	return a.installResult(ctx, versionID, retryInstall(ctx, func() *models.ApiResponse {
		return service.InstallForgeLoader(ctx, mcVersion, forgeVersion, gameDir, javaPath, logCallback, progress)
	}))
}

// RemoveLoaderProfile drops one installed Fabric or Forge profile without
// touching its inherited Minecraft version or shared libraries.
func (a *App) RemoveLoaderProfile(versionID, gameDir string) *models.ApiResponse {
	if gameDir == "" {
		gameDir = a.launcherService.ResolveGameDir()
	}
	return services.RemoveLoaderProfile(gameDir, versionID)
}

// ==================== Mods ====================

func (a *App) withModGameDir(gameDir string, run func() (interface{}, error)) *models.ApiResponse {
	if gameDir == "" || !slices.Contains(a.launcherService.GameDirs(), gameDir) {
		return &models.ApiResponse{Error: "select a registered game folder"}
	}
	data, err := run()
	if err != nil {
		return &models.ApiResponse{Error: err.Error()}
	}
	return &models.ApiResponse{Success: true, Data: data}
}

func (a *App) ListMods(gameDir string) *models.ApiResponse {
	return a.withModGameDir(gameDir, func() (interface{}, error) {
		return services.ListMods(gameDir)
	})
}

func (a *App) AddMod(gameDir string) *models.ApiResponse {
	return a.withModGameDir(gameDir, func() (interface{}, error) {
		if a.ctx == nil {
			return nil, fmt.Errorf("file picker is unavailable")
		}
		source, err := wailsruntime.OpenFileDialog(a.ctx, wailsruntime.OpenDialogOptions{
			Title:   "Select a mod",
			Filters: []wailsruntime.FileFilter{{DisplayName: "Minecraft mods (*.jar)", Pattern: "*.jar;*.JAR"}},
		})
		if err != nil || source == "" {
			return false, err
		}
		return true, services.AddMod(gameDir, source)
	})
}

func (a *App) SetModEnabled(gameDir, name string, enabled bool) *models.ApiResponse {
	return a.withModGameDir(gameDir, func() (interface{}, error) {
		return nil, services.SetModEnabled(gameDir, name, enabled)
	})
}

func (a *App) DeleteMod(gameDir, name string) *models.ApiResponse {
	return a.withModGameDir(gameDir, func() (interface{}, error) {
		return nil, services.DeleteMod(gameDir, name)
	})
}

func modrinthTargets(gameDir string) []services.ModrinthTarget {
	targets := []services.ModrinthTarget{}
	for _, v := range scanInstalledVersions(gameDir) {
		if !v.HasJSON || !v.HasJAR || v.InheritsFrom == "" {
			continue
		}
		var loader string
		switch {
		case strings.HasPrefix(v.ID, "fabric-loader-"):
			loader = "fabric"
		case strings.HasPrefix(v.ID, v.InheritsFrom+"-forge"):
			loader = "forge"
		default:
			continue
		}
		targets = append(targets, services.ModrinthTarget{ProfileID: v.ID, GameVersion: v.InheritsFrom, Loader: loader})
	}
	return targets
}

func (a *App) GetModrinthTargets(gameDir string) *models.ApiResponse {
	return a.withModGameDir(gameDir, func() (any, error) {
		return modrinthTargets(gameDir), nil
	})
}

func (a *App) withModrinthTarget(gameDir, profileID string, run func(context.Context, services.ModrinthTarget) (any, error)) *models.ApiResponse {
	return a.withModGameDir(gameDir, func() (any, error) {
		for _, target := range modrinthTargets(gameDir) {
			if target.ProfileID == profileID {
				parent := a.ctx
				if parent == nil {
					parent = context.Background()
				}
				ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
				defer cancel()
				return run(ctx, target)
			}
		}
		return nil, fmt.Errorf("select an installed Fabric or Forge profile from this game folder")
	})
}

func (a *App) SearchModrinth(gameDir, profileID, query string, offset int) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return services.NewModrinthService().Search(ctx, target, query, offset)
	})
}

func (a *App) GetModrinthVersions(gameDir, profileID, projectID string) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		versions, err := services.NewModrinthService().Versions(ctx, target, projectID)
		out := make([]map[string]string, 0, len(versions))
		for _, v := range versions {
			out = append(out, map[string]string{"id": v.ID, "version_number": v.Number, "version_type": v.Channel})
		}
		return out, err
	})
}

func (a *App) PreviewModrinthInstall(gameDir, profileID, projectID, versionID string) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return services.NewModrinthService().Plan(ctx, target, projectID, versionID)
	})
}

func (a *App) InstallModrinthMod(gameDir, profileID, projectID, versionID, fingerprint string) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return nil, services.NewModrinthService().Install(ctx, gameDir, target, projectID, versionID, fingerprint)
	})
}

func curseForgeService() *services.CurseForgeService {
	return services.NewCurseForgeService(os.Getenv("SAMUEL_CURSEFORGE_API_KEY"))
}

func (a *App) GetCurseForgeTargets(gameDir string) *models.ApiResponse {
	if strings.TrimSpace(os.Getenv("SAMUEL_CURSEFORGE_API_KEY")) == "" {
		return &models.ApiResponse{Error: "CurseForge is not configured. Set SAMUEL_CURSEFORGE_API_KEY before launching SamuelClient, or download from the official website."}
	}
	return a.GetModrinthTargets(gameDir)
}

func (a *App) SearchCurseForge(gameDir, profileID, query string, offset int) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return curseForgeService().Search(ctx, target, query, offset)
	})
}

func (a *App) GetCurseForgeVersions(gameDir, profileID, projectID string) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return curseForgeService().Versions(ctx, target, projectID)
	})
}

func (a *App) PreviewCurseForgeInstall(gameDir, profileID, projectID, versionID string) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return curseForgeService().Plan(ctx, target, projectID, versionID)
	})
}

func (a *App) InstallCurseForgeMod(gameDir, profileID, projectID, versionID, fingerprint string) *models.ApiResponse {
	return a.withModrinthTarget(gameDir, profileID, func(ctx context.Context, target services.ModrinthTarget) (any, error) {
		return nil, curseForgeService().Install(ctx, gameDir, target, projectID, versionID, fingerprint)
	})
}

// ==================== Launch (write, streaming) ====================

// LaunchGameRequest is the single Minecraft launch surface. The caller names
// an explicit online provider and profile; Go resolves the identity and
// enforces the policy for every entry point (workspace, instance rows,
// handoff and retries). There is no caller-controlled offline flag.
type LaunchGameRequest struct {
	HandoffID   string `json:"handoff_id,omitempty"`
	VersionID   string `json:"version_id"`
	VersionType string `json:"version_type"`
	Provider    string `json:"provider"` // "armorial" or "microsoft"
	Owner       string `json:"owner,omitempty"`
	ProfileID   string `json:"profile_id"`
	MicrosoftID string `json:"microsoft_id,omitempty"`
	// Optional override; empty launches with the agent bundled in the
	// binary (ADR-0009).
	AuthlibJar    string `json:"authlib_jar"`
	AuthlibMeta   string `json:"authlib_meta"`
	GameDir       string `json:"game_dir"`
	JavaPath      string `json:"java_path"`
	MaxMemory     int    `json:"max_memory"`
	MinMemory     int    `json:"min_memory"`
	JavaArgs      string `json:"java_args"`
	GameWidth     int    `json:"game_width"`
	GameHeight    int    `json:"game_height"`
	LoaderType    string `json:"loader_type"`
	LoaderVersion string `json:"loader_version"`

	// JoinServer/JoinPort implement the match handoff (INTEROP-SPEC §6):
	// when set, the game launches directly into the match server. Validated
	// and reachability-checked before launch; never persisted.
	JoinServer string `json:"join_server"`
	JoinPort   int    `json:"join_port"`
}

// LaunchGame launches Minecraft through the explicitly selected online
// provider. Go resolves and verifies the identity; the only non-live path is
// the verified Armorial snapshot used during a confirmed Core connection
// outage. Live game output is pushed as "launcher:log" events.
func (a *App) LaunchGame(req LaunchGameRequest) *models.ApiResponse {
	if req.VersionID == "" {
		return &models.ApiResponse{Success: false, Error: "version_id is required"}
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider != "armorial" && provider != "microsoft" {
		return &models.ApiResponse{Success: false, Error: "请选择 Armorial 或 Microsoft 在线身份"}
	}
	profileID := normalizeProfileID(req.ProfileID)
	if len(profileID) != 32 || strings.Trim(profileID, "0123456789abcdef") != "" {
		return &models.ApiResponse{Success: false, Error: "请选择 Minecraft 角色"}
	}
	if provider == "armorial" {
		if req.Owner == "" || a.desktop == nil {
			return &models.ApiResponse{Success: false, Error: "请先登录 Armorial"}
		}
	} else if req.MicrosoftID == "" {
		return &models.ApiResponse{Success: false, Error: "请先登录 Microsoft"}
	}
	if req.HandoffID != "" && provider != "armorial" {
		return &models.ApiResponse{Success: false, Error: "匹配入场需要 Armorial 在线身份"}
	}

	gameDir := req.GameDir
	if gameDir == "" {
		gameDir = a.launcherService.ResolveGameDir()
	}

	a.profileMu.Lock()
	startEpoch := a.sessionEpoch.Load()
	accountCtx := a.accountCtx
	a.profileMu.Unlock()
	if accountCtx == nil {
		accountCtx = context.Background()
	}

	// Every accepted launch request opens a diagnostic record and a host
	// operation keyed by its launch id.
	trace := a.launcherService.StartLaunch(req.VersionID, launchLoaderLabel(req), gameDir)
	launchCtx, cancelLaunch := context.WithCancel(accountCtx)
	a.opMu.Lock()
	if a.launchOps == nil {
		a.launchOps = map[string]*GameOperation{}
	}
	if a.launchCancels == nil {
		a.launchCancels = map[string]context.CancelFunc{}
	}
	a.launchOps[trace.ID] = &GameOperation{
		ID: trace.ID, GameID: gameMinecraft, Kind: "launch", State: "preparing",
		Target: req.VersionID + " @ " + gameDir, Started: time.Now(),
	}
	a.launchCancels[trace.ID] = cancelLaunch
	a.opMu.Unlock()
	defer func() {
		cancelLaunch()
		a.opMu.Lock()
		delete(a.launchCancels, trace.ID)
		a.opMu.Unlock()
	}()

	preparingFail := func(msg string) *models.ApiResponse {
		a.launcherService.FailLaunch(trace, services.LaunchStagePreparing, msg)
		a.opMu.Lock()
		if op := a.launchOps[trace.ID]; op != nil {
			op.State = "failed"
			op.Message = msg
		}
		a.opMu.Unlock()
		a.publishGameSnapshot()
		return &models.ApiResponse{Success: false, Error: msg}
	}

	var bedWars services.BedWarsLaunch
	if req.HandoffID != "" {
		var launchErr error
		bedWars, launchErr = a.beginBedWarsLaunch(req)
		if launchErr != nil {
			return preparingFail(launchErr.Error())
		}
		defer func() {
			a.handoffMu.Lock()
			a.handoffLaunching = false
			a.handoffMu.Unlock()
		}()
	}

	if req.JoinServer != "" {
		jt := interop.JoinTarget{Host: req.JoinServer, Port: req.JoinPort}
		if err := jt.Validate(); err != nil {
			return preparingFail("invalid join target: " + err.Error())
		}
		if err := interop.CheckReachable(jt.Host, jt.Port, interop.ReachabilityTimeout); err != nil {
			return preparingFail(fmt.Sprintf("match server %s:%d is not reachable right now: %v", jt.Host, jt.Port, err))
		}
	}

	javaPath, err := a.prepareModpackLaunch(gameDir, req.VersionID, req.JavaPath)
	if err != nil {
		return preparingFail("prepare modpack: " + err.Error())
	}
	if bedWars.GroupID != 0 {
		candidates := []string{javaPath}
		if a.javaRepo != nil {
			if preferred, err := a.javaRepo.GetDefault(); err == nil {
				candidates = append(candidates, preferred.Path)
			}
			if installations, err := a.javaRepo.GetAll(); err == nil {
				for _, java := range installations {
					if !java.IsDefault {
						candidates = append(candidates, java.Path)
					}
				}
			}
		}
		javaPath, err = a.launcherService.BedWarsJava(gameDir, req.VersionID, candidates)
		if err != nil {
			return preparingFail(err.Error())
		}
	}

	var account *models.MinecraftAccount
	var offlineSnapshot *models.OfflineSnapshot
	usedSnapshot := false
	switch provider {
	case "armorial":
		active, loginErr := a.desktop.ActiveLogin()
		if loginErr != nil || active.Subject != req.Owner {
			return preparingFail("请先登录 Armorial")
		}
		native, liveErr := minecraft.Launch(launchCtx, a.desktop, req.Owner, profileID)
		if liveErr == nil {
			account = &models.MinecraftAccount{
				Username: native.Selected.Name, UUID: profileID,
				AccessToken: native.Access, ClientToken: native.Client, AuthType: "hrpauth",
			}
		} else {
			if launchCtx.Err() != nil {
				return preparingFail("启动已取消")
			}
			// BedWars and other server-directed launches always need live
			// authorization; a local snapshot never grants admission.
			if req.HandoffID != "" || a.desktop.ProbeCore(launchCtx) != session.Unreachable {
				return preparingFail(liveErr.Error())
			}
			snap, snapErr := a.loadOfflineSnapshot(req.Owner, profileID)
			if snapErr != nil {
				return preparingFail("Armorial 暂时无法连接，且没有可用的离线角色快照。请恢复网络后重试。")
			}
			offlineSnapshot = &models.OfflineSnapshot{
				ProfileID: snap.ProfileID, Name: snap.Name, Model: snap.Model,
				Skin: snap.SkinData, Cape: snap.CapeData,
			}
			if snap.Record.Skin != nil {
				offlineSnapshot.SkinHash = snap.Record.Skin.Hash
			}
			if snap.Record.Cape != nil {
				offlineSnapshot.CapeHash = snap.Record.Cape.Hash
			}
			account = &models.MinecraftAccount{Username: snap.Name, UUID: snap.ProfileID, AuthType: "hrpauth"}
			usedSnapshot = true
		}
	case "microsoft":
		pair, pairErr := a.microsoftPair(req.MicrosoftID, profileID)
		if pairErr != nil {
			return preparingFail(pairErr.Error())
		}
		account = &models.MinecraftAccount{
			Username: pair.Username, UUID: profileID,
			AccessToken: pair.AccessToken, ClientToken: pair.ClientToken, AuthType: "microsoft",
		}
	}

	authlibMeta := req.AuthlibMeta
	if authlibMeta == "" && provider == "armorial" && !usedSnapshot {
		metaResult := a.authService.GetHRPAuthMeta()
		if metaResult.Success {
			if data, ok := metaResult.Data.(map[string]interface{}); ok {
				if raw, ok := data["raw"].(string); ok {
					authlibMeta = raw
				}
			}
		}
	}

	config := models.LauncherConfig{
		JavaPath:        javaPath,
		MaxMemory:       req.MaxMemory,
		MinMemory:       req.MinMemory,
		JavaArgs:        req.JavaArgs,
		GameWidth:       req.GameWidth,
		GameHeight:      req.GameHeight,
		GameDir:         gameDir,
		AuthlibJar:      req.AuthlibJar,
		AuthlibMetaJSON: authlibMeta,
		JoinServer:      req.JoinServer,
		JoinPort:        req.JoinPort,
	}
	if offlineSnapshot != nil {
		config.OfflineSnapshot = offlineSnapshot
	}
	if config.MaxMemory == 0 {
		config.MaxMemory = 4096
	}
	if config.MinMemory == 0 {
		config.MinMemory = 1024
	}
	if config.GameWidth == 0 {
		config.GameWidth = 854
	}
	if config.GameHeight == 0 {
		config.GameHeight = 480
	}

	version := &models.MinecraftVersion{
		VersionID:     req.VersionID,
		VersionType:   req.VersionType,
		LoaderType:    req.LoaderType,
		LoaderVersion: req.LoaderVersion,
	}

	logCallback := func(source, line string) {
		for _, secret := range []string{account.AccessToken, account.ClientToken} {
			if secret != "" {
				line = strings.ReplaceAll(line, secret, "[redacted]")
			}
		}
		a.emit("launcher:log", map[string]interface{}{
			"source": source,
			"line":   line,
		})
	}

	// Serialize the final recheck and spawn against selection changes and
	// logout. An active game retains its original identity once spawned.
	a.profileMu.Lock()
	if a.sessionEpoch.Load() != startEpoch || launchCtx.Err() != nil {
		a.profileMu.Unlock()
		return preparingFail("启动已取消")
	}
	if provider == "armorial" {
		active, loginErr := a.desktop.ActiveLogin()
		if loginErr != nil || active.Subject != req.Owner {
			a.profileMu.Unlock()
			return preparingFail("Armorial 登录状态已更改")
		}
		if saved := normalizeProfileID(getSetting(minecraftKey(req.Owner))); req.HandoffID == "" && saved != "" && saved != profileID {
			a.profileMu.Unlock()
			return preparingFail("Minecraft 角色选择已更改，请重试")
		}
		if usedSnapshot {
			snap, snapErr := a.loadOfflineSnapshot(req.Owner, profileID)
			if snapErr != nil {
				a.profileMu.Unlock()
				return preparingFail("离线角色快照已失效，请恢复网络后重试。")
			}
			offlineSnapshot = &models.OfflineSnapshot{
				ProfileID: snap.ProfileID, Name: snap.Name, Model: snap.Model,
				Skin: snap.SkinData, Cape: snap.CapeData,
			}
			if snap.Record.Skin != nil {
				offlineSnapshot.SkinHash = snap.Record.Skin.Hash
			}
			if snap.Record.Cape != nil {
				offlineSnapshot.CapeHash = snap.Record.Cape.Hash
			}
			config.OfflineSnapshot = offlineSnapshot
		}
	}
	var result *models.ApiResponse
	if req.HandoffID != "" {
		result = a.launcherService.LaunchBedWarsGameTraced(trace, config, version, account, logCallback, bedWars)
	} else {
		result = a.launcherService.LaunchGameTraced(trace, config, version, account, logCallback)
	}
	a.profileMu.Unlock()

	if result != nil && result.Success {
		a.opMu.Lock()
		delete(a.launchOps, trace.ID)
		a.opMu.Unlock()
		a.markLaunchSuccess(req.VersionID, gameDir, result)
		if req.HandoffID != "" {
			a.handoffMu.Lock()
			if a.consumedHandoffs == nil {
				a.consumedHandoffs = make(map[string]time.Time)
			}
			a.consumedHandoffs[req.HandoffID] = bedWars.Expires
			if a.pendingHandoff != nil && a.pendingHandoff.HandoffID == req.HandoffID {
				a.pendingHandoff = nil
				a.pinned = nil
			}
			a.handoffMu.Unlock()
		}
		if provider == "armorial" && !usedSnapshot {
			go func(owner, id string) {
				captureCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				_ = a.captureMinecraftSnapshot(captureCtx, owner, id)
			}(req.Owner, profileID)
		}
	} else if result != nil {
		a.opMu.Lock()
		if op := a.launchOps[trace.ID]; op != nil {
			op.State = "failed"
			op.Message = result.Error
		}
		a.opMu.Unlock()
	}
	a.publishGameSnapshot()
	return result
}

// launchLoaderLabel renders the loader field of a diagnostic record from the
// launch request ("fabric 0.14.21"); an empty result means vanilla and is
// normalized by the services layer.
func launchLoaderLabel(req LaunchGameRequest) string {
	loader := strings.TrimSpace(req.LoaderType)
	if loader == "" || strings.EqualFold(loader, "none") {
		return ""
	}
	if build := strings.TrimSpace(req.LoaderVersion); build != "" {
		return loader + " " + build
	}
	return loader
}

// GetLaunchDiagnostics returns the sanitized launch summaries of this session,
// most recent first (spec 0012 §8). The list is bounded and in-memory: a restart
// clears it, and no record contains the launch command, a token or a full local
// path.
func (a *App) GetLaunchDiagnostics() *models.ApiResponse {
	return &models.ApiResponse{
		Success: true,
		Data:    a.launcherService.RecentLaunchDiagnostics(),
	}
}

// CopyLaunchSummary hands the frontend the fixed-field, clipboard-ready summary
// for one launch id. It is generated from the sanitized record only, so the
// frontend never assembles text out of raw logs or config values.
func (a *App) CopyLaunchSummary(launchID string) *models.ApiResponse {
	for _, rec := range a.launcherService.RecentLaunchDiagnostics() {
		if rec.LaunchID == launchID {
			return &models.ApiResponse{Success: true, Data: services.LaunchSummaryText(rec)}
		}
	}
	return &models.ApiResponse{Success: false, Error: "no diagnostic for that launch"}
}

// markLaunchSuccess records the row's last-launch time only when the backend
// really started a process (pid > 0). Failed launches leave the instance
// library ordering untouched (spec 0012 §5.2).
func (a *App) markLaunchSuccess(versionID, gameDir string, result *models.ApiResponse) {
	data, ok := result.Data.(map[string]interface{})
	if !ok {
		return
	}
	pid, ok := data["pid"].(int)
	if !ok || pid <= 0 {
		return
	}
	_ = a.launcherService.RecordLastLaunch(versionID, gameDir, time.Now())
}

func (a *App) beginBedWarsLaunch(req LaunchGameRequest) (services.BedWarsLaunch, error) {
	a.handoffMu.Lock()
	defer a.handoffMu.Unlock()
	h := a.pendingHandoff
	if h == nil || h.HandoffID != req.HandoffID {
		return services.BedWarsLaunch{}, fmt.Errorf("the BedWars handoff is no longer available")
	}
	if a.handoffLaunching {
		return services.BedWarsLaunch{}, fmt.Errorf("Minecraft is already launching")
	}
	if err := h.Validate(time.Now()); err != nil {
		return services.BedWarsLaunch{}, err
	}
	if h.Version == interop.BedWarsVersion && normalizeProfileID(h.Match.ProfileUUID) != normalizeProfileID(req.ProfileID) {
		return services.BedWarsLaunch{}, fmt.Errorf("sign in to Samuel Client with the Armorial account and assigned profile for this match")
	}
	target := h.Match.JoinTarget
	if h.Version == interop.BedWarsVersion && target.GameVersion != req.VersionID || target.Host != req.JoinServer || target.Port != req.JoinPort {
		return services.BedWarsLaunch{}, fmt.Errorf("the selected game version or destination does not match the BedWars assignment")
	}
	expires, _ := time.Parse(time.RFC3339, h.ExpiresAt)
	match := services.BedWarsLaunch{GroupID: h.Match.GroupID, Expires: expires}
	if pin := a.pinned; pin != nil {
		if req.Owner != pin.owner || pin.ctx.Err() != nil {
			return services.BedWarsLaunch{}, fmt.Errorf("请重新连接 MatchCore Arena")
		}
		match.SessionActive = func() bool {
			a.handoffMu.Lock()
			defer a.handoffMu.Unlock()
			return pin.expires.After(time.Now()) && a.pinned == pin && pin.ctx.Err() == nil && a.pendingHandoff == h
		}
	}
	a.handoffLaunching = true
	return match, nil
}

// ==================== Launcher config (write) ====================

// UpdateLauncherConfig persists the user-editable subset of the launcher
// configuration and returns the full merged config.
func (a *App) UpdateLauncherConfig(cfg models.LauncherConfig) *models.ApiResponse {
	return a.launcherService.SaveLauncherConfig(cfg)
}

// ==================== Java installations (write) ====================

// GetSupportedJavaRuntimeVersions lists the maintained Temurin LTS versions.
func (a *App) GetSupportedJavaRuntimeVersions() *models.ApiResponse {
	return &models.ApiResponse{Success: true, Data: services.SupportedJavaRuntimeMajors()}
}

// GetDefaultJavaRuntimePath returns the portable default destination for a
// Java runtime major.
func (a *App) GetDefaultJavaRuntimePath(major int) *models.ApiResponse {
	path, err := services.DefaultJavaRuntimeDir(major)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	return &models.ApiResponse{Success: true, Data: path}
}

// InstallJavaRuntime downloads, extracts, and registers an Eclipse Temurin JRE.
func (a *App) InstallJavaRuntime(major int, destination string) *models.ApiResponse {
	versionID := fmt.Sprintf("java-%d", major)
	ctx, entry, busy := a.beginInstall(versionID)
	if busy {
		return busyResponse(versionID)
	}
	defer a.finishInstall(versionID, entry)
	a.trackTask(downloadTaskSpec{
		ID: versionID, Kind: taskKindJava, VersionID: versionID,
		Name:    fmt.Sprintf("Temurin Java %d", major),
		GameDir: destination,
		Params:  map[string]string{"java": fmt.Sprintf("%d", major), "destination": destination},
		Retry:   func() *models.ApiResponse { return a.InstallJavaRuntime(major, destination) },
	})

	installer := services.NewJavaRuntimeInstaller()
	report := a.taskProgress(versionID)
	progress := func(stage string, downloaded, total int64) {
		report(stage, fmt.Sprintf("Temurin Java %d", major), downloaded, total)
	}
	var installed *services.JavaRuntimeInstall
	var err error
	for attempt := 0; attempt < installRetryAttempts; attempt++ {
		installed, err = installer.Install(ctx, major, destination, progress)
		if err == nil || ctx.Err() != nil || attempt+1 == installRetryAttempts || !waitForInstallRetry(ctx, attempt) {
			break
		}
	}
	if err != nil {
		return a.installResult(ctx, versionID, &models.ApiResponse{Success: false, Error: err.Error()})
	}
	if ctx.Err() != nil {
		_ = os.RemoveAll(destination)
		return a.installResult(ctx, versionID, &models.ApiResponse{Success: false, Error: ctx.Err().Error()})
	}
	result := a.AddJavaInstallation(installed.JavaPath, fmt.Sprintf("Temurin Java %d", major))
	if !result.Success {
		_ = os.RemoveAll(destination)
	}
	return a.installResult(ctx, versionID, result)
}

// AddJavaInstallation registers a Java executable after detecting its version.
func (a *App) AddJavaInstallation(path, friendlyName string) *models.ApiResponse {
	if path == "" {
		return &models.ApiResponse{Success: false, Error: "path is required"}
	}

	version, err := services.DetectJavaVersion(path)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: "Failed to detect Java version: " + err.Error()}
	}

	java := &models.JavaInstallation{
		Path:         path,
		FriendlyName: friendlyName,
		Version:      version,
		IsDefault:    false,
	}

	if err := a.javaRepo.Create(java); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: java}
}

// UpdateJavaInstallation updates the path and/or friendly name of an existing
// Java installation, re-detecting the version when the path changes.
func (a *App) UpdateJavaInstallation(id int, path, friendlyName string) *models.ApiResponse {
	java, err := a.javaRepo.GetByID(int64(id))
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	if path != "" {
		java.Path = path
		version, err := services.DetectJavaVersion(path)
		if err != nil {
			return &models.ApiResponse{Success: false, Error: "Failed to detect Java version: " + err.Error()}
		}
		java.Version = version
	}

	if friendlyName != "" {
		java.FriendlyName = friendlyName
	}

	if err := a.javaRepo.Update(java); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: java}
}

// DeleteJavaInstallation removes a Java installation record.
func (a *App) DeleteJavaInstallation(id int) *models.ApiResponse {
	if err := a.javaRepo.Delete(int64(id)); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	return &models.ApiResponse{Success: true}
}

// SetDefaultJavaInstallation marks a Java installation as the default.
func (a *App) SetDefaultJavaInstallation(id int) *models.ApiResponse {
	if err := a.javaRepo.SetDefault(int64(id)); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	return &models.ApiResponse{Success: true}
}
