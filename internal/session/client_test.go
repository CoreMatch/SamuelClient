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
