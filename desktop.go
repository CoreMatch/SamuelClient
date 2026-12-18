package main

import (
	"HRPMLW/internal/games/minecraft"
	"HRPMLW/internal/games/rw"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/session"
	"errors"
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
	return a.desktop.Login(a.ctx, func(url string) { runtime.BrowserOpenURL(a.ctx, url) })
}

func (a *App) DesktopLogout() error {
	a.signingOut.Store(true)
	defer a.signingOut.Store(false)
	if a.arena != nil {
		a.arena.Invalidate()
	}
	a.warfare.Cancel()
	return a.desktop.Logout(a.ctx)
}

func (a *App) WarfareState() rw.State {
	owner, _ := a.desktop.Subject()
	return a.warfare.State(owner)
}

func (a *App) ChooseWarfareDirectory(automatic bool) error {
	if automatic {
		return a.warfare.Choose("")
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Rusted Warfare"})
	if err != nil || dir == "" {
		return err
	}
	return a.warfare.Choose(dir)
}

func (a *App) WarfareProfiles(subject string) ([]rw.Profile, error) {
	return rw.Profiles(a.ctx, a.desktop, subject)
}

func (a *App) SelectWarfareProfile(subject, id string) error {
	return a.warfare.SelectProfile(a.ctx, a.desktop, subject, id)
}

func (a *App) SaveWarfareProfile(subject, id, name string) (string, error) {
	return rw.SaveProfile(a.ctx, a.desktop, subject, id, name)
}

func (a *App) LaunchWarfare(subject, mode, id string) error {
	return a.warfare.Launch(a.ctx, a.desktop, subject, mode, id)
}

type MinecraftChoices struct {
	Profiles []minecraft.Profile `json:"profiles"`
	Selected string              `json:"selected"`
}

func minecraftKey(owner string) string {
	return "minecraft.profile." + minecraft.Resource + "." + owner
}
func (a *App) MinecraftProfiles(owner string) (MinecraftChoices, error) {
	profiles, err := minecraft.Profiles(a.ctx, a.desktop, owner)
	if err != nil {
		return MinecraftChoices{}, err
	}
	result := MinecraftChoices{Profiles: profiles}
	setting, _ := repository.NewSettingRepository().Get(minecraftKey(owner))
	for _, p := range profiles {
		if setting != nil && p.ID == setting.Value {
			result.Selected = p.ID
			break
		}
		if p.Default || len(profiles) == 1 {
			result.Selected = p.ID
		}
	}
	return result, nil
}
func (a *App) SelectMinecraftProfile(owner, id string) (minecraft.Profile, error) {
	choices, err := a.MinecraftProfiles(owner)
	if err != nil {
		return minecraft.Profile{}, err
	}
	for _, p := range choices.Profiles {
		if p.ID == id {
			return p, repository.NewSettingRepository().Set(minecraftKey(owner), id, "string", "Minecraft profile")
		}
	}
	return minecraft.Profile{}, errors.New("请重新选择 Minecraft 角色")
}
func (a *App) OfflineMinecraftID(name string) (string, error) { return minecraft.OfflineID(name) }

func (a *App) RemoveLegacyMinecraftSessions(ids []string) error {
	return a.tokenStore.RemoveLegacy(ids)
}
