package main

// smoke_test.go is the end-to-end smoke test requested in TESTING-TODO #1:
// it drives the three user-visible steps — login → version install → launch —
// through the real Wails binding methods against in-process fake servers.
// No real network, real accounts, or GUI are involved: the HRPAuth server
// and the BMCLAPI mirror are httptest servers, and the "game" is a shell
// script standing in for java.

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"HRPMLW/internal/services"
)

const smokeVersionID = "1.99-smoke"

// Synthetic session material. Spec 0012 §8 requires these to reach the game and
// to be absent from the launch log and the clipboard summary, so the test needs
// one name for each value rather than scattered literals.
const (
	smokeAccess = "smoke-access-token-4f9a1c"
	smokeClient = "smoke-client-token-8b2d"
)

// smokeAssetHash is the 32-hex-char object hash served by fakeBMCLAPI;
// assets land under assets/objects/<first two chars>/<hash>.
const smokeAssetHash = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"

// fakeHRPAuth serves the two endpoints the HRPAuth login flow touches:
// GET / (metadata, also prefetched before launch) and POST
// /authserver/authenticate.
func fakeHRPAuth(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/":
			io.WriteString(w, `{"meta": {"serverName": "SmokeAuth"}, "signaturePublickey": "k", "skinDomains": []}`)
		case "/authserver/authenticate":
			io.WriteString(w, `{
				"accessToken": "smoke-access",
				"clientToken": "smoke-client",
				"availableProfiles": [{"id": "p-smoke", "name": "SmokePlayer"}],
				"selectedProfile": {"id": "p-smoke", "name": "SmokePlayer"}
			}`)
		case "/authserver/validate":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakeBMCLAPI serves everything InstallVersion needs for smokeVersionID:
// version manifest, version JSON, client jar, one library, the asset index
// and one asset object. No natives library, so the smoke test stays
// OS-independent.
func fakeBMCLAPI(t *testing.T) *httptest.Server {
	t.Helper()

	versionJSON := fmt.Sprintf(`{
		"id": %q,
		"mainClass": "net.minecraft.client.main.Main",
		"assetIndex": {"id": "smoke", "url": "https://piston-meta.mojang.com/v1/assets/smoke.json", "sha1": "x", "size": 1},
		"assets": "smoke",
		"downloads": {
			"client": {"sha1": "c1", "size": 9, "url": "https://piston-data.mojang.com/v1/objects/c1/client.jar"}
		},
		"libraries": [
			{
				"name": "com.example:lib:1.0",
				"downloads": {"artifact": {"path": "com/example/lib/1.0/lib-1.0.jar", "url": "https://libraries.minecraft.net/com/example/lib/1.0/lib-1.0.jar", "sha1": "l1", "size": 3}}
			}
		],
		"type": "release"
	}`, smokeVersionID)

	manifest := fmt.Sprintf(`{
		"latest": {"release": %q},
		"versions": [{"id": %q, "type": "release", "url": "https://piston-meta.mojang.com/v1/packages/smoke/%s.json"}]
	}`, smokeVersionID, smokeVersionID, smokeVersionID)

	mux := http.NewServeMux()
	mux.HandleFunc("/mc/game/version_manifest.json", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, manifest)
	})
	mux.HandleFunc("/v1/packages/smoke/"+smokeVersionID+".json", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, versionJSON)
	})
	mux.HandleFunc("/v1/objects/c1/client.jar", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "jar-bytes")
	})
	mux.HandleFunc("/maven/com/example/lib/1.0/lib-1.0.jar", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "lib")
	})
	mux.HandleFunc("/v1/assets/smoke.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"objects": {"minecraft/sounds/smoke.ogg": {"hash": %q, "size": 5}}}`, smokeAssetHash)
	})
	mux.HandleFunc("/assets/cd/"+smokeAssetHash, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "asset")
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// fakeJava writes a shell script that stands in for the java binary: it records
// the argv it was handed, prints one stdout and one stderr line, then exits.
// The argv dump is how the smoke test proves the game really receives its
// credentials while nothing sensitive reaches the launch log (spec 0012 §8).
// The same credential gate runs natively on Windows through the compiled
// fixture in internal/services/testdata/fakejava.
func fakeJava(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("fake java is a shell script; GOOS=%s", runtime.GOOS)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + dir + "/argv.bin'\n" +
		"echo 'smoke-boot-line'\necho 'smoke-stderr-line' >&2\nexit 0\n"
	path := filepath.Join(dir, "java")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("write fake java: %v", err)
	}
	return path
}

// TestSmokeLoginInstallLaunch drives the full user flow through the binding
// surface: AuthlibLogin → DownloadVersion → LaunchGame.
func TestSmokeLoginInstallLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skipf("smoke test uses a shell-script java; GOOS=%s", runtime.GOOS)
	}

	authSrv := fakeHRPAuth(t)
	bmclSrv := fakeBMCLAPI(t)
	pointHRPAuthAt(t, authSrv.URL)
	// The bundled authlib-injector jar is extracted under $HOME/.hrpml;
	// keep that out of the real home directory.
	t.Setenv("HOME", t.TempDir())

	app := newTestApp()
	app.bmclService = services.NewBMCLAPIServiceWithBaseURL(bmclSrv.URL)
	app.tokenStore = services.NewFileTokenStore(filepath.Join(t.TempDir(), "tokens.json"))
	smokeProfile := "0123456789abcdef0123456789abcdef"
	if err := app.tokenStore.Set("ms-smoke", services.TokenPair{
		Profile: smokeProfile, Username: "SmokePlayer",
		AccessToken: smokeAccess, ClientToken: smokeClient, MSARefreshToken: "msa-smoke",
	}); err != nil {
		t.Fatalf("store Microsoft session: %v", err)
	}

	// 1. Login against the fake HRPAuth endpoint.
	login := app.HRPAuthLogin("smoke-user", "smoke-password", "")
	if !login.Success {
		t.Fatalf("HRPAuthLogin failed: %s", login.Error)
	}

	// 2. Install the version into a scratch game directory.
	gameDir := t.TempDir()
	install := app.DownloadVersion(smokeVersionID, gameDir)
	if !install.Success {
		t.Fatalf("DownloadVersion failed: %s", install.Error)
	}
	versionDir := filepath.Join(gameDir, "versions", smokeVersionID)
	for _, p := range []string{
		filepath.Join(versionDir, smokeVersionID+".json"),
		filepath.Join(versionDir, smokeVersionID+".jar"),
		filepath.Join(gameDir, "libraries", "com", "example", "lib", "1.0", "lib-1.0.jar"),
		filepath.Join(gameDir, "assets", "objects", "cd", smokeAssetHash),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("installed artifact missing %q: %v", p, err)
		}
	}

	// 3. Launch with the fake java through the explicit Microsoft provider.
	javaPath := fakeJava(t)
	launch := app.LaunchGame(LaunchGameRequest{
		VersionID:     smokeVersionID,
		VersionType:   "release",
		Provider:      "microsoft",
		MicrosoftID:   "ms-smoke",
		ProfileID:     smokeProfile,
		GameDir:       gameDir,
		JavaPath:      javaPath,
		LoaderType:    "fabric",
		LoaderVersion: "0.14.21",
	})
	if !launch.Success {
		t.Fatalf("LaunchGame failed: %s", launch.Error)
	}
	data, ok := launch.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("LaunchGame Data is %T, want map", launch.Data)
	}
	pid, _ := data["pid"].(int)
	if pid <= 0 {
		t.Errorf("pid = %v, want a positive process id", data["pid"])
	}
	logPath, _ := data["log_path"].(string)
	if logPath == "" {
		t.Fatal("log_path missing from LaunchGame payload")
	}
	// Slice F (spec 0012 §8): the response identifies the attempt, and it is the
	// only way the frontend correlates the later exit event. The raw argv is no
	// longer part of the payload because it carries the access token.
	launchID, _ := data["launch_id"].(string)
	if launchID == "" {
		t.Fatal("launch_id missing from LaunchGame payload")
	}
	if _, leaked := data["args"]; leaked {
		t.Errorf("LaunchGame payload exposes the launch argv: %#v", data["args"])
	}

	// 4. The detached fake-java process must run to completion; its output is
	//    streamed into the log file (the same path the launcher:log events
	//    mirror). Poll because the process runs asynchronously.
	deadline := time.Now().Add(10 * time.Second)
	var content string
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(logPath); err == nil {
			content = string(b)
			if strings.Contains(content, "smoke-boot-line") &&
				strings.Contains(content, "smoke-stderr-line") &&
				strings.Contains(content, "# Process exited") {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(content, "smoke-boot-line") || !strings.Contains(content, "smoke-stderr-line") {
		t.Errorf("game output missing from launch log:\n%s", content)
	}
	if !strings.Contains(content, "# Process exited") {
		t.Errorf("fake game process did not exit cleanly:\n%s", content)
	}
	// NO-LOG-CREDENTIALS (spec 0012 §8): the on-disk log must not contain the
	// session credentials, because the recorded command line used to carry them.
	for _, forbidden := range []string{smokeAccess, smokeClient, "--accessToken", "--userType"} {
		if strings.Contains(content, forbidden) {
			t.Errorf("launch log leaked %q:\n%s", forbidden, content)
		}
	}
	// The log is still diagnostic: it names the attempt and the instance.
	for _, want := range []string{"# launch_id: " + launchID, "# version: " + smokeVersionID, "# game_dir: " + gameDir} {
		if !strings.Contains(content, want) {
			t.Errorf("launch log missing %q:\n%s", want, content)
		}
	}
	// The game itself received every credential-bearing argument: read them
	// from the argv the fake java dumped, never from the log.
	argvRaw, err := os.ReadFile(filepath.Join(filepath.Dir(javaPath), "argv.bin"))
	if err != nil {
		t.Fatalf("read fake java argv dump: %v", err)
	}
	argv := string(argvRaw)
	if !strings.Contains(argv, "--username") || !strings.Contains(argv, "SmokePlayer") ||
		!strings.Contains(argv, "--accessToken") || !strings.Contains(argv, smokeAccess) {
		t.Errorf("fake java did not receive the launch arguments:\n%s", argv)
	}
	// The hrpauth launch must inject the bundled authlib-injector agent
	// (ADR-0009) pointed at the built-in HRPAuth endpoint.
	if !strings.Contains(argv, "-javaagent:") || !strings.Contains(argv, "authlib-injector.jar="+authSrv.URL) {
		t.Errorf("fake java did not receive the bundled authlib-injector agent:\n%s", argv)
	}

	// 5. The diagnostic summary for this launch id must describe the instance,
	// report the real exit code, and be safe to copy (spec 0012 §8).
	var diag services.LaunchDiagnostics
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if rec, ok := launchDiagnostic(app, launchID); ok && rec.Stage == services.LaunchStageExited {
			diag = rec
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if diag.LaunchID != launchID {
		t.Fatalf("no exited diagnostic for launch %s: %+v", launchID, diag)
	}
	if diag.Version != smokeVersionID {
		t.Errorf("diagnostic version = %q, want %q", diag.Version, smokeVersionID)
	}
	if want := filepath.Base(gameDir); diag.Instance != want {
		t.Errorf("diagnostic instance = %q, want the game dir base %q", diag.Instance, want)
	}
	if diag.ExitCode == nil || *diag.ExitCode != 0 {
		t.Errorf("diagnostic exit = %+v, want code 0", diag)
	}
	if diag.OS != runtime.GOOS {
		t.Errorf("diagnostic os = %q, want %q", diag.OS, runtime.GOOS)
	}
	summary := app.CopyLaunchSummary(launchID)
	if !summary.Success {
		t.Fatalf("CopyLaunchSummary: %s", summary.Error)
	}
	text, _ := summary.Data.(string)
	for _, want := range []string{"launch_id: " + launchID, "stage: exited", "exit: code 0", "version: " + smokeVersionID} {
		if !strings.Contains(text, want) {
			t.Errorf("summary missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "loader: fabric 0.14.21") {
		t.Errorf("summary lacks the loader field:\n%s", text)
	}
	for _, forbidden := range []string{smokeAccess, smokeClient, gameDir, "--accessToken"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("summary is unsafe to copy, it contains %q:\n%s", forbidden, text)
		}
	}
}

// launchDiagnostic reads one sanitized launch summary back through the binding
// surface.
func launchDiagnostic(app *App, launchID string) (services.LaunchDiagnostics, bool) {
	resp := app.GetLaunchDiagnostics()
	if !resp.Success {
		return services.LaunchDiagnostics{}, false
	}
	records, ok := resp.Data.([]services.LaunchDiagnostics)
	if !ok {
		return services.LaunchDiagnostics{}, false
	}
	for _, rec := range records {
		if rec.LaunchID == launchID {
			return rec, true
		}
	}
	return services.LaunchDiagnostics{}, false
}
