package minecraft

import (
	"HRPMLW/internal/services"
	"HRPMLW/internal/session"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type broker struct{ subject string }

func (b broker) Subject() (string, error) { return b.subject, nil }
func (b broker) Exchange(_ context.Context, owner, resource, scope, lease string) (session.Grant, error) {
	if owner != "owner" || resource != Resource || lease != "" {
		return session.Grant{}, invalid
	}
	return session.Grant{Access: scope}, nil
}

func TestDesktopSession(t *testing.T) {
	id, err := OfflineID("Steve")
	if err != nil || id != "5627dd98e6be3c21b8a8e92344183641" {
		t.Fatal(id, err)
	}
	if _, err = OfflineID("bad name"); err == nil {
		t.Fatal("invalid name")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/player/profiles":
			if r.Header.Get("Authorization") != "Bearer minecraft.profiles" || r.Method != "GET" {
				t.Error("profile grant")
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"profiles": []any{Profile{ID: id, Name: "Steve"}, Profile{ID: id, Name: "deleted", DeleteAfter: &id}}}})
		case "/player/session/exchange":
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if r.Header.Get("Authorization") != "Bearer minecraft.launch" || r.Method != "POST" || len(body["client_token"]) != 32 {
				t.Error("launch grant")
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"accessToken": "native", "clientToken": body["client_token"], "selectedProfile": Profile{ID: id, Name: "Steve"}, "expires_at": "2099-01-01T00:00:00Z"}})
		default:
			t.Error("unexpected path")
		}
	}))
	defer server.Close()
	old := services.HRPAuthBaseURL
	defer func() { services.HRPAuthBaseURL = old }()
	services.HRPAuthBaseURL = server.URL
	ctx := context.Background()
	b := broker{"owner"}
	profiles, err := Profiles(ctx, b, "owner")
	if err != nil || len(profiles) != 1 {
		t.Fatal(profiles, err)
	}
	native, err := Launch(ctx, b, "owner", id)
	if err != nil || native.Access != "native" {
		t.Fatal(err)
	}
	if _, err = Launch(ctx, b, "owner", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err == nil {
		t.Fatal("wrong profile")
	}
	if _, err = Launch(ctx, broker{"changed"}, "owner", id); err == nil {
		t.Fatal("owner changed")
	}
}
