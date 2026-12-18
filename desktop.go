package main

import (
	"HRPMLW/internal/games/rw"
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

func (a *App) SaveWarfareProfile(subject, id, name string) (string, error) {
	return rw.SaveProfile(a.ctx, a.desktop, subject, id, name)
}

func (a *App) LaunchWarfare(subject, mode, id string) error {
	return a.warfare.Launch(a.ctx, a.desktop, subject, mode, id)
}
