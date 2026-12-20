package main

import (
	"testing"

	"HRPMLW/internal/games/minecraft"
)

func TestReleaseShellHidesMicrosoftEntry(t *testing.T) {
	old := microsoftLoginAvailable
	t.Cleanup(func() { microsoftLoginAvailable = old })
	microsoftLoginAvailable = false
	app := newTestApp()

	snap := app.shellSnapshot()
	if snap.MicrosoftAvailable {
		t.Fatal("MicrosoftAvailable = true, want false in release")
	}
	if snap.MinecraftProvider != "armorial" {
		t.Fatalf("MinecraftProvider = %q, want armorial", snap.MinecraftProvider)
	}
	if res := app.SetMinecraftProvider("microsoft"); res.Success {
		t.Fatal("SetMinecraftProvider(microsoft) succeeded while hidden")
	}
	if res := app.MicrosoftBeginDeviceCode(); res.Success {
		t.Fatal("MicrosoftBeginDeviceCode succeeded while hidden")
	}

	microsoftLoginAvailable = true
	if !app.shellSnapshot().MicrosoftAvailable {
		t.Fatal("MicrosoftAvailable = false, want true in development")
	}
}

func TestChooseMinecraftProfile(t *testing.T) {
	profiles := []minecraft.Profile{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Primary", Default: true},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "Alt"},
	}
	for _, tc := range []struct {
		name     string
		profiles []minecraft.Profile
		saved    string
		want     string
	}{
		{"remembered profile wins over default", profiles, profiles[1].ID, profiles[1].ID},
		{"missing remembered profile opens picker", profiles, "cccccccccccccccccccccccccccccccc", ""},
		{"default chosen without remembered value", profiles, "", profiles[0].ID},
		{"single profile chosen without default", []minecraft.Profile{{ID: profiles[1].ID, Name: "Alt"}}, "", profiles[1].ID},
		{"multiple profiles without default require choice", []minecraft.Profile{{ID: profiles[1].ID, Name: "Alt"}, {ID: "cccccccccccccccccccccccccccccccc", Name: "Third"}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chooseMinecraftProfile(tc.profiles, tc.saved); got != tc.want {
				t.Fatalf("chooseMinecraftProfile() = %q, want %q", got, tc.want)
			}
		})
	}
}
