package main

import (
	"testing"

	"HRPMLW/internal/games/minecraft"
)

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
