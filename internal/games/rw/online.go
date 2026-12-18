package rw

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"HRPMLW/internal/games/rw/game"
	"HRPMLW/internal/session"
)

const issuer = "gyllir.mcnb.dev"
const root = "https://" + issuer
const build = 176

var idPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var invalid = errors.New("Gyllir returned an invalid response")
var httpClient = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type Profile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Default  bool   `json:"is_default"`
	Eligible bool   `json:"eligible"`
}

func eligible(name string) bool {
	length := len(utf16.Encode([]rune(name)))
	return length >= 2 && length <= 20 && strings.TrimSpace(name) == name && !strings.Contains(name, " ") && !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "-") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func request(ctx context.Context, method, path, access string, input, out any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, root+"/v1/"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return errors.New("Gyllir is unavailable")
	}
	defer resp.Body.Close()
	var env struct {
		Success bool
		Data    json.RawMessage
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("Gyllir request failed (HTTP %d)", resp.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&env) != nil || !env.Success {
		return invalid
	}
	if out != nil && json.Unmarshal(env.Data, out) != nil {
		return invalid
	}
	return nil
}

func Profiles(ctx context.Context, auth *session.Client, subject string) ([]Profile, error) {
	grant, err := auth.Exchange(ctx, subject, root, "rw.profiles", "")
	if err != nil {
		return nil, err
	}
	var response struct{ Profiles []Profile }
	if err = request(ctx, "GET", "profiles", grant.Access, nil, &response); err != nil {
		return nil, err
	}
	if response.Profiles == nil || len(response.Profiles) > 32 {
		return nil, invalid
	}
	seen := map[string]bool{}
	for i, p := range response.Profiles {
		if !idPattern.MatchString(p.ID) || seen[p.ID] || p.ID == strings.Repeat("0", 32) {
			return nil, invalid
		}
		seen[p.ID] = true
		response.Profiles[i].Eligible = eligible(p.Name)
	}
	return response.Profiles, nil
}

func SaveProfile(ctx context.Context, auth *session.Client, subject, id, name string) (string, error) {
	if !eligible(name) {
		return "", errors.New("角色名须为 2 至 20 个 UTF-16 单位，不能含空格或以点、连字符开头。")
	}
	method, path := "POST", "profiles"
	if id != "" {
		if !idPattern.MatchString(id) {
			return "", invalid
		}
		method, path = "PATCH", "profiles/"+id
	}
	grant, err := auth.Exchange(ctx, subject, root, "rw.profiles", "")
	if err != nil {
		return "", err
	}
	var profile Profile
	if err = request(ctx, method, path, grant.Access, map[string]string{"name": name}, &profile); err != nil {
		return "", err
	}
	if !idPattern.MatchString(profile.ID) || id != "" && profile.ID != id {
		return "", invalid
	}
	return profile.ID, nil
}

type approval struct {
	Issuer   string    `json:"issuer"`
	Profile  Profile   `json:"selected_profile"`
	Build    int       `json:"game_version"`
	Expires  time.Time `json:"expires_at"`
	Token    string    `json:"rw_token"`
	TokenID  string    `json:"token_id"`
	LaunchID string    `json:"launch_id"`
}

func (a approval) matches(profile Profile) bool {
	return a.Issuer == issuer && a.Profile.ID == profile.ID && a.Profile.Name == profile.Name && a.Build == build && time.Now().Before(a.Expires)
}

func opaque(s string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(s) == 43 && len(raw) == 32
}

func launchOnline(ctx context.Context, auth *session.Client, subject, id string, spawn func(game.ArmorialCredential) error) error {
	list, err := Profiles(ctx, auth, subject)
	if err != nil {
		return err
	}
	var selected Profile
	for _, p := range list {
		if p.ID == id && p.Eligible {
			selected = p
		}
	}
	if selected.ID == "" {
		return errors.New("请选择有效的铁锈战争角色。")
	}
	grant, err := auth.Exchange(ctx, subject, root, "rw.launch", "")
	if err != nil {
		return err
	}
	var secret [32]byte
	rand.Read(secret[:])
	input := map[string]any{"issuer": issuer, "profile_id": id, "game_version": build, "client_token": base64.RawURLEncoding.EncodeToString(secret[:])}
	var login, launch approval
	if err = request(ctx, "POST", "auth/exchange", grant.Access, input, &login); err != nil {
		return err
	}
	if !opaque(login.TokenID) {
		return invalid
	}
	started := false
	defer func() {
		if !started {
			_ = request(context.WithoutCancel(ctx), "POST", "auth/revoke", grant.Access, map[string]string{"token_id": login.TokenID}, nil)
		}
	}()
	if !login.matches(selected) || !opaque(login.Token) {
		return invalid
	}
	if err = request(ctx, "POST", "auth/launch", login.Token, input, &launch); err != nil {
		return err
	}
	if !launch.matches(selected) || !opaque(launch.LaunchID) || launch.Expires.After(login.Expires) {
		return invalid
	}
	current, err := auth.Subject()
	if err != nil || current != subject || ctx.Err() != nil {
		return session.ErrChanged
	}
	err = spawn(game.ArmorialCredential{Issuer: issuer, ProfileID: id, LaunchID: launch.LaunchID, Token: login.Token})
	started = err == nil
	return err
}
