package session

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBrowserRestoreAndLogout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var challenge string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch body["grant_type"] {
		case "authorization_code":
			sum := sha256.Sum256([]byte(body["code_verifier"]))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || body["code"] != "one" {
				t.Error("bad redemption")
			}
		case "refresh_token":
			if body["refresh_token"] != "first" {
				t.Error("bad refresh")
			}
		case "urn:ietf:params:oauth:grant-type:token-exchange":
			if body["subject_token"] != "parent" || body["scope"] != "rw.launch" {
				t.Error("bad delegation")
			}
			fmt.Fprint(w, `{"success":true,"data":{"access_token":"child","expires_in":299}}`)
			return
		default:
			if body["action"] != "revoke" || body["revoke_handle"] != "family" {
				t.Error("bad revocation")
			}
			fmt.Fprint(w, `{"success":true}`)
			return
		}
		refresh := "first"
		if body["grant_type"] == "refresh_token" {
			refresh = "second"
		}
		fmt.Fprintf(w, `{"success":true,"data":{"access_token":"parent","expires_in":600,"subject":"owner","refresh_token":%q,"refresh_until":%q,"revoke_handle":"family"}}`, refresh, time.Now().Add(time.Hour).Format(time.RFC3339))
	}))
	defer core.Close()
	dir := t.TempDir()
	client := New(dir)
	client.store.Issuer = core.URL
	subject, err := client.Login(ctx, func(target string) {
		parts := strings.Split(strings.TrimPrefix(target, "https://auth.mcnb.dev/desktop#samuel."), ".")
		if len(parts) != 3 {
			t.Fatal("invalid browser URL")
		}
		challenge = parts[2]
		callback := "http://127.0.0.1:" + parts[0] + "/oauth/callback?code=one&state=" + parts[1]
		for _, suffix := range []string{"&state=duplicate", ""} {
			response, err := http.Get(callback + suffix)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if (response.StatusCode == 200) != (suffix == "") {
				t.Fatal("unexpected callback status")
			}
		}
	})
	if err != nil || subject != "owner" {
		t.Fatal(err)
	}
	restored := New(dir)
	restored.store.Issuer = core.URL
	grant, err := restored.Exchange(ctx, subject, "https://gyllir.mcnb.dev", "rw.launch", "")
	if err != nil || grant.Access != "child" {
		t.Fatal(err)
	}
	if err = restored.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Subject(); err != ErrLoginRequired {
		t.Fatal("old session active")
	}
}

func TestSharedRefreshAndOfflineLogout(t *testing.T) {
	var rotations, revocations atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var fields map[string]string
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Error(err)
			return
		}
		switch {
		case fields["grant_type"] == "refresh_token" && fields["refresh_token"] == "first":
			rotations.Add(1)
			fmt.Fprintf(w, `{"success":true,"data":{"access_token":"parent","expires_in":600,"subject":"owner","refresh_token":"next","refresh_until":%q,"revoke_handle":"family"}}`, time.Now().Add(time.Hour).Format(time.RFC3339))
		case fields["subject_token"] == "parent":
			if (fields["scope"] == "arena.play") != (fields["lease_id"] == "lease") {
				t.Error("lease mismatch")
			}
			fmt.Fprintf(w, `{"success":true,"data":{"access_token":%q,"expires_in":299}}`, fields["scope"])
		case fields["action"] == "revoke" && fields["revoke_handle"] == "family":
			revocations.Add(1)
			fmt.Fprint(w, `{"success":true}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer core.Close()
	dir := t.TempDir()
	newClient := func() *Client { c := New(dir); c.store.Issuer = core.URL; return c }
	c := newClient()
	if err := c.store.Login(Account{"owner", "first", time.Now().Add(time.Hour), "family", "1"}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan struct{})
	for _, target := range []struct{ resource, scope, lease string }{
		{"https://arena.mcnb.dev", "arena.play", "lease"},
		{"https://gyllir.mcnb.dev", "rw.launch", ""},
		{"https://yggdrasil.mcnb.dev", "minecraft.profiles", ""},
	} {
		go func() {
			<-start
			grant, err := c.Exchange(t.Context(), "owner", target.resource, target.scope, target.lease)
			if err != nil || grant.Access != target.scope {
				t.Errorf("%s exchange failed: %v", target.scope, err)
			}
			done <- struct{}{}
		}()
	}
	close(start)
	for range 3 {
		<-done
	}
	if rotations.Load() != 1 {
		t.Fatal("expected one refresh")
	}
	offline, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Logout(offline); err != errRemote {
		t.Fatal(err)
	}
	restarted := newClient()
	if _, err := restarted.Subject(); err != ErrLoginRequired {
		t.Fatal("session restored after logout")
	}
	if err := restarted.RetryRevocations(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pending, err := restarted.store.Pending(); err != nil || len(pending) != 0 || revocations.Load() != 1 {
		t.Fatal("revocation not drained")
	}
}
