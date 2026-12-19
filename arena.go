package main

import (
	"HRPMLW/internal/interop"
	"HRPMLW/internal/session"
	"context"
	"crypto/sha256"
	"errors"
	ipc "github.com/CoreMatch/SamuelClient/desktopipc"
	"time"
)

// The broker is never registered as a Wails receiver.
type arenaHost struct{ app *App }

func (h arenaHost) Subject() (string, error) {
	if h.app.signingOut.Load() {
		return "", ipc.ErrMissing
	}
	owner, err := h.app.desktop.Subject()
	if err != nil && !errors.Is(err, session.ErrLoginRequired) {
		return "", ipc.ErrStorage
	}
	return owner, err
}
func (h arenaHost) Open(ctx context.Context, owner string) (string, error) {
	if h.app.signingOut.Load() {
		return "", ipc.ErrMissing
	}
	return h.app.desktop.Lease(ctx, owner, "open", "")
}
func (h arenaHost) Renew(ctx context.Context, owner, lease string) error {
	_, err := h.app.desktop.Lease(ctx, owner, "renew", lease)
	return err
}
func (h arenaHost) Close(ctx context.Context, owner, lease string) {
	_, _ = h.app.desktop.Lease(ctx, owner, "close", lease)
}
func (h arenaHost) MinecraftProfile(ctx context.Context, owner string) (ipc.Profile, error) {
	if h.app.signingOut.Load() {
		return ipc.Profile{}, ipc.ErrMissing
	}
	subject, err := h.app.desktop.Subject()
	if err != nil {
		if errors.Is(err, session.ErrLoginRequired) {
			return ipc.Profile{}, ipc.ErrMissing
		}
		return ipc.Profile{}, ipc.ErrStorage
	}
	if subject != owner {
		return ipc.Profile{}, ipc.ErrMissing
	}
	choices, err := h.app.minecraftChoices(ctx, owner)
	if err != nil {
		if errors.Is(err, session.ErrLoginRequired) {
			return ipc.Profile{}, ipc.ErrMissing
		}
		return ipc.Profile{}, ipc.ErrProfileUnavailable
	}
	for _, p := range choices.Profiles {
		if p.ID == choices.Selected {
			return ipc.Profile{ID: p.ID, Name: p.Name}, nil
		}
	}
	return ipc.Profile{}, ipc.ErrProfile
}

func (h arenaHost) Acquire(ctx context.Context, owner, lease string) (ipc.Grant, error) {
	grant, err := h.app.desktop.Exchange(ctx, owner, "https://arena.mcnb.dev", "arena.play", lease)
	if err != nil {
		return ipc.Grant{}, err
	}
	return ipc.Grant{Subject: owner, Token: grant.Access, Expires: grant.Expires.UTC()}, nil
}

type delivery struct {
	ctx     context.Context
	owner   string
	digest  [32]byte
	expires time.Time
	nonce   string
}

func (h arenaHost) Handoff(ctx context.Context, owner string, data []byte) (string, error) {
	var payload interop.HandoffPayload
	now := time.Now()
	if ipc.Decode(data, &payload) != nil || payload.Version == interop.ProtocolVersion && (payload.Match.GroupID != 0 || payload.Match.ProfileUUID != "") || payload.Nonce == "" || payload.Validate(now) != nil {
		return "", ipc.ErrAssignment
	}
	created, err := time.Parse(time.RFC3339, payload.CreatedAt)
	expires, _ := time.Parse(time.RFC3339, payload.ExpiresAt)
	if err != nil || created.After(now.Add(time.Minute)) || !expires.After(created) || expires.Sub(created) > interop.NonceWindow {
		return "", ipc.ErrAssignment
	}
	pin := &delivery{ctx, owner, sha256.Sum256(data), expires, payload.Nonce}
	if err = h.app.acceptPinned(&payload, pin); err != nil {
		return "", err
	}
	return payload.HandoffID, nil
}
func (a *App) dropDelivery(pin *delivery) {
	a.handoffMu.Lock()
	if a.pinned != pin {
		a.handoffMu.Unlock()
		return
	}
	a.pendingHandoff = nil
	a.pinned = nil
	a.handoffMu.Unlock()
	a.emit("interop:handoff", map[string]any{"status": "gone"})
}
