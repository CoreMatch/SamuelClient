package minecraft

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"HRPMLW/internal/services"
	"HRPMLW/internal/session"
)

const Resource = "https://ha.mcnb.dev"

type Broker interface {
	Exchange(context.Context, string, string, string, string) (session.Grant, error)
	Subject() (string, error)
}
type Profile struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Default     bool    `json:"is_default"`
	DeleteAfter *string `json:"delete_after,omitempty"`
}
type Native struct {
	Access   string    `json:"accessToken"`
	Client   string    `json:"clientToken"`
	Selected Profile   `json:"selectedProfile"`
	Expires  time.Time `json:"expires_at"`
}

var validID = regexp.MustCompile("^[a-f0-9]{32}$")
var validName = regexp.MustCompile("^[a-zA-Z0-9_]{1,16}$")
var invalid = errors.New("Minecraft 角色不可用，请重新选择角色或登录")

func OfflineID(name string) (string, error) {
	if !validName.MatchString(name) {
		return "", errors.New("离线名称仅支持 1 至 16 个英文字母、数字或下划线")
	}
	// Minecraft uses Java UUID.nameUUIDFromBytes for offline players.
	sum := md5.Sum([]byte("OfflinePlayer:" + name))
	sum[6] = sum[6]&15 | 48
	sum[8] = sum[8]&63 | 128
	return hex.EncodeToString(sum[:]), nil
}

func request(ctx context.Context, b Broker, owner, scope, path string, body []byte, result any) error {
	if owner == "" {
		return invalid
	}
	grant, err := b.Exchange(ctx, owner, Resource, scope, "")
	if err != nil {
		return err
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, services.HRPAuthBaseURL+"/player/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+grant.Access)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接 Minecraft 认证服务，请重试")
	}
	defer res.Body.Close()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&envelope) != nil || json.Unmarshal(envelope.Data, result) != nil {
		return invalid
	}
	if subject, err := b.Subject(); err != nil || subject != owner {
		return session.ErrLoginRequired
	}
	return nil
}

func Profiles(ctx context.Context, b Broker, owner string) ([]Profile, error) {
	var data struct {
		Profiles []Profile `json:"profiles"`
	}
	if err := request(ctx, b, owner, "minecraft.profiles", "profiles", nil, &data); err != nil {
		return nil, err
	}
	out := []Profile{}
	for _, p := range data.Profiles {
		if p.DeleteAfter == nil && validID.MatchString(p.ID) && p.Name != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func Launch(ctx context.Context, b Broker, owner, id string) (Native, error) {
	if !validID.MatchString(id) {
		return Native{}, invalid
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	client := hex.EncodeToString(nonce[:])
	body, _ := json.Marshal(map[string]string{"profile_id": id, "client_token": client})
	var data Native
	if err := request(ctx, b, owner, "minecraft.launch", "session/exchange", body, &data); err != nil {
		return Native{}, err
	}
	if data.Client != client || data.Access == "" || data.Selected.ID != id || data.Selected.Name == "" || !data.Expires.After(time.Now()) {
		return Native{}, invalid
	}
	return data, nil
}
