package services

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"HRPMLW/internal/models"
)

// offlineYggdrasil is an ephemeral loopback Yggdrasil server that presents one
// verified snapshot profile to a single game process. It issues only local
// random tokens; no online credential is created or replayed.
type offlineYggdrasil struct {
	server      *http.Server
	listener    net.Listener
	url         string
	meta        []byte
	token       string
	clientToken string
	profileID   string
	name        string
	profileJSON []byte
	textures    map[string][]byte
	closeOnce   sync.Once
}

func randomLocalToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func startOfflineYggdrasil(snap models.OfflineSnapshot) (*offlineYggdrasil, error) {
	id := strings.ToLower(strings.ReplaceAll(snap.ProfileID, "-", ""))
	if len(id) != 32 {
		return nil, errors.New("invalid snapshot profile")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return nil, errors.New("invalid snapshot profile")
	}
	if snap.Name == "" || len(snap.Name) > 16 {
		return nil, errors.New("invalid snapshot name")
	}
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		return nil, err
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	token, err := randomLocalToken()
	if err != nil {
		return nil, err
	}
	clientToken, err := randomLocalToken()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &offlineYggdrasil{
		listener: listener, url: "http://" + listener.Addr().String(),
		token: token, clientToken: clientToken, profileID: id, name: snap.Name,
		textures: map[string][]byte{},
	}
	meta := map[string]any{
		"meta": map[string]any{
			"serverName":            "SamuelClient offline snapshot",
			"implementationName":    "SamuelClient",
			"implementationVersion": "1.0",
		},
		"skinDomains":        []string{"127.0.0.1", "localhost"},
		"signaturePublickey": string(pubPEM),
	}
	s.meta, err = json.Marshal(meta)
	if err != nil {
		listener.Close()
		return nil, err
	}
	textures := map[string]any{}
	if len(snap.Skin) > 0 {
		hash := snap.SkinHash
		if hash == "" {
			sum := sha256.Sum256(snap.Skin)
			hash = hex.EncodeToString(sum[:])
		}
		s.textures[hash] = snap.Skin
		entry := map[string]any{"url": s.url + "/textures/" + hash}
		if snap.Model == "slim" {
			entry["metadata"] = map[string]string{"model": "slim"}
		}
		textures["SKIN"] = entry
	}
	if len(snap.Cape) > 0 {
		hash := snap.CapeHash
		if hash == "" {
			sum := sha256.Sum256(snap.Cape)
			hash = hex.EncodeToString(sum[:])
		}
		s.textures[hash] = snap.Cape
		textures["CAPE"] = map[string]any{"url": s.url + "/textures/" + hash}
	}
	payload, err := json.Marshal(map[string]any{
		"timestamp":   time.Now().UnixMilli(),
		"profileId":   id,
		"profileName": snap.Name,
		"textures":    textures,
	})
	if err != nil {
		listener.Close()
		return nil, err
	}
	value := base64.StdEncoding.EncodeToString(payload)
	digest := sha1.Sum([]byte(value))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, digest[:])
	if err != nil {
		listener.Close()
		return nil, err
	}
	profile := map[string]any{
		"id":   id,
		"name": snap.Name,
		"properties": []map[string]string{{
			"name": "textures", "value": value, "signature": base64.StdEncoding.EncodeToString(signature),
		}},
	}
	s.profileJSON, err = json.Marshal(profile)
	if err != nil {
		listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handle)
	s.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.server.Serve(listener) }()
	return s, nil
}

func (s *offlineYggdrasil) URL() string      { return s.url }
func (s *offlineYggdrasil) MetaJSON() string { return string(s.meta) }
func (s *offlineYggdrasil) Token() string    { return s.token }
func (s *offlineYggdrasil) Client() string   { return s.clientToken }

func (s *offlineYggdrasil) Close() {
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.server.Shutdown(ctx)
	})
}

func (s *offlineYggdrasil) normalizedID(raw string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
}

func (s *offlineYggdrasil) handle(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && (path == "/" || path == ""):
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(s.meta)
	case r.Method == http.MethodPost && path == "/authserver/authenticate":
		s.writeSession(w)
	case r.Method == http.MethodPost && path == "/authserver/refresh":
		s.writeSession(w)
	case r.Method == http.MethodPost && path == "/authserver/validate":
		body := readFormOrJSON(r)
		if body["accessToken"] == s.token {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, `{"error":"ForbiddenOperationException","errorMessage":"Invalid token."}`, http.StatusForbidden)
	case r.Method == http.MethodPost && path == "/authserver/invalidate":
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && path == "/sessionserver/session/minecraft/join":
		body := readFormOrJSON(r)
		if body["accessToken"] == s.token && s.normalizedID(body["selectedProfile"]) == s.profileID {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, `{"error":"ForbiddenOperationException","errorMessage":"Invalid token."}`, http.StatusForbidden)
	case r.Method == http.MethodGet && path == "/sessionserver/session/minecraft/hasJoined":
		if strings.TrimSpace(r.URL.Query().Get("username")) == s.name {
			_, _ = w.Write(s.profileJSON)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/sessionserver/session/minecraft/profile/"):
		if s.normalizedID(strings.TrimPrefix(path, "/sessionserver/session/minecraft/profile/")) == s.profileID {
			_, _ = w.Write(s.profileJSON)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/textures/"):
		data, ok := s.textures[strings.TrimPrefix(path, "/textures/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	default:
		http.NotFound(w, r)
	}
}

func (s *offlineYggdrasil) writeSession(w http.ResponseWriter) {
	profile := map[string]string{"id": s.profileID, "name": s.name}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accessToken":       s.token,
		"clientToken":       s.clientToken,
		"availableProfiles": []map[string]string{profile},
		"selectedProfile":   profile,
	})
}

func readFormOrJSON(r *http.Request) map[string]string {
	out := map[string]string{}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if len(raw) == 0 {
		return out
	}
	if json.Unmarshal(raw, &out) == nil {
		return out
	}
	if values, err := url.ParseQuery(string(raw)); err == nil {
		for key := range values {
			out[key] = values.Get(key)
		}
	}
	return out
}
