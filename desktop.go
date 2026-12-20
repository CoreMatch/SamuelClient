package main

import (
	"HRPMLW/internal/games/minecraft"
	"HRPMLW/internal/games/rw"
	"HRPMLW/internal/models"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/session"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) DesktopAccount() (string, error) {
	owner, err := a.desktop.Subject()
	if errors.Is(err, session.ErrLoginRequired) {
		return "", nil
	}
	return owner, err
}

func (a *App) DesktopLogin() (string, error) {
	a.profileMu.Lock()
	a.sessionEpoch.Add(1)
	a.profileMu.Unlock()
	owner, err := a.desktop.Login(a.ctx, func(url string) { runtime.BrowserOpenURL(a.ctx, url) })
	if err == nil {
		a.publishGameSnapshot()
	}
	return owner, err
}

func (a *App) DesktopLogout() error {
	a.signingOut.Store(true)
	defer a.signingOut.Store(false)
	owner, _ := a.desktop.ActiveLogin()
	a.profileMu.Lock()
	a.sessionEpoch.Add(1)
	if a.accountCancel != nil {
		a.accountCancel()
	}
	a.accountCtx, a.accountCancel = context.WithCancel(context.Background())
	a.opMu.Lock()
	for id, cancel := range a.launchCancels {
		cancel()
		delete(a.launchCancels, id)
	}
	a.opMu.Unlock()
	if a.arena != nil {
		a.arena.Invalidate()
	}
	a.warfare.Cancel()
	if owner.Subject != "" {
		// Eligibility is bound to the active record, which logout retires
		// durably; also remove the snapshot files and selections.
		_ = a.snapshotStore.InvalidateOwner(a.desktop.Issuer(), owner.Subject)
		_ = repository.NewSettingRepository().Delete(minecraftKey(owner.Subject))
		_ = repository.NewSettingRepository().Delete("rw.gyllir.mcnb.dev.profile." + owner.Subject)
	}
	a.profileMu.Unlock()
	err := a.desktop.Logout(a.ctx)
	a.publishGameSnapshot()
	return err
}

func (a *App) WarfareState() rw.State {
	owner, _ := a.desktop.Subject()
	return a.warfare.State(owner)
}

func (a *App) ChooseWarfareDirectory(automatic bool) error {
	if automatic {
		if err := a.warfare.Choose(""); err != nil {
			return err
		}
		a.publishGameSnapshot()
		return nil
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Rusted Warfare"})
	if err != nil || dir == "" {
		return err
	}
	if err := a.warfare.Choose(dir); err != nil {
		return err
	}
	a.publishGameSnapshot()
	return nil
}

func (a *App) WarfareProfiles(subject string) ([]rw.Profile, error) {
	return rw.Profiles(a.ctx, a.desktop, subject)
}

func (a *App) SelectWarfareProfile(subject, id string) error {
	a.profileMu.Lock()
	defer a.profileMu.Unlock()
	if err := a.warfare.SelectProfile(a.ctx, a.desktop, subject, id); err != nil {
		return err
	}
	a.sessionEpoch.Add(1)
	a.publishGameSnapshot()
	return nil
}

func (a *App) SaveWarfareProfile(subject, id, name string) (string, error) {
	saved, err := rw.SaveProfile(a.ctx, a.desktop, subject, id, name)
	if err == nil {
		a.publishGameSnapshot()
	}
	return saved, err
}

// LaunchWarfare starts the single Armorial/Gyllir RW launch path. The old
// Original/stock mode parameter is gone so legacy callers cannot request it.
func (a *App) LaunchWarfare(subject, id string) error {
	a.profileMu.Lock()
	accountCtx := a.accountCtx
	a.profileMu.Unlock()
	active, err := a.desktop.ActiveLogin()
	if err != nil || active.Subject != subject {
		return session.ErrLoginRequired
	}
	ctx := accountCtx
	if ctx == nil {
		ctx = context.Background()
	}
	err = a.warfare.Launch(ctx, a.desktop, subject, id)
	a.publishGameSnapshot()
	return err
}

type MinecraftChoices struct {
	Profiles  []minecraft.Profile `json:"profiles"`
	Selected  string              `json:"selected"`
	Persisted bool                `json:"persisted"`
	Offline   bool                `json:"offline,omitempty"`
}

func minecraftKey(owner string) string {
	return "minecraft.profile." + minecraft.Resource + "." + owner
}

func chooseMinecraftProfile(profiles []minecraft.Profile, saved string) string {
	if saved != "" {
		for _, p := range profiles {
			if p.ID == saved {
				return p.ID
			}
		}
		// A remembered profile that disappeared must open the picker rather
		// than silently selecting a different identity.
		return ""
	}
	for _, p := range profiles {
		if p.Default {
			return p.ID
		}
	}
	if len(profiles) == 1 {
		return profiles[0].ID
	}
	return ""
}

func (a *App) minecraftChoices(ctx context.Context, owner string) (MinecraftChoices, error) {
	profiles, err := minecraft.Profiles(ctx, a.desktop, owner)
	if err != nil {
		return MinecraftChoices{}, err
	}
	saved := ""
	if setting, _ := repository.NewSettingRepository().Get(minecraftKey(owner)); setting != nil {
		saved = setting.Value
	}
	selected := chooseMinecraftProfile(profiles, saved)
	return MinecraftChoices{
		Profiles:  profiles,
		Selected:  selected,
		Persisted: saved != "" && normalizeProfileID(saved) == selected,
	}, nil
}

// offlineMinecraftChoices exposes the selected profile from a verified local
// snapshot so the same Play action stays available during a confirmed Core
// outage. Any reachable rejection keeps the live error instead.
func (a *App) offlineMinecraftChoices() (MinecraftChoices, bool) {
	if a.desktop == nil {
		return MinecraftChoices{}, false
	}
	active, err := a.desktop.ActiveLogin()
	if err != nil {
		return MinecraftChoices{}, false
	}
	saved := normalizeProfileID(getSetting(minecraftKey(active.Subject)))
	if len(saved) != 32 || strings.Trim(saved, "0123456789abcdef") != "" {
		return MinecraftChoices{}, false
	}
	snap, err := a.loadOfflineSnapshot(active.Subject, saved)
	if err != nil {
		return MinecraftChoices{}, false
	}
	return MinecraftChoices{
		Profiles:  []minecraft.Profile{{ID: snap.ProfileID, Name: snap.Name, Default: true}},
		Selected:  snap.ProfileID,
		Persisted: true,
		Offline:   true,
	}, true
}

func (a *App) MinecraftProfiles(owner string) (MinecraftChoices, error) {
	choices, err := a.minecraftChoices(a.ctx, owner)
	if err != nil {
		if a.desktop != nil && a.desktop.ProbeCore(a.ctx) == session.Unreachable {
			if cached, ok := a.offlineMinecraftChoices(); ok {
				return cached, nil
			}
		}
		return choices, err
	}
	// A remembered profile that is no longer active stops being selectable,
	// and its offline snapshot is removed once known.
	if setting, _ := repository.NewSettingRepository().Get(minecraftKey(owner)); setting != nil && setting.Value != "" && choices.Selected == "" {
		a.deleteMinecraftSnapshot(owner, setting.Value)
	}
	return choices, nil
}

func (a *App) SelectMinecraftProfile(owner, id string) (minecraft.Profile, error) {
	a.profileMu.Lock()
	choices, err := a.minecraftChoices(a.ctx, owner)
	if err != nil {
		a.profileMu.Unlock()
		return minecraft.Profile{}, err
	}
	var selected *minecraft.Profile
	for i := range choices.Profiles {
		if choices.Profiles[i].ID == id {
			selected = &choices.Profiles[i]
			break
		}
	}
	if selected == nil {
		a.profileMu.Unlock()
		return minecraft.Profile{}, errors.New("请重新选择 Minecraft 角色")
	}
	if err = repository.NewSettingRepository().Set(minecraftKey(owner), id, "string", "Minecraft profile"); err != nil {
		a.profileMu.Unlock()
		return minecraft.Profile{}, err
	}
	a.sessionEpoch.Add(1)
	a.profileMu.Unlock()
	captureCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	_ = a.captureMinecraftSnapshot(captureCtx, owner, id)
	cancel()
	a.publishGameSnapshot()
	return *selected, nil
}

// ==================== Independent Microsoft identity ====================

func (a *App) MicrosoftAccount() *models.ApiResponse {
	if acc := a.microsoftAccount(); acc != nil {
		return &models.ApiResponse{Success: true, Data: acc}
	}
	return &models.ApiResponse{Success: true, Data: nil}
}

func (a *App) MicrosoftSignOut() *models.ApiResponse {
	if acc := a.microsoftAccount(); acc != nil && a.tokenStore != nil {
		_ = a.tokenStore.Delete(acc.ID)
	}
	a.clearMicrosoftAccount()
	a.publishGameSnapshot()
	return &models.ApiResponse{Success: true}
}

// AdoptMicrosoftAccount migrates display metadata from a pre-upgrade local
// record. The token entry itself must already exist and match the profile.
func (a *App) AdoptMicrosoftAccount(id, uuid, username string) *models.ApiResponse {
	if !strings.HasPrefix(id, "ms-") || uuid == "" || username == "" || a.tokenStore == nil {
		return &models.ApiResponse{Success: false, Error: "invalid Microsoft record"}
	}
	pair, err := a.tokenStore.Get(id)
	if err != nil || normalizeProfileID(pair.Profile) != normalizeProfileID(uuid) {
		return &models.ApiResponse{Success: false, Error: "Microsoft session not found"}
	}
	pair.Username = username
	if err = a.tokenStore.Set(id, pair); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if err = a.saveMicrosoftAccount(MicrosoftAccount{ID: id, UUID: uuid, Username: username}); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	a.publishGameSnapshot()
	return &models.ApiResponse{Success: true}
}

func (a *App) RemoveLegacyMinecraftSessions(ids []string) error {
	return a.tokenStore.RemoveLegacy(ids)
}
