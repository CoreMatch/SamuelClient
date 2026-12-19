package main

// bindings_test.go covers the Wails binding surface (ADR-0004): input
// validation, error mapping, and the success paths that do not require a
// real network, real accounts, or a GUI. HTTP-backed bindings are exercised
// against httptest servers; java detection is faked through the function
// variables in internal/services.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"HRPMLW/internal/database"
	"HRPMLW/internal/interop"
	"HRPMLW/internal/models"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/services"
	"HRPMLW/internal/session"
)

// TestMain initializes one temporary SQLite database for the whole test
// binary (database.Initialize is sync.Once-guarded).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "samuelclient-bindtest")
	if err != nil {
		os.Exit(1)
	}
	if err := database.Initialize(&database.Config{Path: filepath.Join(dir, "bindings.db")}); err != nil {
		os.Exit(1)
	}
	code := m.Run()
	_ = database.Close()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// newTestApp builds an App wired to real services but with no Wails context
// (emit becomes a no-op) — exactly what binding tests need.
func newTestApp() *App {
	return &App{
		authService:     services.NewAuthService(),
		bmclService:     services.NewBMCLAPIService(),
		launcherService: services.NewLauncherService(),
		javaRepo:        repository.NewJavaRepository(),
	}
}

func TestRetryInstallRetriesFailureAndStopsAfterSuccess(t *testing.T) {
	attempts := 0
	result := retryInstall(context.Background(), func() *models.ApiResponse {
		attempts++
		if attempts == 1 {
			return &models.ApiResponse{Success: false, Error: "temporary network failure"}
		}
		return &models.ApiResponse{Success: true}
	})

	if !result.Success || attempts != 2 {
		t.Fatalf("result = %+v after %d attempts, want success after 2", result, attempts)
	}
}

func TestRetryInstallCapsAttempts(t *testing.T) {
	attempts := 0
	result := retryInstall(context.Background(), func() *models.ApiResponse {
		attempts++
		return &models.ApiResponse{Success: false, Error: "download failed"}
	})

	if result.Success || attempts != installRetryAttempts {
		t.Fatalf("result = %+v after %d attempts, want failure after %d", result, attempts, installRetryAttempts)
	}
}

// swapDataDir points the launcher data directory at dir for one test.
func swapDataDir(t *testing.T, dir string) {
	t.Helper()
	old := database.DataDirFn
	database.DataDirFn = func() string { return dir }
	t.Cleanup(func() { database.DataDirFn = old })
}

func TestDownloadSettingsSelectCustomVersionEndpoint(t *testing.T) {
	t.Cleanup(func() { _ = repository.NewSettingRepository().Delete("launcher.download") })
	app := newTestApp()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mirror/mc/game/version_manifest_v2.json":
			io.WriteString(w, `{"versions":[{"id":"official-shape"}]}`)
		case "/mirror/mc/game/version_manifest.json":
			io.WriteString(w, `{"versions":[{"id":"bmcl-shape"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, tc := range []struct{ shape, version string }{
		{"official", "official-shape"},
		{"bmclapi", "bmcl-shape"},
	} {
		if res := app.SetDownloadSettings("custom", tc.shape, srv.URL+"/mirror/", 3); !res.Success {
			t.Fatal(res.Error)
		}
		cfg := newTestApp().GetDownloadSettings().Data.(services.DownloadSettings)
		if cfg.Source != "custom" || cfg.CustomShape != tc.shape || cfg.Concurrency != 3 || cfg.CustomURL != srv.URL+"/mirror" {
			t.Fatalf("persisted settings = %+v", cfg)
		}
		result := app.GetVersions()
		manifest, ok := result.Data.(services.BMCLVersionManifestResponse)
		if !result.Success || !ok || len(manifest.Versions) != 1 || manifest.Versions[0].ID != tc.version {
			t.Fatalf("source shape %q returned %+v", tc.shape, result)
		}
	}
	for _, invalid := range []struct {
		url         string
		concurrency int
	}{{"file:///tmp/mirror", 8}, {"https://mirror.example", 33}, {"https://mirror.example/?q=x", 8}} {
		if res := app.SetDownloadSettings("custom", "official", invalid.url, invalid.concurrency); res.Success {
			t.Fatalf("invalid settings accepted: %+v", invalid)
		}
	}
}

func TestCancelInstall(t *testing.T) {
	app := newTestApp()

	// Empty id is rejected.
	if res := app.CancelInstall(""); res.Success {
		t.Errorf("CancelInstall(\"\") must fail")
	}

	// Unknown id is an idempotent no-op.
	res := app.CancelInstall("not-running")
	if !res.Success {
		t.Fatalf("CancelInstall of an unknown id must succeed (idempotent), got %q", res.Error)
	}
	if cancelled, _ := res.Data.(map[string]interface{})["cancelled"].(bool); cancelled {
		t.Errorf("unknown id must report cancelled=false")
	}

	// A registered install is cancelled and its context done.
	ctx, entry, busy := app.beginInstall("1.99")
	if busy {
		t.Fatalf("first beginInstall must not report busy")
	}
	res = app.CancelInstall("1.99")
	if !res.Success {
		t.Fatalf("CancelInstall of a running id must succeed, got %q", res.Error)
	}
	if cancelled, _ := res.Data.(map[string]interface{})["cancelled"].(bool); !cancelled {
		t.Errorf("running id must report cancelled=true")
	}
	select {
	case <-ctx.Done():
		// expected
	default:
		t.Errorf("context must be done after CancelInstall")
	}
	_ = entry

	// Finishing the install removes it; a later cancel is again a no-op.
	app.finishInstall("1.99", entry)
	res = app.CancelInstall("1.99")
	if !res.Success {
		t.Fatalf("CancelInstall after finish must succeed, got %q", res.Error)
	}
	if cancelled, _ := res.Data.(map[string]interface{})["cancelled"].(bool); cancelled {
		t.Errorf("finished install must report cancelled=false")
	}
}

// clearLauncherSettings removes launcher.* rows so config tests start clean
// (the DB is shared across the test binary).
func clearLauncherSettings(t *testing.T) {
	t.Helper()
	repo := repository.NewSettingRepository()
	for _, key := range []string{
		"launcher.max_memory", "launcher.min_memory", "launcher.java_args",
		"launcher.game_width", "launcher.game_height", "launcher.game_dir",
		"launcher.authlib_jar", "launcher.game_dirs", "launcher.last_launch",
	} {
		_ = repo.Delete(key)
	}
}

// clearJavaTable empties java_installations for tests that assert list
// contents.
func clearJavaTable(t *testing.T) {
	t.Helper()
	all, err := repository.NewJavaRepository().GetAll()
	if err != nil {
		t.Fatalf("list java installations: %v", err)
	}
	for _, j := range all {
		_ = repository.NewJavaRepository().Delete(j.ID)
	}
}

// fakeJavaDetections swaps the java detection seams and restores them on
// cleanup.
func fakeJavaDetections(t *testing.T, systemPath, version string) {
	t.Helper()
	origVersion, origSystem := services.DetectJavaVersion, services.DetectSystemJava
	t.Cleanup(func() {
		services.DetectJavaVersion, services.DetectSystemJava = origVersion, origSystem
	})
	services.DetectJavaVersion = func(path string) (string, error) {
		if systemPath != "" && path == systemPath {
			return version, nil
		}
		return version, nil
	}
	services.DetectSystemJava = func() string { return systemPath }
}

func wantFailure(t *testing.T, got *models.ApiResponse, wantErr string) {
	t.Helper()
	if got.Success {
		t.Fatalf("expected failure, got success (data=%v)", got.Data)
	}
	if wantErr != "" && got.Error != wantErr {
		t.Errorf("Error = %q, want %q", got.Error, wantErr)
	}
	if got.Error == "" {
		t.Error("failed ApiResponse must carry a non-empty Error")
	}
}

// ==================== newClientToken ====================

func TestNewClientToken(t *testing.T) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

	first := newClientToken()
	if len(first) != 32 {
		t.Errorf("token length = %d, want 32", len(first))
	}
	for _, r := range first {
		if !strings.ContainsRune(charset, r) {
			t.Errorf("token contains %q outside the charset", r)
		}
	}

	// Two draws must differ (crypto/rand, not the old deterministic
	// placeholder).
	second := newClientToken()
	if first == second {
		t.Errorf("two consecutive tokens are identical: %q", first)
	}
}

// ==================== validation failures (all 19 bindings) ====================

func TestBindingValidationFailures(t *testing.T) {
	app := newTestApp()

	cases := []struct {
		name    string
		call    func() *models.ApiResponse
		wantErr string
	}{
		{"GetFabricVersions empty mc", func() *models.ApiResponse { return app.GetFabricVersions("") }, "mc version is required"},
		{"GetForgeVersions empty mc", func() *models.ApiResponse { return app.GetForgeVersions("") }, "mc version is required"},
		{"HRPAuthLogin empty username", func() *models.ApiResponse { return app.HRPAuthLogin("", "p", "") }, "username and password are required"},
		{"HRPAuthLogin empty password", func() *models.ApiResponse { return app.HRPAuthLogin("u", "", "") }, "username and password are required"},
		{"HRPAuthRefresh empty tokens", func() *models.ApiResponse { return app.HRPAuthRefresh("", "", "") }, "access token and client token are required"},
		{"HRPAuthValidate empty token", func() *models.ApiResponse { return app.HRPAuthValidate("", "") }, "access token is required"},
		{"DownloadVersion empty id", func() *models.ApiResponse { return app.DownloadVersion("", "") }, "version_id is required"},
		{"InstallFabricLoader empty mc", func() *models.ApiResponse { return app.InstallFabricLoader("", "0.15.0", "") }, "mc version is required"},
		{"InstallFabricLoader empty loader", func() *models.ApiResponse { return app.InstallFabricLoader("1.99", "", "") }, "loader version is required"},
		{"InstallForgeLoader empty mc", func() *models.ApiResponse { return app.InstallForgeLoader("", "47.2.0", "") }, "mc version is required"},
		{"InstallForgeLoader empty forge", func() *models.ApiResponse { return app.InstallForgeLoader("1.99", "", "") }, "forge version is required"},
		{"LaunchGame empty request", func() *models.ApiResponse { return app.LaunchGame(LaunchGameRequest{}) }, "version_id is required"},
		{"LaunchGame missing provider", func() *models.ApiResponse {
			return app.LaunchGame(LaunchGameRequest{VersionID: "1.99"})
		}, "请选择 Armorial 或 Microsoft 在线身份"},
		{"LaunchGame missing profile", func() *models.ApiResponse {
			return app.LaunchGame(LaunchGameRequest{VersionID: "1.99", Provider: "armorial", Owner: "owner"})
		}, "请选择 Minecraft 角色"},
		{"LaunchGame missing armorial owner", func() *models.ApiResponse {
			return app.LaunchGame(LaunchGameRequest{VersionID: "1.99", Provider: "armorial", ProfileID: "0123456789abcdef0123456789abcdef"})
		}, "请先登录 Armorial"},
		{"LaunchGame missing microsoft id", func() *models.ApiResponse {
			return app.LaunchGame(LaunchGameRequest{VersionID: "1.99", Provider: "microsoft", ProfileID: "0123456789abcdef0123456789abcdef"})
		}, "请先登录 Microsoft"},
		{"AddJavaInstallation empty path", func() *models.ApiResponse { return app.AddJavaInstallation("", "") }, "path is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantFailure(t, tc.call(), tc.wantErr)
		})
	}
}

// UpdateJavaInstallation on a missing id must fail with a not-found error.
func TestUpdateJavaInstallationMissingID(t *testing.T) {
	app := newTestApp()
	wantFailure(t, app.UpdateJavaInstallation(999999, "/x", "n"), "")
}

// Delete/SetDefault on a missing id must surface the repository not-found
// error instead of silently succeeding.
func TestDeleteJavaInstallationMissingID(t *testing.T) {
	app := newTestApp()
	wantFailure(t, app.DeleteJavaInstallation(999999), "")
}

func TestSetDefaultJavaInstallationMissingID(t *testing.T) {
	app := newTestApp()
	wantFailure(t, app.SetDefaultJavaInstallation(999999), "")
}

// Updating the path must re-detect the version through the seam.
func TestUpdateJavaInstallationRedetectsVersion(t *testing.T) {
	app := newTestApp()
	clearJavaTable(t)
	fakeJavaDetections(t, "", "17.0.9")

	added := app.AddJavaInstallation("/opt/jdk-old/bin/java", "Old JDK")
	if !added.Success {
		t.Fatalf("AddJavaInstallation failed: %s", added.Error)
	}
	id := int(added.Data.(*models.JavaInstallation).ID)
	t.Cleanup(func() { _ = app.javaRepo.Delete(int64(id)) })

	// The seam now reports a different version for the new path.
	fakeJavaDetections(t, "", "21.0.5")
	upd := app.UpdateJavaInstallation(id, "/opt/jdk-new/bin/java", "")
	if !upd.Success {
		t.Fatalf("UpdateJavaInstallation failed: %s", upd.Error)
	}
	updated := upd.Data.(*models.JavaInstallation)
	if updated.Path != "/opt/jdk-new/bin/java" {
		t.Errorf("Path = %q, want the new path", updated.Path)
	}
	if updated.Version != "21.0.5" {
		t.Errorf("Version = %q, want re-detected 21.0.5", updated.Version)
	}
	if updated.FriendlyName != "Old JDK" {
		t.Errorf("FriendlyName = %q, want unchanged Old JDK", updated.FriendlyName)
	}
}

// A failing version detection must surface as an error, for both add and update.
func TestJavaInstallationDetectionFailure(t *testing.T) {
	app := newTestApp()
	clearJavaTable(t)

	orig := services.DetectJavaVersion
	t.Cleanup(func() { services.DetectJavaVersion = orig })

	services.DetectJavaVersion = func(path string) (string, error) { return "17", nil }
	added := app.AddJavaInstallation("/opt/jdk-ok/bin/java", "OK JDK")
	if !added.Success {
		t.Fatalf("AddJavaInstallation failed: %s", added.Error)
	}
	id := int(added.Data.(*models.JavaInstallation).ID)
	t.Cleanup(func() { _ = app.javaRepo.Delete(int64(id)) })

	services.DetectJavaVersion = func(path string) (string, error) { return "", fmt.Errorf("exec exploded") }

	result := app.AddJavaInstallation("/opt/jdk-bad/bin/java", "Bad JDK")
	if result.Success || !strings.Contains(result.Error, "Failed to detect Java version") {
		t.Errorf("Add with failing detection: Success=%v Error=%q", result.Success, result.Error)
	}

	result = app.UpdateJavaInstallation(id, "/opt/jdk-other/bin/java", "")
	if result.Success || !strings.Contains(result.Error, "Failed to detect Java version") {
		t.Errorf("Update with failing detection: Success=%v Error=%q", result.Success, result.Error)
	}
}

// ==================== HTTP-backed bindings against httptest ====================

const hrpauthAuthResponse = `{
	"accessToken": "access-123",
	"clientToken": "client-456",
	"availableProfiles": [{"id": "p1", "name": "PlayerOne"}],
	"selectedProfile": {"id": "p1", "name": "PlayerOne"}
}`

// pointHRPAuthAt aims the built-in HRPAuth endpoint at a test server for the
// duration of one test and restores the production value afterwards.
func pointHRPAuthAt(t *testing.T, url string) {
	t.Helper()
	old := services.HRPAuthBaseURL
	services.HRPAuthBaseURL = url
	t.Cleanup(func() { services.HRPAuthBaseURL = old })
}

func TestHRPAuthLoginBindingSuccessGeneratesClientToken(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/authserver/authenticate" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		io.WriteString(w, hrpauthAuthResponse)
	}))
	defer srv.Close()
	pointHRPAuthAt(t, srv.URL)

	app := newTestApp()
	result := app.HRPAuthLogin("alice", "secret", "")
	if !result.Success {
		t.Fatalf("HRPAuthLogin failed: %s", result.Error)
	}

	// The binding must have generated a 32-char client token on its own.
	ct, _ := gotBody["clientToken"].(string)
	if len(ct) != 32 {
		t.Errorf("generated clientToken length = %d, want 32 (body=%v)", len(ct), gotBody)
	}

	resp, ok := result.Data.(services.AuthlibAuthResponse)
	if !ok {
		t.Fatalf("Data is %T, want AuthlibAuthResponse", result.Data)
	}
	if resp.AccessToken != "access-123" || resp.SelectedProfile.Name != "PlayerOne" {
		t.Errorf("unexpected login result: %+v", resp)
	}
}

func TestHRPAuthBindingsFailureMapping(t *testing.T) {
	// A closed server simulates an unreachable auth endpoint: the binding
	// must map the transport error into ApiResponse.Error, never panic.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	pointHRPAuthAt(t, srv.URL)

	app := newTestApp()
	wantFailure(t, app.HRPAuthLogin("u", "p", ""), "")
	wantFailure(t, app.HRPAuthRefresh("at", "ct", ""), "")
	wantFailure(t, app.HRPAuthValidate("at", ""), "")
}

func TestRefreshAndValidateBindingSuccess(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/authserver/refresh", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, hrpauthAuthResponse)
	})
	mux.HandleFunc("/authserver/validate", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"meta": {"serverName": "BindingTestAuth"}, "signaturePublickey": "pk", "skinDomains": []}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	pointHRPAuthAt(t, srv.URL)

	app := newTestApp()
	if result := app.HRPAuthRefresh("at", "ct", "p1"); !result.Success {
		t.Fatalf("HRPAuthRefresh failed: %s", result.Error)
	}
	if result := app.HRPAuthValidate("at", "ct"); !result.Success {
		t.Fatalf("HRPAuthValidate failed: %s", result.Error)
	}

	meta := app.authService.GetHRPAuthMeta()
	if !meta.Success {
		t.Fatalf("GetHRPAuthMeta failed: %s", meta.Error)
	}
	data, ok := meta.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("meta Data is %T, want map", meta.Data)
	}
	serverMeta, ok := data["meta"].(*services.AuthlibServerMeta)
	if !ok || serverMeta.Meta.ServerName != "BindingTestAuth" {
		t.Errorf("meta payload = %+v, want serverName BindingTestAuth", data["meta"])
	}
}

// bmclFixture serves the three read-only BMCLAPI endpoints used by bindings.
func bmclFixture(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/mc/game/version_manifest.json", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"latest": {"release": "1.99"}, "versions": [{"id": "1.99", "type": "release", "url": "u"}]}`)
	})
	mux.HandleFunc("/fabric-meta/v2/versions/loader/1.99", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"loader": {"version": "0.15.0"}}]`)
	})
	mux.HandleFunc("/forge/minecraft/1.99", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"version": "47.2.0"}]`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestVersionListBindingsSuccess(t *testing.T) {
	srv := bmclFixture(t)
	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(srv.URL)

	versions := app.GetVersions()
	if !versions.Success {
		t.Fatalf("GetVersions failed: %s", versions.Error)
	}
	manifest, ok := versions.Data.(services.BMCLVersionManifestResponse)
	if !ok || len(manifest.Versions) != 1 {
		t.Fatalf("unexpected versions data: %T %+v", versions.Data, versions.Data)
	}

	fabric := app.GetFabricVersions("1.99")
	if !fabric.Success {
		t.Fatalf("GetFabricVersions failed: %s", fabric.Error)
	}
	forge := app.GetForgeVersions("1.99")
	if !forge.Success {
		t.Fatalf("GetForgeVersions failed: %s", forge.Error)
	}
}

func TestVersionBindingFailureMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(url)

	for name, result := range map[string]*models.ApiResponse{
		"GetVersions":       app.GetVersions(),
		"GetFabricVersions": app.GetFabricVersions("1.99"),
		"GetForgeVersions":  app.GetForgeVersions("1.99"),
	} {
		if result.Success {
			t.Errorf("%s: expected failure against a closed server", name)
		}
		if result.Error == "" {
			t.Errorf("%s: failure must carry an error message", name)
		}
	}
}

// ==================== java installation bindings ====================

func TestJavaInstallationBindingsLifecycle(t *testing.T) {
	clearJavaTable(t)
	fakeJavaDetections(t, "", "17.0.9")
	app := newTestApp()

	// Add.
	added := app.AddJavaInstallation("/opt/jdk/bin/java", "Test JDK")
	if !added.Success {
		t.Fatalf("AddJavaInstallation failed: %s", added.Error)
	}
	created, ok := added.Data.(*models.JavaInstallation)
	if !ok || created.ID == 0 {
		t.Fatalf("AddJavaInstallation Data = %T, want *models.JavaInstallation with ID", added.Data)
	}
	if created.Version != "17.0.9" {
		t.Errorf("detected version = %q, want the faked 17.0.9", created.Version)
	}

	// List contains it.
	list := app.GetJavaInstallations()
	if !list.Success {
		t.Fatalf("GetJavaInstallations failed: %s", list.Error)
	}
	javas, ok := list.Data.([]models.JavaInstallation)
	if !ok || len(javas) != 1 {
		t.Fatalf("GetJavaInstallations Data = %T %+v, want one row", list.Data, list.Data)
	}

	// Update name.
	upd := app.UpdateJavaInstallation(int(created.ID), "", "Renamed JDK")
	if !upd.Success {
		t.Fatalf("UpdateJavaInstallation failed: %s", upd.Error)
	}
	if updated := upd.Data.(*models.JavaInstallation); updated.FriendlyName != "Renamed JDK" {
		t.Errorf("friendly name = %q, want Renamed JDK", updated.FriendlyName)
	}

	// Second installation + default switching.
	second := app.AddJavaInstallation("/opt/jdk2/bin/java", "Second JDK")
	if !second.Success {
		t.Fatalf("second AddJavaInstallation failed: %s", second.Error)
	}
	secondID := second.Data.(*models.JavaInstallation).ID

	if result := app.SetDefaultJavaInstallation(int(created.ID)); !result.Success {
		t.Fatalf("SetDefaultJavaInstallation failed: %s", result.Error)
	}
	def, err := app.javaRepo.GetDefault()
	if err != nil || def.ID != created.ID {
		t.Fatalf("default after first SetDefault = %+v / %v", def, err)
	}
	if result := app.SetDefaultJavaInstallation(int(secondID)); !result.Success {
		t.Fatalf("second SetDefaultJavaInstallation failed: %s", result.Error)
	}
	def, err = app.javaRepo.GetDefault()
	if err != nil || def.ID != secondID {
		t.Errorf("default must move to the second installation, got %+v / %v", def, err)
	}

	// Delete both.
	if result := app.DeleteJavaInstallation(int(created.ID)); !result.Success {
		t.Fatalf("DeleteJavaInstallation failed: %s", result.Error)
	}
	if result := app.DeleteJavaInstallation(int(secondID)); !result.Success {
		t.Fatalf("second DeleteJavaInstallation failed: %s", result.Error)
	}
	if _, err := app.javaRepo.GetByID(created.ID); err == nil {
		t.Error("deleted java installation still readable")
	}
}

func TestGetJavaInstallationsAutoDetectsSystemJava(t *testing.T) {
	clearJavaTable(t)
	fakeJavaDetections(t, "/fake/system/java", "21.0.1")
	app := newTestApp()

	result := app.GetJavaInstallations()
	if !result.Success {
		t.Fatalf("GetJavaInstallations failed: %s", result.Error)
	}
	javas := result.Data.([]models.JavaInstallation)
	if len(javas) != 1 {
		t.Fatalf("auto-detection created %d rows, want 1", len(javas))
	}
	if javas[0].Path != "/fake/system/java" || !javas[0].IsDefault || javas[0].Version != "21.0.1" {
		t.Errorf("auto-detected row = %+v", javas[0])
	}

	clearJavaTable(t)
}

func TestGetJavaInstallationsEmptyWithoutSystemJava(t *testing.T) {
	clearJavaTable(t)
	fakeJavaDetections(t, "", "")
	app := newTestApp()

	result := app.GetJavaInstallations()
	if !result.Success {
		t.Fatalf("GetJavaInstallations failed: %s", result.Error)
	}
	javas := result.Data.([]models.JavaInstallation)
	if len(javas) != 0 {
		t.Errorf("expected empty list when no system java exists, got %+v", javas)
	}
}

// ==================== launcher config bindings ====================

func TestGetLauncherConfigBindingDefaults(t *testing.T) {
	clearLauncherSettings(t)

	javaHome := t.TempDir()
	bin := filepath.Join(javaHome, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	javaPath := filepath.Join(bin, "java")
	if err := os.WriteFile(javaPath, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatalf("write fake java: %v", err)
	}
	t.Setenv("JAVA_HOME", javaHome)
	t.Setenv("HOME", t.TempDir())

	app := newTestApp()
	result := app.GetLauncherConfig()
	if !result.Success {
		t.Fatalf("GetLauncherConfig failed: %s", result.Error)
	}
	cfg, ok := result.Data.(models.LauncherConfig)
	if !ok {
		t.Fatalf("Data is %T, want models.LauncherConfig", result.Data)
	}
	if cfg.MaxMemory != 4096 || cfg.MinMemory != 1024 || cfg.GameWidth != 854 || cfg.GameHeight != 480 {
		t.Errorf("defaults wrong: %+v", cfg)
	}
	if cfg.JavaPath != javaPath {
		t.Errorf("JavaPath = %q, want %q", cfg.JavaPath, javaPath)
	}
}

func TestUpdateLauncherConfigBinding(t *testing.T) {
	clearLauncherSettings(t)
	app := newTestApp()

	valid := app.UpdateLauncherConfig(models.LauncherConfig{
		MaxMemory: 2048, MinMemory: 512, JavaArgs: "-Xss1M", GameWidth: 1280, GameHeight: 720,
	})
	if !valid.Success {
		t.Fatalf("valid UpdateLauncherConfig failed: %s", valid.Error)
	}
	merged, ok := valid.Data.(models.LauncherConfig)
	if !ok || merged.MaxMemory != 2048 || merged.GameWidth != 1280 {
		t.Errorf("merged config = %+v, want the saved values", merged)
	}

	// Invalid values must surface the service validation error.
	invalid := app.UpdateLauncherConfig(models.LauncherConfig{MaxMemory: 1024, MinMemory: 2048})
	wantFailure(t, invalid, "min memory cannot exceed max memory")

	clearLauncherSettings(t)
}

// ==================== installed versions binding ====================

func TestGetInstalledVersionsBinding(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	swapDataDir(t, home)

	versionsDir := filepath.Join(home, ".minecraft", "versions")
	// Complete version: json + jar.
	full := filepath.Join(versionsDir, "1.99")
	if err := os.MkdirAll(full, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(full, "1.99.json"), []byte(`{"type": "release"}`), 0644); err != nil {
		t.Fatalf("write json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(full, "1.99.jar"), []byte("jar"), 0644); err != nil {
		t.Fatalf("write jar: %v", err)
	}
	// Partial version: json only.
	partial := filepath.Join(versionsDir, "0.5-partial")
	if err := os.MkdirAll(partial, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(partial, "0.5-partial.json"), []byte(`{"type": "snapshot"}`), 0644); err != nil {
		t.Fatalf("write json: %v", err)
	}

	app := newTestApp()
	result := app.GetInstalledVersions()
	if !result.Success {
		t.Fatalf("GetInstalledVersions failed: %s", result.Error)
	}
	data, ok := result.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("Data is %T, want map", result.Data)
	}
	versions, ok := data["versions"].([]InstalledVersion)
	if !ok || len(versions) != 2 {
		t.Fatalf("versions = %+v, want both directories", data["versions"])
	}

	byID := map[string]InstalledVersion{}
	for _, v := range versions {
		byID[v.ID] = v
	}
	fullGot, ok := byID["1.99"]
	if !ok || !fullGot.HasJSON || !fullGot.HasJAR || fullGot.Type != "release" {
		t.Errorf("full version = %+v, want has_json+has_jar release", fullGot)
	}
	partialGot, ok := byID["0.5-partial"]
	if !ok || !partialGot.HasJSON || partialGot.HasJAR || partialGot.Type != "snapshot" {
		t.Errorf("partial version = %+v, want has_json only snapshot", partialGot)
	}
}

func TestScanInstalledVersionsKeepsRepairableModpackWithoutVersions(t *testing.T) {
	dir := t.TempDir()
	const id = "fabric-loader-0.16.0-1.20.1"
	marker := `{"name":"Example pack","version_id":"` + id + `","managed":true}`
	if err := os.WriteFile(filepath.Join(dir, ".samuel-modpack.json"), []byte(marker), 0644); err != nil {
		t.Fatal(err)
	}
	versions := scanInstalledVersions(dir)
	if len(versions) != 1 || versions[0].ID != id || versions[0].ModpackName != "Example pack" ||
		!versions[0].Repairable || versions[0].HasJSON || versions[0].HasJAR {
		t.Fatalf("expected the missing profile to remain selectable for repair, got %+v", versions)
	}
}

func TestGetInstalledVersionsEmptyWhenNoDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	app := newTestApp()
	result := app.GetInstalledVersions()
	if !result.Success {
		t.Fatalf("GetInstalledVersions failed on missing dir: %s", result.Error)
	}
	data := result.Data.(map[string]interface{})
	versions := data["versions"].([]InstalledVersion)
	if len(versions) != 0 {
		t.Errorf("versions = %+v, want empty", versions)
	}
}

// ==================== download binding (full flow, hermetic) ====================

func TestDownloadVersionBindingSuccess(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/mc/game/version_manifest.json", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"versions": [{"id": "1.99", "type": "release", "url": "https://piston-meta.mojang.com/v1/packages/abc/1.99.json"}]}`)
	})
	mux.HandleFunc("/v1/packages/abc/1.99.json", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{
			"id": "1.99",
			"mainClass": "net.minecraft.client.main.Main",
			"downloads": {"client": {"sha1": "c1", "size": 9, "url": "https://piston-data.mojang.com/v1/objects/c1/client.jar"}},
			"libraries": []
		}`)
	})
	mux.HandleFunc("/v1/objects/c1/client.jar", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "jar-bytes")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(srv.URL)
	gameDir := t.TempDir()

	result := app.DownloadVersion("1.99", gameDir)
	if !result.Success {
		t.Fatalf("DownloadVersion failed: %s", result.Error)
	}

	versionDir := filepath.Join(gameDir, "versions", "1.99")
	if _, err := os.Stat(filepath.Join(versionDir, "1.99.json")); err != nil {
		t.Errorf("version JSON missing: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(versionDir, "1.99.jar")); err != nil || string(got) != "jar-bytes" {
		t.Errorf("version jar missing or wrong (err=%v got=%q)", err, got)
	}
}

func TestDownloadVersionBindingFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer srv.Close()

	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(srv.URL)

	wantFailure(t, app.DownloadVersion("1.99", t.TempDir()), "")
}

// ==================== launch binding ====================

// LaunchGame's success path spawns a real detached game process and is
// deliberately not exercised here (see TESTING-TODO.md); validation and the
// pre-flight HRPAuth metadata fetch are the in-scope parts.

func TestLaunchGameValidationOnly(t *testing.T) {
	app := newTestApp()

	// Covered by the table-driven validation test above; here we additionally
	// assert the exact ApiResponse shape of a failure: Success=false, Error
	// set, Data nil.
	result := app.LaunchGame(LaunchGameRequest{})
	if result.Success || result.Error == "" || result.Data != nil {
		t.Errorf("failure shape = %+v, want Success=false/Error set/Data nil", result)
	}
}

// ==================== loader install bindings (hermetic) ====================

// TestInstallFabricLoaderBindingSuccess drives the binding layer against a
// fake Fabric meta server: the profile JSON is persisted under the
// binding-constructed version id on top of an installed parent version.
func TestInstallFabricLoaderBindingSuccess(t *testing.T) {
	var srvURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/fabric-meta/v2/versions/loader/1.99/0.15.0/profile/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{
			"id": "fabric-loader-0.15.0-1.99",
			"inheritsFrom": "1.99",
			"mainClass": "net.fabricmc.loader.impl.launch.knot.KnotClient",
			"libraries": [
				{
					"name": "net.fabricmc:fabric-loader:0.15.0",
					"downloads": {"artifact": {"path": "net/fabricmc/fabric-loader/0.15.0/fabric-loader-0.15.0.jar", "url": "%s/maven/fabric-loader.jar", "size": 10}}
				}
			]
		}`, srvURL)
	})
	mux.HandleFunc("/maven/fabric-loader.jar", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "fabric-lib")
	})
	srv := httptest.NewServer(mux)
	srvURL = srv.URL
	defer srv.Close()

	gameDir := t.TempDir()
	parentDir := filepath.Join(gameDir, "versions", "1.99")
	if err := os.MkdirAll(parentDir, 0755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "1.99.json"), []byte(`{"id": "1.99", "type": "release"}`), 0644); err != nil {
		t.Fatalf("write parent json: %v", err)
	}

	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(srv.URL)

	result := app.InstallFabricLoader("1.99", "0.15.0", gameDir)
	if !result.Success {
		t.Fatalf("InstallFabricLoader failed: %s", result.Error)
	}
	data, ok := result.Data.(map[string]interface{})
	if !ok || data["version_id"] != "fabric-loader-0.15.0-1.99" {
		t.Fatalf("data = %+v, want version_id fabric-loader-0.15.0-1.99", result.Data)
	}

	profilePath := filepath.Join(gameDir, "versions", "fabric-loader-0.15.0-1.99", "fabric-loader-0.15.0-1.99.json")
	if _, err := os.Stat(profilePath); err != nil {
		t.Errorf("profile json missing after install: %v", err)
	}
}

// TestInstallForgeLoaderBindingSuccess wires the binding's java path
// resolution (JAVA_HOME seam) to a fake installer script standing in for
// `java -jar installer --installClient`, then asserts the generated version
// directory and the transient installer jar cleanup.
func TestInstallForgeLoaderBindingSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skipf("fake installer is a shell script; GOOS=%s", runtime.GOOS)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/maven/net/minecraftforge/forge/1.99-47.2.0/forge-1.99-47.2.0-installer.jar" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "installer-bytes")
	}))
	defer srv.Close()

	// JAVA_HOME seam: bin/java is the fake installer script (arguments are
	// ignored, mirroring the service-level fake).
	javaHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(javaHome, "bin"), 0755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	script := "#!/bin/sh\n" +
		"mkdir -p \"versions/1.99-forge-47.2.0\"\n" +
		"printf '{\"id\": \"1.99-forge-47.2.0\", \"inheritsFrom\": \"1.99\"}' > \"versions/1.99-forge-47.2.0/1.99-forge-47.2.0.json\"\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(javaHome, "bin", "java"), []byte(script), 0755); err != nil {
		t.Fatalf("write fake java: %v", err)
	}
	t.Setenv("JAVA_HOME", javaHome)

	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(srv.URL)
	gameDir := t.TempDir()

	result := app.InstallForgeLoader("1.99", "47.2.0", gameDir)
	if !result.Success {
		t.Fatalf("InstallForgeLoader failed: %s", result.Error)
	}
	if _, err := os.Stat(filepath.Join(gameDir, "versions", "1.99-forge-47.2.0", "1.99-forge-47.2.0.json")); err != nil {
		t.Errorf("generated version json missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gameDir, "forge-installer-47.2.0.jar")); !os.IsNotExist(err) {
		t.Errorf("installer jar must be removed after the install, stat err = %v", err)
	}
}

// Loader versions have no client jar of their own; GetInstalledVersions must
// count the parent's jar as theirs via inheritsFrom so the UI treats them as
// launchable.
func TestGetInstalledVersionsLoaderInheritsParentJar(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	swapDataDir(t, home)

	versionsDir := filepath.Join(home, ".minecraft", "versions")
	parent := filepath.Join(versionsDir, "1.99")
	loader := filepath.Join(versionsDir, "fabric-loader-0.15.0-1.99")
	for _, d := range []string{parent, loader} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(parent, "1.99.json"), []byte(`{"type": "release"}`), 0644); err != nil {
		t.Fatalf("write parent json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parent, "1.99.jar"), []byte("jar"), 0644); err != nil {
		t.Fatalf("write parent jar: %v", err)
	}
	if err := os.WriteFile(filepath.Join(loader, "fabric-loader-0.15.0-1.99.json"), []byte(`{"type": "release", "inheritsFrom": "1.99"}`), 0644); err != nil {
		t.Fatalf("write loader json: %v", err)
	}

	app := newTestApp()
	result := app.GetInstalledVersions()
	if !result.Success {
		t.Fatalf("GetInstalledVersions failed: %s", result.Error)
	}
	versions := result.Data.(map[string]interface{})["versions"].([]InstalledVersion)

	byID := map[string]InstalledVersion{}
	for _, v := range versions {
		byID[v.ID] = v
	}
	loaderGot, ok := byID["fabric-loader-0.15.0-1.99"]
	if !ok || !loaderGot.HasJSON || !loaderGot.HasJAR || loaderGot.InheritsFrom != "1.99" {
		t.Errorf("loader version = %+v (present=%v), want parent jar and inherits_from 1.99", loaderGot, ok)
	}
}

// ==================== match handoff preflight ====================

// The join target is validated and reachability-checked before any game
// process is spawned (INTEROP-SPEC §6); both failure paths are hermetic.
func TestLaunchGameJoinTargetPreflight(t *testing.T) {
	app := newTestApp()
	app.desktop = session.New(t.TempDir())

	base := LaunchGameRequest{
		VersionID: "1.99",
		Provider:  "armorial",
		Owner:     "owner",
		ProfileID: "0123456789abcdef0123456789abcdef",
	}

	// Invalid host grammar (argument-injection attempt) is rejected.
	bad := base
	bad.JoinServer = "a --server evil"
	bad.JoinPort = 25565
	result := app.LaunchGame(bad)
	if result.Success || !strings.Contains(result.Error, "invalid join target") {
		t.Errorf("bad host: Success=%v Error=%q", result.Success, result.Error)
	}

	// Unreachable target degrades readably instead of launching.
	unreachable := base
	unreachable.JoinServer = "127.0.0.1"
	unreachable.JoinPort = 1
	result = app.LaunchGame(unreachable)
	if result.Success || !strings.Contains(result.Error, "not reachable") {
		t.Errorf("unreachable target: Success=%v Error=%q", result.Success, result.Error)
	}
}

// TestLaunchGameDiagnosticsBinding is the binding surface of slice F
// (spec 0012 §8): a launch that dies in the check phase is still attributed to
// its instance, reports no exit code, and its clipboard summary is built only
// from the sanitized fields.
func TestLaunchGameDiagnosticsBinding(t *testing.T) {
	app := newTestApp()
	gameDir := t.TempDir()

	result := app.LaunchGame(LaunchGameRequest{
		VersionID:     "1.99-never-installed",
		Provider:      "microsoft",
		MicrosoftID:   "ms-never",
		ProfileID:     "0123456789abcdef0123456789abcdef",
		GameDir:       gameDir,
		JavaPath:      filepath.Join(gameDir, "bin", "java"),
		LoaderType:    "fabric",
		LoaderVersion: "0.14.21",
	})
	if result.Success {
		t.Fatalf("LaunchGame succeeded for an instance with no profile: %+v", result)
	}

	records, ok := app.GetLaunchDiagnostics().Data.([]services.LaunchDiagnostics)
	if !ok || len(records) == 0 {
		t.Fatalf("GetLaunchDiagnostics = %+v, want a non-empty diary", app.GetLaunchDiagnostics().Data)
	}
	rec := records[0]
	if rec.Version != "1.99-never-installed" {
		t.Errorf("version = %q, want the requested instance", rec.Version)
	}
	if want := filepath.Base(gameDir); rec.Instance != want {
		t.Errorf("instance = %q, want the game dir base %q", rec.Instance, want)
	}
	if rec.Stage != services.LaunchStagePreparing {
		t.Errorf("stage = %q, want %q", rec.Stage, services.LaunchStagePreparing)
	}
	if rec.ExitCode != nil || rec.ExitKind != services.ExitKindNone {
		t.Errorf("a launch that never started reports %+v, want no exit code", rec)
	}
	if strings.TrimSpace(rec.Reason) == "" {
		t.Error("check-phase failure carries no readable reason")
	}
	if rec.Loader != "fabric 0.14.21" {
		t.Errorf("loader = %q, want fabric 0.14.21", rec.Loader)
	}

	summary := app.CopyLaunchSummary(rec.LaunchID)
	if !summary.Success {
		t.Fatalf("CopyLaunchSummary: %s", summary.Error)
	}
	text := summary.Data.(string)
	for _, want := range []string{"launch_id: " + rec.LaunchID, "stage: preparing", "exit: not started", "loader: fabric 0.14.21"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary missing %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"binding-token-9d1c", "binding-client-4a7f", gameDir} {
		if strings.Contains(text, forbidden) {
			t.Errorf("summary contains %q, which is not safe to copy:\n%s", forbidden, text)
		}
	}

	// An unknown id fails readably instead of inventing a summary.
	missing := app.CopyLaunchSummary("ffffffffffffffff")
	if missing.Success {
		t.Error("CopyLaunchSummary accepted an unknown launch id")
	}
}

// ==================== match handoff bindings ====================

func handoffFixture() *interop.HandoffPayload {
	return &interop.HandoffPayload{
		Version:   interop.ProtocolVersion,
		HandoffID: "9b2f0c1e-3a7d-4e5f-8b21-6c9d0e1f2a3b",
		ExpiresAt: "2099-01-01T00:00:00Z",
		Match: interop.MatchInfo{
			MatchID:    "m-1",
			Mode:       "bedwars",
			JoinTarget: interop.JoinTarget{Host: "bw.match.local", Port: 25565},
		},
	}
}

func TestPendingHandoffLifecycle(t *testing.T) {
	app := newTestApp()

	// Initially idle.
	idle := app.GetPendingHandoff()
	if !idle.Success || idle.Data.(map[string]interface{})["status"] != "idle" {
		t.Fatalf("idle state = %+v", idle.Data)
	}

	// Accept fills the single slot.
	payload := handoffFixture()
	if err := app.acceptHandoff(payload); err != nil {
		t.Fatalf("acceptHandoff: %v", err)
	}
	data := app.GetPendingHandoff().Data.(map[string]interface{})
	if data["status"] != "pending" || data["handoff"] != payload {
		t.Fatalf("pending state = %+v", data)
	}

	// A second handoff while one is pending is busy.
	if err := app.acceptHandoff(handoffFixture()); !errors.Is(err, interop.ErrSlotBusy) {
		t.Errorf("second accept = %v, want ErrSlotBusy", err)
	}

	// Dismiss clears the slot for the next handoff.
	if result := app.DismissHandoff(); !result.Success {
		t.Fatalf("DismissHandoff: %+v", result)
	}
	if err := app.acceptHandoff(handoffFixture()); err != nil {
		t.Errorf("accept after dismiss = %v, want nil", err)
	}
	_ = app.DismissHandoff()
}

func TestGetInteropStatusWithoutListener(t *testing.T) {
	app := newTestApp()
	result := app.GetInteropStatus()
	if !result.Success {
		t.Fatalf("GetInteropStatus: %+v", result)
	}
	data := result.Data.(map[string]interface{})
	if data["running"] != false || data["port"] != 0 ||
		data["protocol_version"] != interop.ProtocolVersion {
		t.Errorf("status = %+v", data)
	}
}

// ==================== game directory bindings ====================

func TestGameDirBindings(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	app := newTestApp()

	dir := t.TempDir()
	result := app.SetGameDir(dir)
	if !result.Success {
		t.Fatalf("SetGameDir failed: %s", result.Error)
	}
	status, ok := result.Data.(services.GameDirStatus)
	if !ok || status.Path != dir || status.Source != "custom" || !status.Exists {
		t.Fatalf("SetGameDir status = %+v, want custom %q exists", result.Data, dir)
	}

	result = app.GetGameDirStatus()
	if !result.Success {
		t.Fatalf("GetGameDirStatus failed: %s", result.Error)
	}
	if status, ok := result.Data.(services.GameDirStatus); !ok || status.Path != dir || status.Source != "custom" {
		t.Fatalf("GetGameDirStatus = %+v, want custom %q", result.Data, dir)
	}

	// The custom directory participates in installed version discovery.
	vdir := filepath.Join(dir, "versions", "1.99")
	if err := os.MkdirAll(vdir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vdir, "1.99.json"), []byte(`{"type": "release"}`), 0644); err != nil {
		t.Fatalf("write json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vdir, "1.99.jar"), []byte("jar"), 0644); err != nil {
		t.Fatalf("write jar: %v", err)
	}
	result = app.GetInstalledVersions()
	if !result.Success {
		t.Fatalf("GetInstalledVersions failed: %s", result.Error)
	}
	versions := result.Data.(map[string]interface{})["versions"].([]InstalledVersion)
	if len(versions) != 1 || versions[0].ID != "1.99" || versions[0].GameDir != dir {
		t.Fatalf("versions = %+v, want the override dir's 1.99", versions)
	}

	// Empty clears the override: back to auto-detection.
	result = app.SetGameDir("")
	if !result.Success {
		t.Fatalf("SetGameDir(\"\") failed: %s", result.Error)
	}
	if status, ok := result.Data.(services.GameDirStatus); !ok || status.Source != "auto" {
		t.Fatalf("after clear status = %+v, want auto", result.Data)
	}
}

func TestGetInstalledVersionsKeepsCopiesFromMultipleFolders(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	app := newTestApp()
	first, second := t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second, filepath.Join(t.TempDir(), "not-created")} {
		if res := app.AddGameDir(dir); !res.Success {
			t.Fatal(res.Error)
		}
	}
	const id = "1.99"
	for _, dir := range []string{first, second} {
		versionDir := filepath.Join(dir, "versions", id)
		if err := os.MkdirAll(versionDir, 0755); err != nil {
			t.Fatal(err)
		}
		for ext, data := range map[string]string{".json": `{}`, ".jar": "jar"} {
			if err := os.WriteFile(filepath.Join(versionDir, id+ext), []byte(data), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if res := app.SetGameDir(second); !res.Success {
		t.Fatal(res.Error)
	}
	result := app.GetInstalledVersions()
	versions := result.Data.(map[string]interface{})["versions"].([]InstalledVersion)
	if !result.Success || len(versions) != 2 || versions[0].GameDir != second || versions[1].GameDir != first {
		t.Fatalf("expected both copies, with the install default first: %+v", result)
	}
	if res := app.RemoveGameDir(first); !res.Success {
		t.Fatal(res.Error)
	}
	versions = app.GetInstalledVersions().Data.(map[string]interface{})["versions"].([]InstalledVersion)
	if len(versions) != 1 || versions[0].GameDir != second {
		t.Fatalf("expected only the registered copy: %+v", versions)
	}
	if _, err := os.Stat(filepath.Join(first, "versions", id, id+".jar")); err != nil {
		t.Fatalf("removing a folder must not delete its files: %v", err)
	}
}

func TestSetGameDirBindingRejectsRelativePath(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	app := newTestApp()
	if result := app.SetGameDir("relative/path"); result.Success {
		t.Error("relative path must be rejected")
	}
}

func TestScanGameDirsBinding(t *testing.T) {
	// The real disk walk is replaced through the services seam so the test
	// never touches the developer's home directory.
	old := services.ScanGameDirs
	services.ScanGameDirs = func() []services.GameDirCandidate {
		return []services.GameDirCandidate{{Path: "/fake/.minecraft", VersionCount: 2}}
	}
	t.Cleanup(func() { services.ScanGameDirs = old })

	app := newTestApp()
	result := app.ScanGameDirs()
	if !result.Success {
		t.Fatalf("ScanGameDirs failed: %s", result.Error)
	}
	dirs, ok := result.Data.(map[string]interface{})["dirs"].([]services.GameDirCandidate)
	if !ok || len(dirs) != 1 || dirs[0].Path != "/fake/.minecraft" || dirs[0].VersionCount != 2 {
		t.Fatalf("dirs = %+v, want the fake candidate", result.Data)
	}
}

// A1: rows from two roots stay addressable on their own, and the row-scoped
// "open folder" binding only ever opens the clicked, registered root.
func TestA1BindingsAddressRowsPerGameRoot(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	old := database.DataDirFn
	database.DataDirFn = func() string { return t.TempDir() }
	t.Cleanup(func() { database.DataDirFn = old })

	app := newTestApp()
	first, second := t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second} {
		versionDir := filepath.Join(dir, "versions", "1.99")
		if err := os.MkdirAll(versionDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(versionDir, "1.99.json"), []byte(`{}`), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if res := app.AddGameDir(first); !res.Success {
		t.Fatalf("AddGameDir(folder-a): %s", res.Error)
	}
	if res := app.AddGameDir(second); !res.Success {
		t.Fatalf("AddGameDir(folder-b): %s", res.Error)
	}

	rows := installedRows(t, app)
	if len(rows) != 2 || rows[0].GameDir == rows[1].GameDir {
		t.Fatalf("rows = %+v, want one row per folder with distinct game dirs", rows)
	}

	var opened []string
	oldOpen := services.OpenFileManager
	services.OpenFileManager = func(dir string) error {
		opened = append(opened, dir)
		return nil
	}
	t.Cleanup(func() { services.OpenFileManager = oldOpen })

	if res := app.OpenGameDir(second); !res.Success {
		t.Fatalf("OpenGameDir(clicked row) failed: %s", res.Error)
	}
	if len(opened) != 1 || opened[0] != second {
		t.Fatalf("opened = %v, want exactly the clicked root %s", opened, second)
	}
	wantFailure(t, app.OpenGameDir("/etc"), "")
	wantFailure(t, app.OpenGameDir("folder-a"), "")
}

// A3: only a launch that reports a started process reorders the library, and
// the recorded time survives a restart of the app.
func TestA3BindingsRecordOnlyStartedLaunches(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	app := newTestApp()

	// A failed launch (no pid) leaves the library ordering untouched.
	if res := app.LaunchGame(LaunchGameRequest{VersionID: "1.20.5"}); res.Success {
		t.Fatal("launch without an account must fail")
	}
	times := lastLaunchTimes(t, app)
	if len(times) != 0 {
		t.Fatalf("times after a failed launch = %+v, want no entries", times)
	}

	// A launch that only resolves the game folder without starting still counts
	// nothing until the backend reports a pid.
	app.markLaunchSuccess("1.20.5", "/root/a", &models.ApiResponse{Success: true,
		Data: map[string]interface{}{"pid": 0}})
	if got := lastLaunchTimes(t, app); len(got) != 0 {
		t.Fatalf("times for pid=0 = %+v, want no entries", got)
	}

	app.markLaunchSuccess("1.20.5", "/root/a", &models.ApiResponse{Success: true,
		Data: map[string]interface{}{"pid": 4217}})
	app.markLaunchSuccess("1.20.5", "/root/b", &models.ApiResponse{Success: true,
		Data: map[string]interface{}{"pid": 4218}})

	times = lastLaunchTimes(t, app)
	if len(times) != 2 {
		t.Fatalf("times = %+v, want one entry per launched row", times)
	}
	for _, dir := range []string{"/root/a", "/root/b"} {
		if got := times[services.InstanceRowKey("1.20.5", dir)]; got == 0 {
			t.Fatalf("row %s not recorded: %+v", dir, times)
		}
	}
	// A freshly constructed app (process restart) reads the same persisted map.
	restarted := newTestApp()
	if got := lastLaunchTimes(t, restarted); len(got) != len(times) {
		t.Fatalf("restarted times = %+v, want the persisted %d rows", got, len(times))
	}
}

// installedRows unwraps a GetInstalledVersions payload.
func installedRows(t *testing.T, app *App) []InstalledVersion {
	t.Helper()
	result := app.GetInstalledVersions()
	if !result.Success {
		t.Fatalf("GetInstalledVersions failed: %s", result.Error)
	}
	rows, ok := result.Data.(map[string]interface{})["versions"].([]InstalledVersion)
	if !ok {
		t.Fatalf("GetInstalledVersions data = %#v, want []InstalledVersion", result.Data)
	}
	return rows
}

// lastLaunchTimes unwraps the GetLastLaunchTimes payload.
func lastLaunchTimes(t *testing.T, app *App) map[string]int64 {
	t.Helper()
	res := app.GetLastLaunchTimes()
	if !res.Success {
		t.Fatalf("GetLastLaunchTimes failed: %s", res.Error)
	}
	times, ok := res.Data.(map[string]interface{})["times"].(map[string]int64)
	if !ok {
		t.Fatalf("GetLastLaunchTimes data = %#v, want map[string]int64", res.Data)
	}
	return times
}

// Legacy service fixture only. Never expose a password binding.
func (a *App) HRPAuthLogin(username, password, clientToken string) *models.ApiResponse {
	if username == "" || password == "" {
		return &models.ApiResponse{Success: false, Error: "username and password are required"}
	}
	if clientToken == "" {
		clientToken = newClientToken()
	}
	return a.authService.AuthenticateWithHRPAuth(username, password, clientToken)
}

// HRPAuthRefresh refreshes an access token, optionally binding it to a
// specific profile.
func (a *App) HRPAuthRefresh(accessToken, clientToken, selectedProfileID string) *models.ApiResponse {
	if accessToken == "" || clientToken == "" {
		return &models.ApiResponse{Success: false, Error: "access token and client token are required"}
	}
	return a.authService.RefreshHRPAuthTokenWithProfile(accessToken, clientToken, selectedProfileID)
}

// HRPAuthValidate checks whether a stored access token is still valid.
func (a *App) HRPAuthValidate(accessToken, clientToken string) *models.ApiResponse {
	if accessToken == "" {
		return &models.ApiResponse{Success: false, Error: "access token is required"}
	}
	return a.authService.ValidateHRPAuthToken(accessToken, clientToken)
}

func TestMicrosoftRotationStaysInGo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/authserver/validate", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	mux.HandleFunc("/authserver/refresh", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, hrpauthAuthResponse) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	pointHRPAuthAt(t, srv.URL)
	app := newTestApp()
	app.tokenStore = services.NewFileTokenStore(filepath.Join(t.TempDir(), "tokens.json"))
	pair := services.TokenPair{Profile: "p1", Username: "Steve", AccessToken: "old", ClientToken: "client", MSARefreshToken: "long"}
	if err := app.tokenStore.Set("ms", pair); err != nil {
		t.Fatal(err)
	}
	if !app.RestoreMicrosoft("ms", "p1") || app.RestoreMicrosoft("ms", "p2") {
		t.Fatal("Microsoft profile binding")
	}
	stored, err := app.tokenStore.Get("ms")
	if err != nil || stored.MSARefreshToken != "long" || stored.AccessToken != "access-123" || stored.ClientToken != "client-456" {
		t.Fatal("incomplete rotation")
	}
	var req LaunchGameRequest
	if err = json.Unmarshal([]byte(`{"access_token":"secret","client_token":"client","auth_type":"offline"}`), &req); err != nil || req.Provider != "" {
		t.Fatal("launch must ignore WebView tokens and legacy auth types")
	}
	if _, err = app.textureGrant("arbitrary"); err == nil {
		t.Fatal("accepted bearer input")
	}
}
