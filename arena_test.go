package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPinnedDelivery(t *testing.T) {
	app := newTestApp()
	host := arenaHost{app}
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	p := handoffFixture()
	p.Version = 2
	p.Nonce = "test-nonce"
	p.Match.GroupID = 42
	p.Match.MatchID = "g-42"
	p.Match.ProfileUUID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	p.Match.JoinTarget.GameVersion = "1.8.9"
	p.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	p.ExpiresAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	data, _ := json.Marshal(p)
	for range 2 {
		if id, err := host.Handoff(ctx, "owner", data); err != nil || id != p.HandoffID {
			t.Fatal(id, err)
		}
	}
	p.HandoffID = "8b2f0c1e-3a7d-4e5f-8b21-6c9d0e1f2a3b"
	replay, _ := json.Marshal(p)
	if _, err := host.Handoff(ctx, "owner", replay); err == nil {
		t.Fatal("replayed nonce")
	}
	req := LaunchGameRequest{AuthType: "hrpauth", DesktopOwner: "other", UUID: p.Match.ProfileUUID, VersionID: p.Match.JoinTarget.GameVersion, HandoffID: handoffFixture().HandoffID, JoinServer: p.Match.JoinTarget.Host, JoinPort: p.Match.JoinTarget.Port}
	if _, err := app.beginBedWarsLaunch(req); err == nil {
		t.Fatal("wrong owner")
	}
	req.DesktopOwner = "owner"
	match, err := app.beginBedWarsLaunch(req)
	if err != nil || match.SessionActive == nil || !match.SessionActive() {
		t.Fatal(err)
	}
	disconnect()
	if match.SessionActive() {
		t.Fatal("stale launch after disconnect")
	}
}

func TestStandardPinnedDelivery(t *testing.T) {
	app := newTestApp()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := handoffFixture()
	p.Nonce = "nonce"
	p.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	p.ExpiresAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	data, _ := json.Marshal(p)
	if _, err := (arenaHost{app}).Handoff(ctx, "owner", data); err != nil {
		t.Fatal(err)
	}
	req := LaunchGameRequest{AuthType: "hrpauth", DesktopOwner: "owner", HandoffID: p.HandoffID, JoinServer: p.Match.JoinTarget.Host, JoinPort: p.Match.JoinTarget.Port}
	match, err := app.beginBedWarsLaunch(req)
	if err != nil || match.GroupID != 0 || !match.SessionActive() {
		t.Fatal(err)
	}
	cancel()
	if match.SessionActive() {
		t.Fatal("disconnected")
	}
}
