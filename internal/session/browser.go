package session

import (
	"HRPMLW/internal/devoverrides"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	ipc "github.com/CoreMatch/SamuelClient/desktopipc"
	"net"
	"net/http"
	"net/url"
	"time"
)

func nonce() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func authorize(ctx context.Context, open func(string)) (map[string]string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	host := listener.Addr().String()
	callback := "http://" + host + "/oauth/callback"
	state, verifier := nonce(), nonce()
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	result := make(chan string, 1)
	srv := http.Server{ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, MaxHeaderBytes: 4096}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || r.Method != "GET" || r.Host != host || r.URL.EscapedPath() != "/oauth/callback" || len(q) != 2 || len(q["state"]) != 1 || q.Get("state") != state {
			http.Error(w, "Invalid callback", 400)
			return
		}
		code := q.Get("code")
		if !(len(q["code"]) == 1 && code != "" || len(q["error"]) == 1 && q.Get("error") == "access_denied") {
			http.Error(w, "Invalid callback", 400)
			return
		}
		select {
		case result <- code:
			fmt.Fprintln(w, "请返回 SamuelClient。You may close this tab.")
		default:
			http.Error(w, "Already handled", 409)
		}
	})
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(listener) }()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if srv.Shutdown(shutdown) != nil {
			srv.Close()
		}
	}()
	open(fmt.Sprintf("%s/desktop#samuel.%d.%s.%s", devoverrides.URL(ipc.Channel, "SC_AUTH_BASE_URL", "https://auth.mcnb.dev"), listener.Addr().(*net.TCPAddr).Port, state, challenge))
	select {
	case code := <-result:
		if code == "" {
			return nil, errors.New("authorization cancelled")
		}
		return map[string]string{"grant_type": "authorization_code", "redirect_uri": callback, "code": code, "code_verifier": verifier}, nil
	case err := <-stopped:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
