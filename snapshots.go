package main

import (
	"context"
	"errors"
	"strings"

	"HRPMLW/internal/games/minecraft"
	"HRPMLW/internal/services"
	"HRPMLW/internal/session"
	"HRPMLW/internal/snapshot"
)

func normalizeProfileID(id string) string {
	return strings.ToLower(strings.ReplaceAll(id, "-", ""))
}

func (a *App) deleteMinecraftSnapshot(owner, profileID string) {
	if a.snapshotStore == nil || a.desktop == nil || owner == "" || profileID == "" {
		return
	}
	_ = a.snapshotStore.DeleteProfile(a.desktop.Issuer(), owner, "minecraft", normalizeProfileID(profileID))
}

// captureMinecraftSnapshot refreshes the verified presentation snapshot for
// one Armorial Minecraft profile. It only publishes a complete revision and
// fails closed (removing the old snapshot) when the authoritative appearance
// cannot be fully fetched.
func (a *App) captureMinecraftSnapshot(ctx context.Context, owner, profileID string) error {
	if a.snapshotStore == nil || a.desktop == nil || a.authService == nil {
		return errors.New("snapshot service unavailable")
	}
	profileID = normalizeProfileID(profileID)
	active, err := a.desktop.ActiveLogin()
	if err != nil {
		return err
	}
	if active.Subject != owner {
		return session.ErrChanged
	}
	issuer := a.desktop.Issuer()
	profiles, err := minecraft.Profiles(ctx, a.desktop, owner)
	if err != nil {
		return err
	}
	name := ""
	for _, p := range profiles {
		if normalizeProfileID(p.ID) == profileID {
			name = p.Name
			break
		}
	}
	if name == "" {
		_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
		return errors.New("Minecraft 角色已不存在")
	}
	grant, err := a.desktop.Exchange(ctx, owner, minecraft.Resource, "minecraft.profiles", "")
	if err != nil {
		return err
	}
	states, err := a.authService.FetchProfileTextures(grant.Access)
	if err != nil {
		_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
		return err
	}
	var state *services.ProfileTextureState
	for i := range states {
		if normalizeProfileID(states[i].ID) == profileID {
			state = &states[i]
			break
		}
	}
	if state == nil {
		_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
		return errors.New("Minecraft 角色外观信息不可用")
	}
	if state.Name != "" && state.Name != name {
		_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
		return errors.New("Minecraft 角色信息不一致")
	}
	model := state.Model
	if model == "" {
		model = "default"
	}
	if model != "default" && model != "slim" {
		_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
		return errors.New("Minecraft 角色模型不可用")
	}
	var skin, cape []byte
	if binding, ok := state.Textures["skin"]; ok && binding.Hash != "" {
		skin, err = a.authService.FetchTextureAsset(binding.Hash)
		if err != nil {
			_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
			return err
		}
	}
	if binding, ok := state.Textures["cape"]; ok && binding.Hash != "" {
		cape, err = a.authService.FetchTextureAsset(binding.Hash)
		if err != nil {
			_ = a.snapshotStore.DeleteProfile(issuer, owner, "minecraft", profileID)
			return err
		}
	}
	// Recheck the saved login before publishing. A changed owner or family
	// rejects the stale write even when remote revocation is still pending.
	current, err := a.desktop.ActiveLogin()
	if err != nil || current.Subject != owner || current.RevokeHandle != active.RevokeHandle {
		return session.ErrChanged
	}
	rec := snapshot.Record{
		Issuer: issuer, Owner: owner, Game: "minecraft", ProfileID: profileID,
		Name: name, Model: model, Family: current.RevokeHandle, Generation: current.Generation,
	}
	return a.snapshotStore.Save(rec, skin, cape)
}

// loadOfflineSnapshot returns the eligible snapshot for owner/profile. It
// requires a readable, committed, active Armorial login record for the same
// owner and family.
func (a *App) loadOfflineSnapshot(owner, profileID string) (snapshot.Snapshot, error) {
	if a.snapshotStore == nil || a.desktop == nil {
		return snapshot.Snapshot{}, snapshot.ErrNotFound
	}
	profileID = normalizeProfileID(profileID)
	active, err := a.desktop.ActiveLogin()
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	if active.Subject != owner {
		return snapshot.Snapshot{}, session.ErrChanged
	}
	snap, err := a.snapshotStore.Load(a.desktop.Issuer(), owner, "minecraft", profileID)
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	if snap.Family != active.RevokeHandle || snap.Generation != active.Generation {
		return snapshot.Snapshot{}, snapshot.ErrIncomplete
	}
	return snap, nil
}
