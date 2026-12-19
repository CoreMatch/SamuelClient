package services

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"HRPMLW/internal/models"
)

func TestOfflineYggdrasilServesSnapshotProfile(t *testing.T) {
	skin := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, []byte("skin")...)
	cape := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, []byte("cape")...)
	srv, err := startOfflineYggdrasil(models.OfflineSnapshot{
		ProfileID: "0123456789abcdef0123456789abcdef", Name: "Steve", Model: "slim",
		Skin: skin, Cape: cape,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	metaResp, err := http.Get(srv.URL() + "/")
	if err != nil {
		t.Fatal(err)
	}
	metaBody, _ := io.ReadAll(metaResp.Body)
	metaResp.Body.Close()
	var meta struct {
		SkinDomains        []string `json:"skinDomains"`
		SignaturePublickey string   `json:"signaturePublickey"`
	}
	if json.Unmarshal(metaBody, &meta) != nil || len(meta.SkinDomains) == 0 || !strings.Contains(meta.SignaturePublickey, "BEGIN PUBLIC KEY") {
		t.Fatalf("unexpected meta: %s", metaBody)
	}

	// The launcher passes the local token; validate accepts it.
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/authserver/validate", strings.NewReader(`{"accessToken":"`+srv.Token()+`"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("validate status = %d", resp.StatusCode)
	}

	profileResp, err := http.Get(srv.URL() + "/sessionserver/session/minecraft/profile/0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	var profile struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Properties []struct {
			Name      string `json:"name"`
			Value     string `json:"value"`
			Signature string `json:"signature"`
		} `json:"properties"`
	}
	if json.NewDecoder(profileResp.Body).Decode(&profile) != nil {
		t.Fatal("bad profile response")
	}
	profileResp.Body.Close()
	if profile.Name != "Steve" || len(profile.Properties) != 1 || profile.Properties[0].Signature == "" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	decoded, err := base64.StdEncoding.DecodeString(profile.Properties[0].Value)
	if err != nil {
		t.Fatal(err)
	}
	var textures struct {
		Textures map[string]struct {
			URL      string            `json:"url"`
			Metadata map[string]string `json:"metadata"`
		} `json:"textures"`
	}
	if json.Unmarshal(decoded, &textures) != nil || textures.Textures["SKIN"].Metadata["model"] != "slim" || textures.Textures["CAPE"].URL == "" {
		t.Fatalf("unexpected textures: %s", decoded)
	}
	assetResp, err := http.Get(textures.Textures["SKIN"].URL)
	if err != nil {
		t.Fatal(err)
	}
	assetBody, _ := io.ReadAll(assetResp.Body)
	assetResp.Body.Close()
	if string(assetBody) != string(skin) {
		t.Fatal("served skin bytes differ")
	}
}
