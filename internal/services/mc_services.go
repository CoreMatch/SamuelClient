package services

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	ipc "github.com/CoreMatch/SamuelClient/desktopipc"

	"HRPMLW/internal/devoverrides"
	"HRPMLW/internal/models"
	"HRPMLW/internal/repository"
)

// ErrInstallCancelled is the sentinel wrapped by the install/download path when
// the caller's context is cancelled (App.CancelInstall, PENDING-DECISIONS #10).
// Bindings compare against it to report a clean "cancelled" outcome instead of
// a generic failure.
var ErrInstallCancelled = errors.New("install cancelled")

// cancelled maps a context cancellation onto ErrInstallCancelled so every
// install-path failure caused by a cancelled context is recognizable.
func cancelled(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %v", ErrInstallCancelled, cause)
	}
	return cause
}

// ==================== Authlib Injector Service ====================

// AuthService handles Minecraft authentication
type AuthService struct {
	client *http.Client
}

// HRPAuthBaseURL is the built-in HRPAuth endpoint (the HA ecosystem's
// Minecraft-facing Yggdrasil API, HRPAuth-Yggdrasil-API). It is fixed at
// deployment time; the UI exposes no way to edit or switch auth servers.
// Declared as a var so tests can point it at an httptest server.
//
// The HA ecosystem's authoritative API host is ha.mcnb.dev; the Yggdrasil
// routes are relayed by the HRPAuth core under the /yggdrasil-api prefix, so
// the base URL carries that prefix. Pointing at the core root instead would
// 404 on /authserver/* (the core serves those routes only under the relay
// prefix).
var HRPAuthBaseURL = devoverrides.URL(ipc.Channel, "SC_HRPAUTH_BASE_URL", "https://ha.mcnb.dev/yggdrasil-api")

// IsHRPAuthAccount reports whether an account type is the HRPAuth flavor.
// The legacy "authlib-injector" value (pre-migration stored accounts) is
// accepted so un-migrated data keeps working. "microsoft" accounts (ADR-0007)
// also end on an HA Yggdrasil session, so they launch through the same
// authlib-injector path.
func IsHRPAuthAccount(authType string) bool {
	switch strings.ToLower(authType) {
	case "hrpauth", "authlib-injector", "microsoft":
		return true
	default:
		return false
	}
}

// NewAuthService creates a new AuthService
func NewAuthService() *AuthService {
	return &AuthService{
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// AuthlibServerMeta represents authlib-injector server metadata.
//
// Per the authlib-injector wiki (API Metadata Retrieval, GET /), the response
// nests serverName / implementationName / implementationVersion / links inside
// a `meta` object, while signaturePublickey and skinDomains live at the top
// level. The `meta` object itself is free-form; only the keys below are
// recognised.
type AuthlibServerMeta struct {
	Meta struct {
		ServerName            string `json:"serverName"`
		ImplementationName    string `json:"implementationName"`
		ImplementationVersion string `json:"implementationVersion"`
		Links                 struct {
			Homepage string `json:"homepage"`
			Register string `json:"register"`
		} `json:"links"`
		// Feature flags live in `meta` and use dotted keys, e.g.
		// "feature.non_email_login". We expose the most relevant one and
		// leave the rest as a passthrough map.
		Features map[string]bool `json:"-"`
	} `json:"meta"`
	SignaturePublickey string   `json:"signaturePublickey"`
	SkinDomains        []string `json:"skinDomains"`
}

// AuthlibAuthRequest represents authentication request to authlib-injector
//
// Per the wiki, the request body MUST include `agent: {name, version}` and
// `requestUser` (set to true so the launcher can update the stored user ID /
// properties per the launcher technical spec).
type AuthlibAuthRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	ClientToken string `json:"clientToken,omitempty"`
	RequestUser bool   `json:"requestUser"`
	Agent       struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
	} `json:"agent"`
}

// AuthlibAuthResponse represents authentication response from authlib-injector
type AuthlibAuthResponse struct {
	AccessToken       string           `json:"accessToken"`
	ClientToken       string           `json:"clientToken"`
	AvailableProfiles []AuthlibProfile `json:"availableProfiles"`
	SelectedProfile   AuthlibProfile   `json:"selectedProfile"`
	User              *AuthlibUser     `json:"user,omitempty"`
}

// AuthlibProfile represents a Minecraft profile (player character).
//
// Per the wiki, `properties` (and per-property `signature`) is included only in
// specific cases (e.g. refresh responses, profile lookups), so it is optional.
type AuthlibProfile struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Properties []AuthlibProperty `json:"properties,omitempty"`
}

// AuthlibProperty is a single name/value (and optional signature) entry of a
// profile or user `properties` array.
type AuthlibProperty struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Signature string `json:"signature,omitempty"`
}

type AuthlibUser struct {
	ID         string            `json:"id"`
	Properties []AuthlibProperty `json:"properties"`
}

// getMetaWithRedirects performs a GET to metaURL, following the authlib
// API Location Indication (ALI) protocol:
//
//  1. If the response carries an X-Authlib-Injector-API-Location header, the
//     value (absolute or relative) becomes the new API URL.
//  2. Otherwise, the response body itself is the metadata and metaURL is the
//     resolved API URL.
//
// The returned raw JSON is the metadata body the caller should pass to
// -Dauthlibinjector.yggdrasil.prefetched (Base64-encoded) at launch time.
func (a *AuthService) getMetaWithRedirects(metaURL string) (*AuthlibServerMeta, []byte, string, error) {
	resp, err := a.client.Get(metaURL)
	if err != nil {
		return nil, nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	if ali := resp.Header.Get("X-Authlib-Injector-API-Location"); ali != "" {
		newURL, err := resolveALI(metaURL, ali)
		if err != nil {
			return nil, nil, "", err
		}
		// Re-fetch from the resolved URL so the caller gets the real
		// metadata body, not the homepage.
		if newURL != metaURL {
			return a.getMetaWithRedirects(newURL)
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, "", err
	}

	// The HA core root and the Yggdrasil-API meta endpoint nest the
	// authlib-injector metadata under a "yggdrasil" key; unwrap it so the
	// launcher (and -Dauthlibinjector.yggdrasil.prefetched) sees the flat
	// metadata document the injector expects. Flat bodies pass through.
	body = unwrapYggdrasilMeta(body)

	var meta AuthlibServerMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, nil, "", err
	}
	return &meta, body, metaURL, nil
}

// unwrapYggdrasilMeta detects the nested metadata shape served by the HA
// ecosystem (metadata nested under a top-level "yggdrasil" key) and returns
// the flat authlib-injector metadata document. Input that is already flat —
// or that does not parse as a JSON object — is returned unchanged.
func unwrapYggdrasilMeta(body []byte) []byte {
	var probe struct {
		SignaturePublickey string          `json:"signaturePublickey"`
		Yggdrasil          json.RawMessage `json:"yggdrasil"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return body
	}
	if probe.SignaturePublickey != "" {
		return body // already the flat metadata document
	}
	nested := bytes.TrimSpace(probe.Yggdrasil)
	if len(nested) > 0 && nested[0] == '{' {
		return nested
	}
	return body
}

// resolveALI converts an X-Authlib-Injector-API-Location header value into an
// absolute URL, relative to the request URL.
func resolveALI(requestURL, ali string) (string, error) {
	ali = strings.TrimSpace(ali)
	if ali == "" {
		return requestURL, nil
	}
	if strings.HasPrefix(ali, "http://") || strings.HasPrefix(ali, "https://") {
		return ali, nil
	}
	base, err := url.Parse(requestURL)
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(ali)
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

// GetHRPAuthMeta fetches the HRPAuth authlib-injector metadata document.
//
// Returns the decoded struct, the raw JSON body (so the launcher can pass it
// to -Dauthlibinjector.yggdrasil.prefetched) and the resolved API URL.
func (a *AuthService) GetHRPAuthMeta() *models.ApiResponse {
	// No forced trailing slash: the relayed Yggdrasil meta endpoint answers on
	// the prefix path itself (…/yggdrasil-api), and a trailing slash would 404.
	metaURL := strings.TrimSuffix(HRPAuthBaseURL, "/")

	meta, rawBody, resolvedURL, err := a.getMetaWithRedirects(metaURL)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{
		Success: true,
		Data: map[string]interface{}{
			"meta":         meta,
			"raw":          string(rawBody),
			"resolved_url": resolvedURL,
		},
	}
}

// AuthenticateWithHRPAuth authenticates against HRPAuth.
//
// Per the wiki, the request MUST include `agent: {name:"Minecraft", version:1}`
// and `requestUser: true` so the launcher receives the user object.
func (a *AuthService) AuthenticateWithHRPAuth(username, password, clientToken string) *models.ApiResponse {
	url := strings.TrimSuffix(HRPAuthBaseURL, "/") + "/authserver/authenticate"

	reqBody := AuthlibAuthRequest{
		Username:    username,
		Password:    password,
		ClientToken: clientToken,
		RequestUser: true,
	}
	reqBody.Agent.Name = "Minecraft"
	reqBody.Agent.Version = 1

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	req, err := http.NewRequest("POST", url, strings.NewReader(string(jsonData)))
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := a.client.Do(req)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var errResp map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&errResp)
		if errMsg, ok := errResp["errorMessage"].(string); ok {
			return &models.ApiResponse{Success: false, Error: errMsg}
		}
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var authResp AuthlibAuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&authResp); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: authResp}
}

// RefreshHRPAuthTokenWithProfile refreshes a HRPAuth access token.
//
// Per the wiki, the refresh request:
//   - sets `requestUser: true` so the launcher receives the user object
//   - may include `selectedProfile` to perform a profile-selection refresh
//     (required when the user has multiple profiles and login returned no
//     selectedProfile)
//
// If selectedProfileID is non-empty it is sent as `selectedProfile.id` so
// the server binds the new token to that profile; pass "" to omit it.
func (a *AuthService) RefreshHRPAuthTokenWithProfile(accessToken, clientToken, selectedProfileID string) *models.ApiResponse {
	url := strings.TrimSuffix(HRPAuthBaseURL, "/") + "/authserver/refresh"

	reqBody := map[string]interface{}{
		"accessToken": accessToken,
		"clientToken": clientToken,
		"requestUser": true,
	}
	if selectedProfileID != "" {
		reqBody["selectedProfile"] = map[string]string{"id": selectedProfileID}
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	req, err := http.NewRequest("POST", url, strings.NewReader(string(jsonData)))
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := a.client.Do(req)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var errResp map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&errResp)
		if errMsg, ok := errResp["errorMessage"].(string); ok {
			return &models.ApiResponse{Success: false, Error: errMsg}
		}
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var authResp AuthlibAuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&authResp); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: authResp}
}

// ValidateHRPAuthToken calls POST /authserver/validate on HRPAuth to check
// whether a stored accessToken (and optional clientToken) is still valid.
// The wiki requires a 204 No Content response on success; any other status
// means the token is invalid. This is a prerequisite of the launcher's token
// validity-check flow described in the launcher technical spec.
func (a *AuthService) ValidateHRPAuthToken(accessToken, clientToken string) *models.ApiResponse {
	url := strings.TrimSuffix(HRPAuthBaseURL, "/") + "/authserver/validate"

	reqBody := map[string]string{
		"accessToken": accessToken,
	}
	if clientToken != "" {
		reqBody["clientToken"] = clientToken
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	req, err := http.NewRequest("POST", url, strings.NewReader(string(jsonData)))
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := a.client.Do(req)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNoContent:
		return &models.ApiResponse{Success: true}
	case http.StatusForbidden:
		return &models.ApiResponse{Success: false, Error: "Invalid token"}
	default:
		var errResp map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&errResp)
		if errMsg, ok := errResp["errorMessage"].(string); ok && errMsg != "" {
			return &models.ApiResponse{Success: false, Error: errMsg}
		}
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
}

// ==================== BMCLAPI Service ====================

// BMCLAPIService handles BMCLAPI downloads
type BMCLAPIService struct {
	client        *http.Client
	baseURL       string
	officialShape bool
	assetWorkers  int
}

// userAgentTransport gives mirror requests a descriptive User-Agent. Some
// CDNs in the BMCLAPI redirect chain answer Go's default client UA with 403
// (observed live on mirrors.ustc.edu.cn), which broke library downloads.
type userAgentTransport struct {
	base http.RoundTripper
}

func (t userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.UserAgent() == "" {
		req = req.Clone(req.Context())
		req.Header.Set("User-Agent", "SamuelClient/1.0 (Minecraft launcher)")
	}
	return t.base.RoundTrip(req)
}

// NewBMCLAPIService creates a new BMCLAPIService
func NewBMCLAPIService() *BMCLAPIService {
	return &BMCLAPIService{
		client: &http.Client{
			Timeout:   60 * time.Second,
			Transport: userAgentTransport{base: http.DefaultTransport},
		},
		baseURL:      defaultBMCLURL,
		assetWorkers: assetDownloadWorkers,
	}
}

// NewBMCLAPIServiceWithBaseURL creates a BMCLAPIService against a custom
// mirror base URL. It exists so tests can point the client at an httptest
// server (no network access), and so a future mirror configuration
// (LauncherConfig.BMCLAPIMirrors) can reuse it.
func NewBMCLAPIServiceWithBaseURL(baseURL string) *BMCLAPIService {
	svc := NewBMCLAPIService()
	svc.baseURL = baseURL
	return svc
}

// BMCLVersionManifestResponse represents the version manifest response from BMCLAPI
type BMCLVersionManifestResponse struct {
	Latest   map[string]string `json:"latest"`
	Versions []BMCLVersion     `json:"versions"`
}

type BMCLVersion struct {
	ID              string `json:"id"`
	Type            string `json:"type"`
	URL             string `json:"url"`
	Time            string `json:"time"`
	ReleaseTime     string `json:"releaseTime"`
	Sha1            string `json:"sha1"`
	ComplianceLevel int    `json:"complianceLevel"`
}

// BMCLVersionJSON represents version.json
type BMCLVersionJSON struct {
	ID                     string                  `json:"id"`
	InheritsFrom           string                  `json:"inheritsFrom,omitempty"`
	AssetIndex             BMCLAssetIndex          `json:"assetIndex"`
	Assets                 string                  `json:"assets"`
	ComplianceLevel        int                     `json:"complianceLevel"`
	Downloads              map[string]BMCLDownload `json:"downloads"`
	JavaVersion            BMCLJavaVersion         `json:"javaVersion"`
	Libraries              []BMCLLibrary           `json:"libraries"`
	MainClass              string                  `json:"mainClass"`
	MinecraftArguments     string                  `json:"minecraftArguments,omitempty"`
	Arguments              BMCLArguments           `json:"arguments"`
	MinimumLauncherVersion int                     `json:"minimumLauncherVersion"`
	ReleaseTime            string                  `json:"releaseTime"`
	Time                   string                  `json:"time"`
	Type                   string                  `json:"type"`
}

type BMCLAssetIndex struct {
	ID   string `json:"id"`
	URL  string `json:"url"`
	SHA1 string `json:"sha1"`
	Size int64  `json:"size"`
}

type BMCLDownload struct {
	SHA1 string `json:"sha1"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

type BMCLJavaVersion struct {
	MajorVersion int    `json:"majorVersion,omitempty"`
	Component    string `json:"component"`
	SHA1         string `json:"sha1"`
	Size         int64  `json:"size"`
	URL          string `json:"url"`
}

type BMCLLibrary struct {
	Name      string               `json:"name"`
	Downloads BMCLLibraryDownloads `json:"downloads"`
	Rules     []BMCLRule           `json:"rules,omitempty"`
	// URL is set by Fabric meta profiles: a maven repository base URL at the
	// library level (no downloads object). fillMavenURLs resolves it.
	URL string `json:"url,omitempty"`
}

type BMCLLibraryDownloads struct {
	Artifact    BMCLArtifact            `json:"artifact"`
	Classifiers map[string]BMCLArtifact `json:"classifiers,omitempty"`
}

type BMCLArtifact struct {
	Path string `json:"path"`
	URL  string `json:"url"`
	SHA1 string `json:"sha1"`
	Size int64  `json:"size"`
}

type BMCLArguments struct {
	Game []interface{} `json:"game"`
	JVM  []interface{} `json:"jvm"`
}

type BMCLRule struct {
	Action string  `json:"action"`
	OS     *BMCLOS `json:"os,omitempty"`
}

type BMCLOS struct {
	Name string `json:"name"`
}

// getCtx issues a GET bound to ctx so an install cancelled via
// App.CancelInstall aborts the in-flight request (PENDING-DECISIONS #10).
func (b *BMCLAPIService) getCtx(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return b.client.Do(req)
}

// GetVersionList returns all available Minecraft versions
// BMCLAPI endpoint: /mc/game/version_manifest.json
func (b *BMCLAPIService) GetVersionList(ctx context.Context) *models.ApiResponse {
	url := b.versionListURL()

	resp, err := b.getCtx(ctx, url)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var manifest BMCLVersionManifestResponse
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: manifest}
}

// GetVersionManifest returns version JSON for a specific version
func (b *BMCLAPIService) GetVersionManifest(ctx context.Context, versionURL string) *models.ApiResponse {
	downloadURL := b.rewriteGameURL(versionURL)

	resp, err := b.getCtx(ctx, downloadURL)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var versionJSON BMCLVersionJSON
	if err := json.NewDecoder(resp.Body).Decode(&versionJSON); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: versionJSON}
}

// GetVersionJAR returns download URL for version JAR from version JSON downloads
func (b *BMCLAPIService) GetVersionJAR(versionJSON *BMCLVersionJSON) *models.ApiResponse {
	if versionJSON.Downloads == nil {
		return &models.ApiResponse{Success: false, Error: "No downloads found in version JSON"}
	}

	clientDownload, ok := versionJSON.Downloads["client"]
	if !ok {
		return &models.ApiResponse{Success: false, Error: "No client download found"}
	}

	url := b.rewriteGameURL(clientDownload.URL)

	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"url":  url,
		"sha1": clientDownload.SHA1,
		"size": clientDownload.Size,
	}}
}

// DownloadFile downloads a file with progress callback. The request is bound
// to ctx so a cancelled install aborts the transfer mid-stream
// (PENDING-DECISIONS #10); a cancelled download reports ErrInstallCancelled.
//
// The bytes land in an exclusive staging file beside destPath and only reach the
// final name through an atomic rename once the length is right and the context
// is still live, so a cancelled or truncated transfer leaves whatever was there
// before untouched instead of replacing it with a truncated file (§7 E2.2).
func (b *BMCLAPIService) DownloadFile(ctx context.Context, url, destPath string, expectedSize int64, progressCallback func(downloaded, total int64)) *models.ApiResponse {
	return b.downloadToFile(ctx, url, destPath, fileVerify{size: expectedSize}, progressCallback)
}

// DownloadLibraries downloads all required libraries.
// BMCLAPI: https://libraries.minecraft.net/ -> https://bmclapi2.bangbang93.com/maven
//
// A library is only treated as already installed when the file on disk is a
// regular file of the recorded length, so a leftover from a crash can no longer
// be skipped forever. Every failure is reported, not just the last one.
func (b *BMCLAPIService) DownloadLibraries(ctx context.Context, libraries []BMCLLibrary, libsDir string, progressCallback func(name string, downloaded, total int64)) *models.ApiResponse {
	return b.downloadLibraries(ctx, libraries, libsDir, false, progressCallback)
}

// DownloadLibrariesVerified is the explicit-completion variant of
// DownloadLibraries: on top of the length check it compares the recorded SHA-1
// for every library the manifest pins one, which is what lets a repair replace a
// corrupted dependency instead of skipping it because the name exists.
func (b *BMCLAPIService) DownloadLibrariesVerified(ctx context.Context, libraries []BMCLLibrary, libsDir string, progressCallback func(name string, downloaded, total int64)) *models.ApiResponse {
	return b.downloadLibraries(ctx, libraries, libsDir, true, progressCallback)
}

func (b *BMCLAPIService) downloadLibraries(ctx context.Context, libraries []BMCLLibrary, libsDir string, verifyHashes bool, progressCallback func(name string, downloaded, total int64)) *models.ApiResponse {
	// Progress is cumulative across the whole stage: total is the byte sum of
	// every applicable library and downloaded grows as each one completes, so
	// the bar advances 0->100 instead of reporting (size, size) == 100% for
	// every single file. Already-present libraries are reported too: a stage
	// that ends on cache hits must still reach its byte total.
	var total int64
	for _, lib := range libraries {
		if shouldDownloadLibrary(lib) && len(strings.Split(lib.Name, ":")) == 3 && lib.Downloads.Artifact.URL != "" {
			total += lib.Downloads.Artifact.Size
		}
	}

	var downloaded int64
	var failures []string
	for _, lib := range libraries {
		// A cancelled install stops the loop before the next file.
		if ctx.Err() != nil {
			return &models.ApiResponse{Success: false, Error: cancelled(ctx, ctx.Err()).Error()}
		}
		if !shouldDownloadLibrary(lib) {
			continue // the recipe says this artifact does not apply here
		}

		artifact := lib.Downloads.Artifact
		if artifact.URL == "" {
			// Classifier-only recipes such as jinput-platform ship no base
			// JAR; DownloadNatives handles their platform archive separately.
			continue
		}

		parts := strings.Split(lib.Name, ":")
		if len(parts) != 3 {
			continue // not a maven coordinate, so there is no path to write to
		}
		group := strings.ReplaceAll(parts[0], ".", "/")
		artifactPath := filepath.Join(libsDir, group, parts[1], parts[2], parts[1]+"-"+parts[2]+".jar")

		verify := fileVerify{size: artifact.Size, sha1: artifact.SHA1}
		if artifactOnDisk(artifactPath, verify, verifyHashes) {
			// A library that was never measured is credited but flagged: the
			// download centre must not claim a file was verified when the
			// recipe carried nothing to verify it with.
			action := ArtifactCached
			if !verify.hasLength() && !verify.hasHash() {
				action = ArtifactUnverifiable
			}
			recordArtifact(ctx, ArtifactReceipt{Path: artifactPath, Name: lib.Name, Size: artifact.Size, Hash: artifact.SHA1, Action: action})
			downloaded += artifact.Size
			if progressCallback != nil {
				progressCallback(lib.Name, downloaded, total)
			}
			continue // already satisfied on disk
		}
		// Anything still on disk at this point failed the check above, so the
		// download that follows replaces bytes rather than filling a hole.
		_, statErr := os.Stat(artifactPath)
		replacing := statErr == nil

		url := b.rewriteGameURL(artifact.URL)
		if url == "" {
			failures = append(failures, fmt.Sprintf("%s: the recipe has no download url", lib.Name))
			continue
		}

		result := b.DownloadFileVerified(ctx, url, artifactPath, artifact, nil)
		if !result.Success {
			// A cancellation must not be swallowed by the continue-on-error
			// library semantics: abort immediately.
			if ctx.Err() != nil {
				return &models.ApiResponse{Success: false, Error: cancelled(ctx, ctx.Err()).Error()}
			}
			failures = append(failures, fmt.Sprintf("failed to download %s: %s", lib.Name, result.Error))
			continue // try the remaining libraries instead of failing the stage
		}
		if replacing {
			recordArtifact(ctx, ArtifactReceipt{Path: artifactPath, Name: lib.Name, Size: artifact.Size, Hash: artifact.SHA1, Action: ArtifactReplaced})
		}

		downloaded += artifact.Size
		if progressCallback != nil {
			progressCallback(lib.Name, downloaded, total)
		}
	}

	if len(failures) > 0 {
		return &models.ApiResponse{Success: false, Error: aggregateFailures("library", failures)}
	}
	return &models.ApiResponse{Success: true}
}

func shouldDownloadLibrary(lib BMCLLibrary) bool {
	if len(lib.Rules) == 0 {
		return true
	}

	allowed := false
	for _, rule := range lib.Rules {
		if rule.Action == "allow" {
			if rule.OS == nil || rule.OS.Name == runtime.GOOS {
				allowed = true
			}
		} else if rule.Action == "disallow" {
			if rule.OS != nil && rule.OS.Name == runtime.GOOS {
				return false
			}
		}
	}

	return allowed
}

// GetFabricVersions returns available Fabric versions
// BMCLAPI: https://meta.fabricmc.net -> https://bmclapi2.bangbang93.com/fabric-meta
func (b *BMCLAPIService) GetFabricVersions(mcVersion string) *models.ApiResponse {
	url := b.fabricMetaBase() + "/versions/loader/" + mcVersion

	resp, err := b.client.Get(url)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var versions []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&versions); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: versions}
}

// GetFabricInstaller downloads Fabric installer
// BMCLAPI: https://meta.fabricmc.net -> https://bmclapi2.bangbang93.com/fabric-meta
func (b *BMCLAPIService) GetFabricInstaller(ctx context.Context, mcVersion, loaderVersion, targetDir string) *models.ApiResponse {
	url := fmt.Sprintf("%s/versions/loader/%s/%s/profile/jar", b.fabricMetaBase(), mcVersion, loaderVersion)

	resp, err := b.getCtx(ctx, url)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	destPath := filepath.Join(targetDir, "fabric-loader-"+loaderVersion+".jar")
	if _, err := writeVerifiedStream(ctx, resp.Body, resp.ContentLength, destPath, fileVerify{}, nil); err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	return &models.ApiResponse{Success: true, Data: map[string]string{"path": destPath}}
}

// GetForgeVersions returns available Forge versions for a Minecraft version
func (b *BMCLAPIService) GetForgeVersions(mcVersion string) *models.ApiResponse {
	if b.officialShape {
		return b.officialForgeVersions(mcVersion)
	}
	url := b.baseURL + "/forge/minecraft/" + mcVersion

	resp, err := b.client.Get(url)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var versions []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&versions); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	return &models.ApiResponse{Success: true, Data: versions}
}

// DownloadForgeInstaller downloads Forge installer
// BMCLAPI serves the installer through its maven mirror (the historical
// /forge/minecraft/<mc>/<ver>/installer endpoint 404s; verified live).
func (b *BMCLAPIService) DownloadForgeInstaller(ctx context.Context, mcVersion, forgeVersion, targetDir string) *models.ApiResponse {
	url := fmt.Sprintf("%s/net/minecraftforge/forge/%s-%s/forge-%s-%s-installer.jar", b.forgeMavenBase(), mcVersion, forgeVersion, mcVersion, forgeVersion)

	resp, err := b.getCtx(ctx, url)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	destPath := filepath.Join(targetDir, "forge-installer-"+forgeVersion+".jar")
	if _, err := writeVerifiedStream(ctx, resp.Body, resp.ContentLength, destPath, fileVerify{}, nil); err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	return &models.ApiResponse{Success: true, Data: map[string]string{"path": destPath}}
}

// InstallFabricLoader installs the Fabric loader on top of an already
// installed vanilla version:
//  1. requires <gameDir>/versions/<mcVersion>/<mcVersion>.json (the parent)
//  2. fetches the loader profile JSON from the (mirrored) Fabric meta API
//  3. writes it to <gameDir>/versions/<profile id>/<profile id>.json — the
//     profile keeps inheritsFrom, resolved by BuildLaunchCommand at launch
//  4. downloads the loader libraries into <gameDir>/libraries
//
// progress, when non-nil, is invoked with stage "loader" (the
// download:progress contract). Failure removes a freshly created version
// directory again (same semantics as InstallVersion); a pre-existing one is
// left untouched so a retry cannot destroy a working loader install.
func (b *BMCLAPIService) InstallFabricLoader(ctx context.Context, mcVersion, loaderVersion, gameDir string, progress func(stage, name string, downloaded, total int64)) *models.ApiResponse {
	parentJSONPath := filepath.Join(gameDir, "versions", mcVersion, mcVersion+".json")
	if _, err := os.Stat(parentJSONPath); err != nil {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("version %s is not installed; install the vanilla version first", mcVersion)}
	}

	profileURL := fmt.Sprintf("%s/versions/loader/%s/%s/profile/json", b.fabricMetaBase(), mcVersion, loaderVersion)
	resp, err := b.getCtx(ctx, profileURL)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	var profile BMCLVersionJSON
	if err := json.NewDecoder(resp.Body).Decode(&profile); err != nil {
		return &models.ApiResponse{Success: false, Error: "parse fabric profile: " + err.Error()}
	}
	if profile.ID == "" {
		profile.ID = fmt.Sprintf("fabric-loader-%s-%s", loaderVersion, mcVersion)
	}
	if profile.InheritsFrom == "" {
		profile.InheritsFrom = mcVersion
	}

	versionDir := filepath.Join(gameDir, "versions", profile.ID)
	_, statErr := os.Stat(versionDir)
	preExisting := statErr == nil
	fail := func(resp *models.ApiResponse) *models.ApiResponse {
		if !preExisting {
			_ = os.RemoveAll(versionDir)
		}
		return resp
	}
	if err := os.MkdirAll(versionDir, 0755); err != nil {
		return fail(&models.ApiResponse{Success: false, Error: fmt.Sprintf("create %s: %v", versionDir, err)})
	}

	jsonData, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return fail(&models.ApiResponse{Success: false, Error: "marshal fabric profile: " + err.Error()})
	}
	versionJSONPath := filepath.Join(versionDir, profile.ID+".json")
	if err := os.WriteFile(versionJSONPath, jsonData, 0644); err != nil {
		return fail(&models.ApiResponse{Success: false, Error: "write fabric profile: " + err.Error()})
	}

	var libProgress func(name string, downloaded, total int64)
	if progress != nil {
		libProgress = func(name string, downloaded, total int64) { progress("loader", name, downloaded, total) }
	}
	// Fabric meta omits artifact URLs for its own maven artifacts; derive
	// them from the maven coordinates (verified against the live API).
	b.fillMavenURLs(profile.Libraries)
	libDownload := b.DownloadLibraries(ctx, profile.Libraries, filepath.Join(gameDir, "libraries"), libProgress)
	if !libDownload.Success {
		return fail(libDownload)
	}

	// Register the loader version in launcher_profiles.json so the install is
	// visible exactly like the official launcher's entries.
	if err := upsertLauncherProfile(gameDir, profile.ID); err != nil {
		return fail(&models.ApiResponse{Success: false, Error: "write launcher_profiles.json: " + err.Error()})
	}

	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"version_id":    profile.ID,
		"version_dir":   versionDir,
		"version_json":  versionJSONPath,
		"inherits_from": profile.InheritsFrom,
	}}
}

// fillMavenURLs makes sure every library carries a downloadable artifact
// URL. The live Fabric meta API returns libraries without a downloads
// object, or with `url` set to a maven repository base (e.g.
// https://maven.fabricmc.net/) instead of a file URL; both forms are
// resolved to the maven layout derived from the coordinates, served from
// the BMCLAPI mirror (verified live).
func (b *BMCLAPIService) fillMavenURLs(libraries []BMCLLibrary) {
	for i := range libraries {
		artifact := &libraries[i].Downloads.Artifact
		parts := strings.Split(libraries[i].Name, ":")
		if len(parts) != 3 {
			continue
		}
		if artifact.Path == "" {
			artifact.Path = strings.ReplaceAll(parts[0], ".", "/") + "/" + parts[1] + "/" + parts[2] + "/" + parts[1] + "-" + parts[2] + ".jar"
		}
		if artifact.URL == "" && libraries[i].URL != "" {
			// Fabric meta: repository base at the library level.
			artifact.URL = libraries[i].URL
		}
		if artifact.URL == "" {
			base := "https://maven.fabricmc.net"
			if !b.officialShape {
				base = b.baseURL + "/maven"
			}
			artifact.URL = base + "/" + artifact.Path
		} else if !strings.HasSuffix(artifact.URL, ".jar") {
			base := strings.TrimRight(artifact.URL, "/")
			if !b.officialShape && base == "https://maven.fabricmc.net" {
				base = b.baseURL + "/maven"
			}
			artifact.URL = base + "/" + artifact.Path
		}
	}
}

// upsertLauncherProfile writes a profile entry for versionID into
// <gameDir>/launcher_profiles.json (creating a minimal file when missing),
// mirroring what the official launcher and HMCL keep there. The Forge
// installer injects its own entry; Fabric profiles have no installer step,
// so this launcher writes the entry itself. An existing file that cannot be
// parsed is left untouched rather than clobbered.
func upsertLauncherProfile(gameDir, versionID string) error {
	profilesPath := filepath.Join(gameDir, "launcher_profiles.json")

	root := map[string]interface{}{}
	if raw, err := os.ReadFile(profilesPath); err == nil {
		if json.Unmarshal(raw, &root) != nil {
			return nil // keep an unparseable file as-is
		}
	}
	profiles, ok := root["profiles"].(map[string]interface{})
	if !ok {
		profiles = map[string]interface{}{}
		root["profiles"] = profiles
	}
	if _, exists := profiles[versionID]; exists {
		return nil
	}
	profiles[versionID] = map[string]interface{}{
		"name":          versionID,
		"type":          "custom",
		"lastVersionId": versionID,
	}

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(profilesPath, data, 0644)
}

// launcherProfileExists reports whether launcher_profiles.json already
// contains an entry whose lastVersionId is versionID (the Forge installer
// keys its entry "forge" rather than by the version id).
func launcherProfileExists(gameDir, versionID string) bool {
	raw, err := os.ReadFile(filepath.Join(gameDir, "launcher_profiles.json"))
	if err != nil {
		return false
	}
	var root struct {
		Profiles map[string]struct {
			LastVersionID string `json:"lastVersionId"`
		} `json:"profiles"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	for _, p := range root.Profiles {
		if p.LastVersionID == versionID {
			return true
		}
	}
	return false
}

// forgeInstallTimeout bounds the Forge installer run. It is a variable (like
// the java detection seams) so tests can shrink it; 10 minutes matches the
// slowest real-world installer runs on cold caches.
var forgeInstallTimeout = 10 * time.Minute

// InstallForgeLoader installs the Forge loader for a Minecraft version:
//  1. downloads the installer jar into gameDir (transient, always removed)
//  2. ensures <gameDir>/launcher_profiles.json exists (the installer refuses
//     to run without a launcher profile file; a minimal one is created)
//  3. runs `java -jar <installer> --installClient` headless with a timeout,
//     streaming the installer's output line-by-line to logCallback; the
//     installer targets its working directory, which is gameDir
//  4. locates the generated version directory under
//     <gameDir>/versions/<mcVersion>-forge* (the installer chooses the exact
//     id, e.g. 1.20.4-forge49.0.3) and verifies its version JSON
//
// On any failure a freshly created version directory is removed again (same
// semantics as InstallVersion). logCallback may be invoked concurrently
// (stdout and stderr are streamed in parallel). Verified against the real
// 1.20.4 / 49.0.3 installer from the BMCLAPI mirror on JDK 25.
func (b *BMCLAPIService) InstallForgeLoader(ctx context.Context, mcVersion, forgeVersion, gameDir, javaPath string, logCallback func(source, line string), progress func(stage, name string, downloaded, total int64)) *models.ApiResponse {
	installerName := "forge-installer-" + forgeVersion + ".jar"
	if progress != nil {
		progress("loader", installerName, 0, 0)
	}
	download := b.DownloadForgeInstaller(ctx, mcVersion, forgeVersion, gameDir)
	if !download.Success {
		return download
	}
	installerPath := filepath.Join(gameDir, installerName)
	// The installer jar is transient: remove it on every exit path.
	defer os.Remove(installerPath)

	// The installer requires a launcher profile file in the target directory
	// ("There is no minecraft launcher profile in ..."). Third-party
	// launchers seed a minimal one; do the same.
	profilesPath := filepath.Join(gameDir, "launcher_profiles.json")
	if _, err := os.Stat(profilesPath); err != nil {
		if err := os.WriteFile(profilesPath, []byte(`{"profiles": {}}`), 0644); err != nil {
			return &models.ApiResponse{Success: false, Error: fmt.Sprintf("create launcher_profiles.json: %v", err)}
		}
	}

	if javaPath == "" {
		javaPath = "java"
	}
	// The installer run is bounded by both the caller's cancellation and the
	// standing forgeInstallTimeout; CommandContext kills the process when the
	// derived context is done (PENDING-DECISIONS #10).
	runCtx, runCancel := context.WithTimeout(ctx, forgeInstallTimeout)
	defer runCancel()
	cmd := exec.CommandContext(runCtx, javaPath, "-jar", installerPath, "--installClient")
	cmd.Dir = gameDir

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("stdout pipe: %v", err)}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("stderr pipe: %v", err)}
	}
	if err := cmd.Start(); err != nil {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("start forge installer: %v", err)}
	}

	// Stream both pipes into the log callback; both must finish before the
	// result is evaluated (mirrors the LaunchGame streaming discipline).
	streamDone := make(chan struct{})
	forward := func(r io.Reader, source string) {
		if logCallback != nil {
			streamLines(io.Discard, r, source, logCallback)
		} else {
			io.Copy(io.Discard, r)
		}
	}
	go func() {
		go func() { forward(stdout, "stdout"); close(streamDone) }()
		forward(stderr, "stderr")
	}()

	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	// The installer chooses the exact version id itself (e.g.
	// 1.20.4-forge49.0.3), so the result is discovered under
	// versions/<mcVersion>-forge* instead of guessed. Directories that
	// existed before the run are never touched by the failure cleanup.
	versionsRoot := filepath.Join(gameDir, "versions")
	preExistingDirs := map[string]bool{}
	if entries, err := os.ReadDir(versionsRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				preExistingDirs[e.Name()] = true
			}
		}
	}
	fail := func(resp *models.ApiResponse) *models.ApiResponse {
		if entries, err := os.ReadDir(versionsRoot); err == nil {
			for _, e := range entries {
				if e.IsDir() && strings.HasPrefix(e.Name(), mcVersion+"-forge") && !preExistingDirs[e.Name()] {
					_ = os.RemoveAll(filepath.Join(versionsRoot, e.Name()))
				}
			}
		}
		return resp
	}

	err = <-waitErr
	<-streamDone
	if err != nil {
		switch {
		case ctx.Err() != nil:
			// The caller cancelled the install (CancelInstall).
			return fail(&models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()})
		case runCtx.Err() == context.DeadlineExceeded:
			return fail(&models.ApiResponse{Success: false, Error: fmt.Sprintf("forge installer timed out after %v", forgeInstallTimeout)})
		default:
			return fail(&models.ApiResponse{Success: false, Error: fmt.Sprintf("forge installer failed: %v (see launcher:log output)", err)})
		}
	}

	// Verify the generated version directory.
	versionID, versionDir, found := findForgeVersionDir(versionsRoot, mcVersion)
	if !found {
		return fail(&models.ApiResponse{Success: false, Error: fmt.Sprintf("forge installer did not produce a %s-forge* version directory", mcVersion)})
	}

	// The installer normally injects its own launcher_profiles.json entry;
	// if it did not, write one so the install is consistently registered.
	if !launcherProfileExists(gameDir, versionID) {
		if err := upsertLauncherProfile(gameDir, versionID); err != nil {
			return fail(&models.ApiResponse{Success: false, Error: "write launcher_profiles.json: " + err.Error()})
		}
	}

	return &models.ApiResponse{Success: true, Data: map[string]interface{}{
		"version_id":    versionID,
		"version_dir":   versionDir,
		"version_json":  filepath.Join(versionDir, versionID+".json"),
		"inherits_from": mcVersion,
	}}
}

// findForgeVersionDir locates the version directory the Forge installer
// generated: the first <mcVersion>-forge* directory containing its version
// JSON.
func findForgeVersionDir(versionsRoot, mcVersion string) (id, dir string, found bool) {
	entries, err := os.ReadDir(versionsRoot)
	if err != nil {
		return "", "", false
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), mcVersion+"-forge") {
			continue
		}
		if _, err := os.Stat(filepath.Join(versionsRoot, e.Name(), e.Name()+".json")); err == nil {
			return e.Name(), filepath.Join(versionsRoot, e.Name()), true
		}
	}
	return "", "", false
}

// nativesClassifier is the maven classifier holding the native files for the
// platform the launcher runs on; empty means this platform ships none.
func nativesClassifier() string {
	switch runtime.GOOS {
	case "windows":
		return "natives-windows"
	case "darwin":
		return "natives-macos"
	case "linux":
		return "natives-linux"
	}
	return ""
}

// DownloadNatives downloads native libraries for the current platform.
//
// Every transfer, extraction and cleanup error is reported: an archive the recipe
// requires on this platform can no longer be skipped silently while the stage
// still claims success (§7 E2.3).
func (b *BMCLAPIService) DownloadNatives(ctx context.Context, libraries []BMCLLibrary, nativesDir string, progressCallback func(name string, downloaded, total int64)) *models.ApiResponse {
	classifier := nativesClassifier()

	// Progress is cumulative across the natives applicable on this OS, so the
	// bar advances 0->100 rather than reporting 100% for every single file.
	var total int64
	if classifier != "" {
		for _, lib := range libraries {
			if artifact, ok := lib.Downloads.Classifiers[classifier]; ok && shouldDownloadLibrary(lib) {
				total += artifact.Size
			}
		}
	}
	var downloaded int64
	var failures []string

	for _, lib := range libraries {
		// A cancelled install stops the loop before the next native.
		if ctx.Err() != nil {
			return &models.ApiResponse{Success: false, Error: cancelled(ctx, ctx.Err()).Error()}
		}
		if len(lib.Downloads.Classifiers) == 0 || classifier == "" {
			continue // this library ships no native for this platform
		}
		if !shouldDownloadLibrary(lib) {
			continue // the recipe excludes it by rules
		}

		artifact, ok := lib.Downloads.Classifiers[classifier]
		if !ok {
			continue // no native for this platform in this archive
		}

		url := b.rewriteGameURL(artifact.URL)
		if url == "" {
			failures = append(failures, fmt.Sprintf("%s: the recipe has no native download url", lib.Name))
			continue
		}

		// The archive is only an input: it is staged inside nativesDir (same
		// volume as the published native files), verified against the recorded
		// size and hash, and removed once extracted.
		tmpPath, err := b.downloadToStaging(ctx, url, nativesDir, "native-*.jar", fileVerify{size: artifact.Size, sha1: artifact.SHA1})
		if err != nil {
			if ctx.Err() != nil {
				return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
			}
			failures = append(failures, fmt.Sprintf("failed to download %s: %v", lib.Name, err))
			continue
		}

		if err := extractNatives(ctx, tmpPath, nativesDir); err != nil {
			os.Remove(tmpPath)
			if ctx.Err() != nil {
				return &models.ApiResponse{Success: false, Error: cancelled(ctx, err).Error()}
			}
			failures = append(failures, fmt.Sprintf("failed to extract %s: %v", lib.Name, err))
			continue
		}
		if err := os.Remove(tmpPath); err != nil {
			failures = append(failures, fmt.Sprintf("failed to clean up the natives archive for %s: %v", lib.Name, err))
			continue
		}

		downloaded += artifact.Size
		if progressCallback != nil {
			progressCallback(lib.Name, downloaded, total)
		}
	}

	if len(failures) > 0 {
		return &models.ApiResponse{Success: false, Error: aggregateFailures("native", failures)}
	}
	return &models.ApiResponse{Success: true}
}

// extractNatives publishes the platform native files a natives jar carries.
//
// Each entry goes through the staging pipeline, so a native lands by atomic
// rename and an error from the open, read, write, length or close of any entry
// aborts the archive instead of being dropped on the floor.
func extractNatives(ctx context.Context, jarPath, destDir string) error {
	r, err := zip.OpenReader(jarPath)
	if err != nil {
		return fmt.Errorf("open natives archive: %w", err)
	}
	defer r.Close()

	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", destDir, err)
	}

	for _, f := range r.File {
		// Skip directories and META-INF
		if f.FileInfo().IsDir() || strings.HasPrefix(f.Name, "META-INF/") {
			continue
		}

		// Only extract native files (.dll, .so, .dylib, .jnilib)
		ext := strings.ToLower(filepath.Ext(f.Name))
		if ext != ".dll" && ext != ".so" && ext != ".dylib" && ext != ".jnilib" {
			continue
		}

		destPath := filepath.Join(destDir, filepath.Base(f.Name))

		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("open %s: %w", f.Name, err)
		}

		_, err = writeVerifiedStream(ctx, rc, int64(f.UncompressedSize64), destPath, fileVerify{size: int64(f.UncompressedSize64)}, nil)
		closeErr := rc.Close()
		if err != nil {
			return fmt.Errorf("extract %s: %w", f.Name, err)
		}
		if closeErr != nil {
			return fmt.Errorf("close %s: %w", f.Name, closeErr)
		}
	}

	return nil
}

// InstallVersion performs a full install of a Minecraft version per the
// launcher standard. It is the service-layer orchestration that previously
// lived inside the HTTP handler (ADR-0004):
//  1. writes <gameDir>/versions/<id>/<id>.json (required by BuildLaunchCommand)
//  2. downloads the version JAR
//  3. downloads every library listed in the version JSON
//  4. extracts natives to <gameDir>/versions/<id>/natives
//  5. downloads the asset objects into <gameDir>/assets (the --assetsDir the
//     launch command passes; without them the game has no textures/sounds)
//
// progress, when non-nil, is invoked as each stage advances so callers can
// surface live progress. stage is one of "jar", "library", "native" or
// "asset"; name identifies the artifact; downloaded/total are cumulative byte
// counts within the stage (downloaded grows toward total as artifacts
// complete, reaching total only when the stage is done). The Wails binding
// forwards these as "download:progress" events.
func (b *BMCLAPIService) InstallVersion(ctx context.Context, versionID, gameDir string, progress func(stage, name string, downloaded, total int64)) *models.ApiResponse {
	// First get the version list to find the version URL
	listResult := b.GetVersionList(ctx)
	if !listResult.Success {
		return listResult
	}

	manifest, ok := listResult.Data.(BMCLVersionManifestResponse)
	if !ok {
		return &models.ApiResponse{Success: false, Error: "failed to parse version list"}
	}

	// Find the version URL
	var versionURL string
	for _, v := range manifest.Versions {
		if v.ID == versionID {
			versionURL = v.URL
			break
		}
	}

	if versionURL == "" {
		return &models.ApiResponse{Success: false, Error: "version not found"}
	}

	// Get version manifest
	manifestResult := b.GetVersionManifest(ctx, versionURL)
	if !manifestResult.Success {
		return manifestResult
	}

	versionJSON, ok := manifestResult.Data.(BMCLVersionJSON)
	if !ok {
		return &models.ApiResponse{Success: false, Error: "failed to parse manifest"}
	}

	versionDir := gameDir + "/versions/" + versionID
	jarPath := versionDir + "/" + versionID + ".jar"
	versionJSONPath := versionDir + "/" + versionID + ".json"
	nativesDir := versionDir + "/natives"
	librariesDir := gameDir + "/libraries"

	// A failed install must not leave an orphan <id>.json (or partial jar)
	// behind, so the version directory is removed again on any later failure.
	// A pre-existing directory (re-install over a working copy) is kept, so a
	// transient download error cannot destroy a playable install. Shared
	// libraries under librariesDir are intentionally untouched: they may be
	// used by other installed versions.
	_, statErr := os.Stat(versionDir)
	preExisting := statErr == nil
	fail := func(resp *models.ApiResponse) *models.ApiResponse {
		if !preExisting {
			_ = os.RemoveAll(versionDir)
		}
		return resp
	}

	for _, dir := range []string{versionDir, librariesDir, nativesDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fail(&models.ApiResponse{Success: false, Error: fmt.Sprintf("create %s: %v", dir, err)})
		}
	}

	// 1. Persist the version JSON. This is the file BuildLaunchCommand reads to
	//    obtain mainClass, assetIndex, libraries, etc. Without it the game
	//    cannot be launched.
	jsonData, err := json.MarshalIndent(versionJSON, "", "  ")
	if err != nil {
		return fail(&models.ApiResponse{Success: false, Error: "marshal version json: " + err.Error()})
	}
	if err := os.WriteFile(versionJSONPath, jsonData, 0644); err != nil {
		return fail(&models.ApiResponse{Success: false, Error: "write version json: " + err.Error()})
	}

	// 2. Download the version JAR
	jarResult := b.GetVersionJAR(&versionJSON)
	if !jarResult.Success {
		return fail(jarResult)
	}

	jarData, ok := jarResult.Data.(map[string]interface{})
	if !ok {
		return fail(&models.ApiResponse{Success: false, Error: "failed to parse JAR data"})
	}

	jarURL, ok := jarData["url"].(string)
	if !ok {
		return fail(&models.ApiResponse{Success: false, Error: "JAR data missing url"})
	}
	jarSize, ok := jarData["size"].(int64)
	if !ok {
		return fail(&models.ApiResponse{Success: false, Error: "JAR data missing size"})
	}

	var jarProgress func(downloaded, total int64)
	if progress != nil {
		jarProgress = func(downloaded, total int64) { progress("jar", versionID+".jar", downloaded, total) }
	}
	// The manifest publishes the client jar under its content hash, so the
	// recorded SHA-1 is authoritative and is enforced on top of the size.
	jarSHA1, _ := jarData["sha1"].(string)
	jarDownload := b.DownloadFileVerified(ctx, jarURL, jarPath, BMCLArtifact{URL: jarURL, SHA1: jarSHA1, Size: jarSize}, jarProgress)
	if !jarDownload.Success {
		return fail(jarDownload)
	}

	// 3. Download every library. Required for the -cp classpath the launcher
	//    builds in BuildLaunchCommand.
	var libProgress func(name string, downloaded, total int64)
	if progress != nil {
		libProgress = func(name string, downloaded, total int64) { progress("library", name, downloaded, total) }
	}
	libDownload := b.DownloadLibraries(ctx, versionJSON.Libraries, librariesDir, libProgress)
	if !libDownload.Success {
		return fail(libDownload)
	}

	// 4. Extract natives (used by -Djava.library.path).
	var nativeProgress func(name string, downloaded, total int64)
	if progress != nil {
		nativeProgress = func(name string, downloaded, total int64) { progress("native", name, downloaded, total) }
	}
	nativesDownload := b.DownloadNatives(ctx, versionJSON.Libraries, nativesDir, nativeProgress)
	if !nativesDownload.Success {
		return fail(nativesDownload)
	}

	// 5. Download assets into <gameDir>/assets. BuildLaunchCommand points
	//    --assetsDir there; without the objects the game starts but has no
	//    textures or sounds. Versions whose manifest carries no asset index
	//    URL skip this stage.
	assetsDir := gameDir + "/assets"
	if versionJSON.AssetIndex.URL != "" {
		var assetProgress func(name string, downloaded, total int64)
		if progress != nil {
			assetProgress = func(name string, downloaded, total int64) { progress("asset", name, downloaded, total) }
		}
		assetsDownload := b.DownloadAssets(ctx, &versionJSON.AssetIndex, assetsDir, assetProgress)
		if !assetsDownload.Success {
			return fail(assetsDownload)
		}
	}

	return &models.ApiResponse{
		Success: true,
		Data: map[string]interface{}{
			"version_id":    versionID,
			"game_dir":      gameDir,
			"version_dir":   versionDir,
			"version_json":  versionJSONPath,
			"version_jar":   jarPath,
			"libraries_dir": librariesDir,
			"natives_dir":   nativesDir,
			"assets_dir":    assetsDir,
		},
	}
}

// ==================== Minecraft Launcher Service ====================

// LauncherService handles Minecraft game launching
type LauncherService struct {
	bedWarsMu    sync.Mutex
	bedWarsGames map[string]*bedWarsProcess
	authService  *AuthService
	bmclService  *BMCLAPIService

	// Launch diagnostics (spec 0012 §8): the in-session diary keyed by launch
	// id, plus the sink that forwards each update to the frontend as a
	// "launcher:diagnostics" event. Guarded by diagMu; never persisted.
	diagMu      sync.Mutex
	diagRecords map[string]LaunchDiagnostics
	diagOrder   []string
	diagSink    func(LaunchDiagnostics)

	// Running Minecraft processes observed by the host, keyed by launch id.
	// Guarded by runMu; the hook notifies the host snapshot publisher.
	runMu   sync.Mutex
	runs    map[string]RunInfo
	runHook func()
}

// RunInfo identifies one running Minecraft process.
type RunInfo struct {
	LaunchID  string    `json:"launch_id"`
	VersionID string    `json:"version_id"`
	GameDir   string    `json:"game_dir"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// SetRunHook registers the callback invoked when a process starts or exits.
func (l *LauncherService) SetRunHook(fn func()) {
	l.runMu.Lock()
	l.runHook = fn
	l.runMu.Unlock()
}

// RunningRuns returns a copy of the currently running Minecraft processes.
func (l *LauncherService) RunningRuns() []RunInfo {
	l.runMu.Lock()
	defer l.runMu.Unlock()
	out := make([]RunInfo, 0, len(l.runs))
	for _, run := range l.runs {
		out = append(out, run)
	}
	return out
}

func (l *LauncherService) registerRun(run RunInfo) {
	l.runMu.Lock()
	if l.runs == nil {
		l.runs = map[string]RunInfo{}
	}
	l.runs[run.LaunchID] = run
	hook := l.runHook
	l.runMu.Unlock()
	if hook != nil {
		hook()
	}
}

func (l *LauncherService) finishRun(launchID string) {
	l.runMu.Lock()
	delete(l.runs, launchID)
	hook := l.runHook
	l.runMu.Unlock()
	if hook != nil {
		hook()
	}
}

// NewLauncherService creates a new LauncherService
func NewLauncherService() *LauncherService {
	return &LauncherService{
		authService: NewAuthService(),
		bmclService: NewBMCLAPIService(),
	}
}

// GetJavaPath finds Java installation
func (l *LauncherService) GetJavaPath() string {
	javaHome := os.Getenv("JAVA_HOME")
	if javaHome != "" {
		javapath := filepath.Join(javaHome, "bin", "java")
		if _, err := os.Stat(javapath); err == nil {
			return javapath
		}
	}

	// Check common locations.
	for _, p := range commonJavaPaths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}

	return "java" // Fallback to PATH
}

// commonJavaPaths are the filesystem locations probed when JAVA_HOME is unset
// or does not contain a usable bin/java. It is a package variable (rather than
// an inline literal) so tests can point the scan at temporary files and cover
// the common-path and bare-"java" fallback branches deterministically
// (PENDING-DECISIONS #9, option B).
var commonJavaPaths = []string{
	"/usr/bin/java",
	"/usr/local/bin/java",
	"/opt/java/bin/java",
}

// Setting keys used to persist the launcher config in the `settings` table.
// Memory values are stored as text and parsed back to int on load.
const (
	settingKeyMaxMemory  = "launcher.max_memory"
	settingKeyMinMemory  = "launcher.min_memory"
	settingKeyJavaArgs   = "launcher.java_args"
	settingKeyGameWidth  = "launcher.game_width"
	settingKeyGameHeight = "launcher.game_height"
	settingKeyGameDir    = "launcher.game_dir"
	settingKeyAuthlibJar = "launcher.authlib_jar"
)

// GetLauncherConfig returns the current launcher configuration, merging
// persisted user preferences (memory, JVM args, window size) with the
// auto-detected Java path and game directory. Unset values fall back to
// sane defaults matching the launcher standard:
//   - MinMemory:  1024 MB  (-Xms1024m)
//   - MaxMemory:  4096 MB  (-Xmx4096m)
//   - GameWidth:  854
//   - GameHeight: 480
func (l *LauncherService) GetLauncherConfig() models.LauncherConfig {
	settings, _ := loadLauncherSettings()
	maxMem := parseIntSetting(settings[settingKeyMaxMemory], 4096)
	minMem := parseIntSetting(settings[settingKeyMinMemory], 1024)
	width := parseIntSetting(settings[settingKeyGameWidth], 854)
	height := parseIntSetting(settings[settingKeyGameHeight], 480)

	gameDir := l.gameDirsFromSettings(settings).Default

	javaArgs := settings[settingKeyJavaArgs]

	return models.LauncherConfig{
		JavaPath:   l.GetJavaPath(),
		MaxMemory:  maxMem,
		MinMemory:  minMem,
		JavaArgs:   javaArgs,
		GameWidth:  width,
		GameHeight: height,
		GameDir:    gameDir,
		AuthlibJar: settings[settingKeyAuthlibJar],
	}
}

// SaveLauncherConfig persists the user-editable subset of the launcher
// configuration. JavaPath is auto-detected on every launch. A nonempty
// GameDir changes the default install destination.
//
// The values are written to the `settings` table under the keys defined
// above. Invalid (non-numeric) memory/size values are rejected before
// persistence and returned as a non-success ApiResponse so the frontend
// can surface a clear error to the user.
func (l *LauncherService) SaveLauncherConfig(cfg models.LauncherConfig) *models.ApiResponse {
	if cfg.MinMemory < 0 || cfg.MaxMemory < 0 {
		return &models.ApiResponse{Success: false, Error: "memory values must be non-negative"}
	}
	if cfg.MaxMemory > 0 && cfg.MinMemory > 0 && cfg.MinMemory > cfg.MaxMemory {
		return &models.ApiResponse{Success: false, Error: "min memory cannot exceed max memory"}
	}
	if cfg.GameWidth < 0 || cfg.GameHeight < 0 {
		return &models.ApiResponse{Success: false, Error: "game window dimensions must be non-negative"}
	}

	if err := saveLauncherSetting(settingKeyMaxMemory, cfg.MaxMemory, "integer", "Maximum heap size in MB (-Xmx)"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if err := saveLauncherSetting(settingKeyMinMemory, cfg.MinMemory, "integer", "Minimum heap size in MB (-Xms)"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if err := saveLauncherSetting(settingKeyJavaArgs, cfg.JavaArgs, "string", "Additional JVM arguments"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if err := saveLauncherSetting(settingKeyGameWidth, cfg.GameWidth, "integer", "Game window width"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if err := saveLauncherSetting(settingKeyGameHeight, cfg.GameHeight, "integer", "Game window height"); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if cfg.GameDir != "" {
		if result := l.SetGameDir(cfg.GameDir); !result.Success {
			return result
		}
	}
	if cfg.AuthlibJar != "" {
		if err := saveLauncherSetting(settingKeyAuthlibJar, cfg.AuthlibJar, "string", "Path to authlib-injector.jar"); err != nil {
			return &models.ApiResponse{Success: false, Error: err.Error()}
		}
	}

	return &models.ApiResponse{
		Success: true,
		Data:    l.GetLauncherConfig(),
	}
}

// loadVersionJSON reads the version JSON file from <gameDir>/versions/<id>/<id>.json
func (l *LauncherService) loadVersionJSON(versionID, gameDir string) (*BMCLVersionJSON, error) {
	versionJSONPath := filepath.Join(gameDir, "versions", versionID, versionID+".json")
	data, err := os.ReadFile(versionJSONPath)
	if err != nil {
		return nil, fmt.Errorf("read version json %q: %w", versionJSONPath, err)
	}
	var versionJSON BMCLVersionJSON
	if err := json.Unmarshal(data, &versionJSON); err != nil {
		return nil, fmt.Errorf("parse version json: %w", err)
	}
	return &versionJSON, nil
}

// mergeInheritedVersion folds the parent (vanilla) version JSON into a child
// loader version JSON per the inheritsFrom semantics: the child keeps its own
// id, mainClass and libraries, and inherits everything it does not define.
// The parent's libraries are appended after the child's so the loader's own
// jars lead the classpath.
func mergeInheritedVersion(child, parent *BMCLVersionJSON) {
	if child.MainClass == "" {
		child.MainClass = parent.MainClass
	}
	if child.AssetIndex.ID == "" {
		child.AssetIndex = parent.AssetIndex
	}
	if child.Assets == "" {
		child.Assets = parent.Assets
	}
	if len(child.Downloads) == 0 {
		child.Downloads = parent.Downloads
	}
	child.Libraries = append(child.Libraries, parent.Libraries...)
}

// buildLibraryClasspath assembles the classpath from the version's libraries,
// honouring OS rules and skipping natives (which are loaded via -Djava.library.path).
func buildLibraryClasspath(versionJSON *BMCLVersionJSON, librariesDir string) string {
	sep := string(os.PathListSeparator)
	parts := make([]string, 0, len(versionJSON.Libraries)+1)
	seen := make(map[string]bool)

	for _, lib := range versionJSON.Libraries {
		if !shouldDownloadLibrary(lib) {
			continue
		}
		// Skip natives: they are not jars on the classpath, they're extracted to the natives dir
		if len(lib.Downloads.Classifiers) > 0 {
			continue
		}
		artifact := lib.Downloads.Artifact
		if artifact.Path == "" {
			continue
		}
		if seen[artifact.Path] {
			continue
		}
		seen[artifact.Path] = true
		parts = append(parts, filepath.Join(librariesDir, artifact.Path))
	}

	return strings.Join(parts, sep)
}

// resolveUserType maps the stored account auth type to the value Mojang-style
// game arguments expect (--userType). Per the launcher standard:
//   - Microsoft accounts use "msa"
//   - authlib-injector / Mojang Yggdrasil accounts use "mojang"
//
// Offline accounts are no longer a login path of this launcher (ADR-0008);
// anything unrecognized falls back to the Yggdrasil value.
func resolveUserType(authType string) string {
	switch strings.ToLower(authType) {
	case "microsoft", "msa":
		return "msa"
	default:
		return "mojang"
	}
}

// resolveVersionType maps the stored version type to the value game arguments
// expect (--versionType). Defaults to "release" for unknown types.
func resolveVersionType(versionType string) string {
	if versionType == "" {
		return "release"
	}
	return versionType
}

// BuildLaunchCommand builds the Minecraft launch command per the standard:
//   - reads <gameDir>/versions/<id>/<id>.json to obtain mainClass, assetIndex and libraries
//   - assembles -cp with the version jar + all matching libraries
//   - sets -Djava.library.path to the natives dir (must be populated beforehand)
//   - prepends -javaagent:/path/authlib-injector.jar=<auth-server> when an
//     authlib-injector account is in use and the jar path is provided
//   - emits the standard game args (--username, --uuid, --accessToken, --userType,
//     --version, --gameDir, --assetsDir, --assetIndex, --width, --height)
//   - injects --tweakClass for Forge LaunchWrapper main classes
func (l *LauncherService) BuildLaunchCommand(config models.LauncherConfig, version *models.MinecraftVersion, account *models.MinecraftAccount) ([]string, error) {
	if version == nil {
		return nil, fmt.Errorf("version is required")
	}
	if account == nil {
		return nil, fmt.Errorf("account is required")
	}

	javaPath := config.JavaPath
	if javaPath == "" {
		javaPath = l.GetJavaPath()
	}

	gameDir := config.GameDir
	if gameDir == "" {
		gameDir = l.ResolveGameDir()
	}

	librariesDir := filepath.Join(gameDir, "libraries")

	// Load the version JSON; fall back to safe defaults if it cannot be read.
	versionJSON, err := l.loadVersionJSON(version.VersionID, gameDir)
	if err != nil {
		return nil, err
	}

	// Loader versions (Fabric/Forge) declare inheritsFrom: merge the parent
	// version into the child and use the parent's client jar and natives
	// (loader profiles carry neither of their own).
	jarVersionID := version.VersionID
	if versionJSON.InheritsFrom != "" {
		parent, err := l.loadVersionJSON(versionJSON.InheritsFrom, gameDir)
		if err != nil {
			return nil, fmt.Errorf("load parent version %q: %w", versionJSON.InheritsFrom, err)
		}
		mergeInheritedVersion(versionJSON, parent)
		jarVersionID = versionJSON.InheritsFrom
	}

	jarPath := filepath.Join(gameDir, "versions", jarVersionID, jarVersionID+".jar")
	nativesDir := filepath.Join(gameDir, "versions", jarVersionID, "natives")

	if err := os.MkdirAll(nativesDir, 0755); err != nil {
		return nil, fmt.Errorf("create natives dir: %w", err)
	}

	mainClass := versionJSON.MainClass
	if mainClass == "" {
		mainClass = "net.minecraft.client.main.Main"
	}

	assetIndex := versionJSON.AssetIndex.ID
	if assetIndex == "" {
		assetIndex = version.VersionID
	}

	// Build the classpath: <version jar> + every library (with rules applied).
	classpathParts := []string{jarPath}
	if libCP := buildLibraryClasspath(versionJSON, librariesDir); libCP != "" {
		classpathParts = append(classpathParts, libCP)
	}
	classpath := strings.Join(classpathParts, string(os.PathListSeparator))

	userType := resolveUserType(account.AuthType)
	versionType := resolveVersionType(version.VersionType)

	// Loader profiles (Fabric/Forge) carry their own launch arguments on top
	// of the standard set — fabric's -DFabricMcEmu jvm flag and forge's
	// --launchTarget game args (shapes verified against live metadata). They
	// are expanded only for inheriting versions; vanilla keeps the legacy
	// argument construction.
	var extraJVM, extraGame []string
	if versionJSON.InheritsFrom != "" {
		vars := map[string]string{
			"auth_player_name":    account.Username,
			"version_name":        version.VersionID,
			"game_directory":      gameDir,
			"assets_root":         filepath.Join(gameDir, "assets"),
			"assets_index_name":   assetIndex,
			"auth_uuid":           stripDashes(account.UUID),
			"auth_access_token":   account.AccessToken,
			"user_type":           userType,
			"version_type":        versionType,
			"natives_directory":   nativesDir,
			"launcher_name":       "SamuelClient",
			"launcher_version":    "1.0",
			"classpath":           classpath,
			"classpath_separator": string(os.PathListSeparator),
			"library_directory":   librariesDir,
			"user_properties":     "{}",
			"resolution_width":    strconv.Itoa(config.GameWidth),
			"resolution_height":   strconv.Itoa(config.GameHeight),
		}
		extraJVM = expandArgumentEntries(versionJSON.Arguments.JVM, vars)
		extraGame = expandArgumentEntries(versionJSON.Arguments.Game, vars)
	}

	// JVM args
	args := []string{javaPath}
	if config.MaxMemory > 0 {
		args = append(args, fmt.Sprintf("-Xmx%dM", config.MaxMemory))
	}
	if config.MinMemory > 0 {
		args = append(args, fmt.Sprintf("-Xms%dM", config.MinMemory))
	}
	if config.JavaArgs != "" {
		args = append(args, strings.Fields(config.JavaArgs)...)
	}
	args = append(args, "-Djava.library.path="+nativesDir)
	args = append(args, extraJVM...)

	// Authlib-Injector: -javaagent:/path/authlib-injector.jar=<HRPAuth>
	// The injected auth server is always the built-in HRPAuth endpoint —
	// there is no generic/configurable Yggdrasil entry point.
	if IsHRPAuthAccount(account.AuthType) && config.AuthlibJar != "" {
		privacy, err := materializeAgent("realms-privacy.jar", privacyAgent)
		if err != nil {
			return nil, err
		}
		args = append(args, "-javaagent:"+privacy)
		authlibServer := HRPAuthBaseURL
		if config.AuthlibServerURL != "" {
			authlibServer = config.AuthlibServerURL
		}
		args = append(args, fmt.Sprintf("-javaagent:%s=%s", config.AuthlibJar, strings.TrimRight(authlibServer, "/")))
		// 配置预获取: -Dauthlibinjector.yggdrasil.prefetched=<Base64(meta JSON)>
		// The metadata is fetched once via GetHRPAuthMeta and cached; passing
		// it here lets authlib-injector avoid a network round-trip at game
		// startup and prevents a crash if the network drops mid-launch.
		if config.AuthlibMetaJSON != "" {
			args = append(args, "-Dauthlibinjector.yggdrasil.prefetched="+base64.StdEncoding.EncodeToString([]byte(config.AuthlibMetaJSON)))
		}
	}

	args = append(args, "-cp", classpath, mainClass)

	// Game args per the standard
	gameArgs := []string{
		"--username", account.Username,
		"--version", version.VersionID,
		"--gameDir", gameDir,
		"--assetsDir", filepath.Join(gameDir, "assets"),
		"--assetIndex", assetIndex,
		"--uuid", stripDashes(account.UUID),
		"--accessToken", account.AccessToken,
		"--userType", userType,
		"--versionType", versionType,
	}
	if config.GameWidth > 0 {
		gameArgs = append(gameArgs, "--width", fmt.Sprintf("%d", config.GameWidth))
	}
	if config.GameHeight > 0 {
		gameArgs = append(gameArgs, "--height", fmt.Sprintf("%d", config.GameHeight))
	}
	// Match handoff (INTEROP-SPEC §6): go straight into the match server.
	// JoinServer is strictly validated before reaching this point because it
	// is placed on the command line verbatim.
	if config.JoinServer != "" {
		gameArgs = append(gameArgs, "--server", config.JoinServer, "--port", strconv.Itoa(config.JoinPort))
	}
	gameArgs = append(gameArgs, extraGame...)

	// Forge 1.12.x and older use LaunchWrapper and need --tweakClass
	if strings.HasPrefix(mainClass, "net.minecraft.launchwrapper.Launch") {
		gameArgs = append(gameArgs, "--tweakClass", "net.minecraftforge.fml.common.launcher.FMLTweaker")
	}

	args = append(args, gameArgs...)
	return args, nil
}

// expandArgumentEntries resolves a version JSON arguments list (strings or
// {rules, value} objects) into concrete command-line tokens, substituting
// ${variable} placeholders. Entries whose rules exclude the current OS are
// dropped, mirroring the official launcher / HMCL behaviour.
func expandArgumentEntries(entries []interface{}, vars map[string]string) []string {
	var out []string
	for _, entry := range entries {
		switch v := entry.(type) {
		case string:
			out = append(out, substituteLaunchVars(v, vars))
		case map[string]interface{}:
			if !argumentRulesAllow(v["rules"]) {
				continue
			}
			switch value := v["value"].(type) {
			case string:
				out = append(out, substituteLaunchVars(value, vars))
			case []interface{}:
				for _, item := range value {
					if s, ok := item.(string); ok {
						out = append(out, substituteLaunchVars(s, vars))
					}
				}
			}
		}
	}
	return out
}

// argumentRulesAllow evaluates Mojang-style argument rules. Absent or empty
// rules mean the argument applies.
func argumentRulesAllow(rulesRaw interface{}) bool {
	rules, ok := rulesRaw.([]interface{})
	if !ok || len(rules) == 0 {
		return true
	}
	allowed := false
	for _, ruleRaw := range rules {
		rule, ok := ruleRaw.(map[string]interface{})
		if !ok {
			continue
		}
		action, _ := rule["action"].(string)
		matches := true
		if osObj, ok := rule["os"].(map[string]interface{}); ok {
			if name, ok := osObj["name"].(string); ok && name != runtime.GOOS {
				matches = false
			}
		}
		switch action {
		case "allow":
			if matches {
				allowed = true
			}
		case "disallow":
			if matches {
				return false
			}
		}
	}
	return allowed
}

// substituteLaunchVars replaces ${name} placeholders with launch context
// values; unknown placeholders are left as-is so they stay visible.
func substituteLaunchVars(s string, vars map[string]string) string {
	for name, value := range vars {
		s = strings.ReplaceAll(s, "${"+name+"}", value)
	}
	return s
}

// stripDashes removes dashes from a UUID (game expects compact form).
func stripDashes(s string) string {
	return strings.ReplaceAll(s, "-", "")
}

// LaunchGame launches Minecraft with the given configuration.
//
// The process is detached into its own process group so it survives the
// launcher (Wails) process exiting. stdout/stderr are streamed to a log file
// under <gameDir>/logs and the live file path is returned alongside the PID
// so the frontend can tail it.
//
// ADR-0004: when logCallback is non-nil, every line the game process writes
// to stdout/stderr is also forwarded to it (source is "stdout" or "stderr").
// The Wails binding supplies a callback that re-emits each line as a
// "launcher:log" event so the UI can render live launch logs without any
// HTTP polling.
func (l *LauncherService) LaunchGame(config models.LauncherConfig, version *models.MinecraftVersion, account *models.MinecraftAccount, logCallback func(source, line string)) *models.ApiResponse {
	return l.launchGame(LaunchTrace{}, config, version, account, logCallback, BedWarsLaunch{})
}

// LaunchGameTraced is LaunchGame for a launch attempt the binding already
// opened a diagnostic record for (spec 0012 §8): the process, the request and
// the instance are then correlated by trace.ID.
func (l *LauncherService) LaunchGameTraced(trace LaunchTrace, config models.LauncherConfig, version *models.MinecraftVersion, account *models.MinecraftAccount, logCallback func(source, line string)) *models.ApiResponse {
	return l.launchGame(trace, config, version, account, logCallback, BedWarsLaunch{})
}

func (l *LauncherService) LaunchBedWarsGame(config models.LauncherConfig, version *models.MinecraftVersion, account *models.MinecraftAccount, logCallback func(source, line string), match BedWarsLaunch) *models.ApiResponse {
	return l.launchGame(LaunchTrace{}, config, version, account, logCallback, match)
}

// LaunchBedWarsGameTraced is LaunchBedWarsGame with a caller-supplied launch
// trace. Managed BedWars process handling is unchanged.
func (l *LauncherService) LaunchBedWarsGameTraced(trace LaunchTrace, config models.LauncherConfig, version *models.MinecraftVersion, account *models.MinecraftAccount, logCallback func(source, line string), match BedWarsLaunch) *models.ApiResponse {
	return l.launchGame(trace, config, version, account, logCallback, match)
}

func (l *LauncherService) launchGame(trace LaunchTrace, config models.LauncherConfig, version *models.MinecraftVersion, account *models.MinecraftAccount, logCallback func(source, line string), match BedWarsLaunch) *models.ApiResponse {
	gameDir := config.GameDir
	if gameDir == "" {
		gameDir = l.ResolveGameDir()
	}
	if trace.ID == "" {
		trace = l.StartLaunch(versionIDOf(version), loaderLabelOf(version), gameDir)
	}
	if account != nil {
		// Values to scrub out of any reason string; never recorded themselves.
		trace.Secrets = append(trace.Secrets, account.AccessToken, account.ClientToken)
	}
	if trace.VersionID == "" {
		trace.VersionID = versionIDOf(version)
	}
	if label := loaderLabelOf(version); label != "" {
		trace.Loader = label
	}
	trace.Loader = normalizeLoader(trace.Loader)
	// fail is the single exit door for everything before the process exists:
	// the diagnostic names the real stage and a readable reason, and never an
	// exit code.
	fail := func(stage string, err error) *models.ApiResponse {
		l.FailLaunch(trace, stage, err.Error())
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	// HRPAuth sessions only authenticate in-game through authlib-injector;
	// default to the agent bundled in the binary (ADR-0009) unless an
	// explicit jar is configured. Extraction failure aborts the launch —
	// without the agent the game could never join an online server.
	// Offline snapshot launches start an ephemeral loopback Yggdrasil server
	// that serves only the verified presentation data and random local
	// tokens. It is closed when the process exits or the launch fails.
	var offline *offlineYggdrasil
	if config.OfflineSnapshot != nil {
		if account == nil {
			return fail(LaunchStagePreparing, errors.New("offline snapshot requires an account"))
		}
		var offlineErr error
		offline, offlineErr = startOfflineYggdrasil(*config.OfflineSnapshot)
		if offlineErr != nil {
			return fail(LaunchStagePreparing, fmt.Errorf("offline snapshot: %w", offlineErr))
		}
		copied := *account
		copied.Username = config.OfflineSnapshot.Name
		copied.UUID = config.OfflineSnapshot.ProfileID
		copied.AccessToken = offline.Token()
		copied.ClientToken = offline.Client()
		copied.AuthType = "hrpauth"
		account = &copied
		config.AuthlibServerURL = offline.URL()
		config.AuthlibMetaJSON = offline.MetaJSON()
		trace.Secrets = append(trace.Secrets, copied.AccessToken, copied.ClientToken)
	}
	defer func() {
		if offline != nil {
			offline.Close()
		}
	}()

	if account != nil && IsHRPAuthAccount(account.AuthType) && config.AuthlibJar == "" {
		jarPath, err := EnsureAuthlibInjectorJar()
		if err != nil {
			return fail(LaunchStagePreparing, fmt.Errorf("authlib-injector: %w", err))
		}
		config.AuthlibJar = jarPath
	}

	args, err := l.BuildLaunchCommand(config, version, account)
	if err != nil {
		return fail(LaunchStagePreparing, err)
	}

	logsDir := filepath.Join(gameDir, "logs")
	if err := os.MkdirAll(logsDir, 0755); err != nil {
		return fail(LaunchStagePreparing, fmt.Errorf("create logs dir: %w", err))
	}
	logPath := filepath.Join(logsDir, fmt.Sprintf("launcher-%s.log", time.Now().Format("20060102-150405")))
	logFile, err := os.Create(logPath)
	if err != nil {
		return fail(LaunchStagePreparing, fmt.Errorf("create log file: %w", err))
	}

	// The launch argv contains the session access token, so it is never written
	// to disk (spec 0012 §8, NO-LOG-CREDENTIALS). The log carries the sanitized
	// launch facts instead; the game itself still receives every argument.
	fmt.Fprintf(logFile, "# Minecraft launch\n# %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(logFile, "# launch_id: %s\n# version: %s\n# loader: %s\n# java: %s\n# game_dir: %s\n# memory: %d-%d MB\n# window: %dx%d\n",
		trace.ID, trace.VersionID, trace.Loader, config.JavaPath, gameDir,
		config.MinMemory, config.MaxMemory, config.GameWidth, config.GameHeight)
	fmt.Fprintf(logFile, "# command: %d arguments (not recorded: they contain the session token)\n\n", len(args))

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = gameDir

	// Detach the process so it keeps running when the launcher exits.
	// configureDetachedProcess is implemented per-platform in:
	//   - mc_services_unix.go    (Linux / macOS)
	//   - mc_services_windows.go (Windows)
	configureDetachedProcess(cmd)

	// failOpen is fail for the paths where the log file is already created.
	failOpen := func(stage string, err error) *models.ApiResponse {
		logFile.Close()
		return fail(stage, err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return failOpen(LaunchStagePreparing, fmt.Errorf("stdout pipe: %w", err))
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return failOpen(LaunchStagePreparing, fmt.Errorf("stderr pipe: %w", err))
	}

	var tracked *bedWarsProcess
	var accountKey string
	if match.GroupID != 0 {
		accountKey = strings.ToLower(strings.ReplaceAll(account.UUID, "-", ""))
		targets := bedWarsTargetAddresses(config.JoinServer)
		l.bedWarsMu.Lock()
		defer l.bedWarsMu.Unlock()
		if err := l.prepareBedWarsProcess(accountKey, match); err != nil {
			return failOpen(LaunchStagePreparing, err)
		}
		if !match.Expires.After(time.Now()) {
			return failOpen(LaunchStagePreparing, errors.New("the BedWars join request expired; use rejoin in again"))
		}
		tracked = &bedWarsProcess{
			done: make(chan struct{}), targets: targets, port: config.JoinPort, groupID: match.GroupID,
		}
	}

	if match.SessionActive != nil && !match.SessionActive() {
		return failOpen(LaunchStagePreparing, errors.New("MatchCore Arena session disconnected"))
	}
	if err := cmd.Start(); err != nil {
		return failOpen(LaunchStageStartFailed, fmt.Errorf("start game: %w", err))
	}
	if tracked != nil {
		tracked.process = cmd.Process
		if l.bedWarsGames == nil {
			l.bedWarsGames = make(map[string]*bedWarsProcess)
		}
		l.bedWarsGames[accountKey] = tracked
		go l.watchBedWarsConnection(tracked)
	}
	l.registerRun(RunInfo{
		LaunchID: trace.ID, VersionID: trace.VersionID, GameDir: gameDir,
		PID: cmd.Process.Pid, StartedAt: time.Now(),
	})
	ownedOffline := offline
	offline = nil

	// Stream game output into the log file in the background. When a
	// logCallback is supplied (ADR-0004 Wails binding path) each complete
	// line is additionally forwarded so the UI can render live launch logs.
	// Both streamers must finish before the trailing marker is written and
	// the file is closed, otherwise the stdout goroutine could race the
	// close.
	go func() {
		defer logFile.Close()
		if ownedOffline != nil {
			defer ownedOffline.Close()
		}
		stdoutDone := make(chan struct{})
		go func() {
			streamLines(logFile, stdout, "stdout", logCallback, trace.Secrets...)
			close(stdoutDone)
		}()
		streamLines(logFile, stderr, "stderr", logCallback, trace.Secrets...)
		<-stdoutDone
		// The single Wait for this process stays on this line (spec 0012 §8):
		// its return value is the only exit status the diagnostic reads, and no
		// second waiter or blocking collect is introduced.
		waitErr := cmd.Wait()
		if tracked != nil {
			close(tracked.done)
			l.bedWarsMu.Lock()
			if l.bedWarsGames[accountKey] == tracked {
				delete(l.bedWarsGames, accountKey)
			}
			l.bedWarsMu.Unlock()
		}
		l.finishRun(trace.ID)
		exit := classifyExit(waitErr)
		fmt.Fprintf(logFile, "\n# Process exited (%s)\n", exit.text)
		l.FinishLaunch(trace, waitErr)
	}()

	data := map[string]interface{}{
		"pid":       cmd.Process.Pid,
		"log_path":  logPath,
		"launch_id": trace.ID,
	}
	if ownedOffline != nil {
		data["offline_snapshot"] = true
	}
	return &models.ApiResponse{Success: true, Data: data}
}

// streamLines copies r into w and forwards each complete line to logCallback
// labelled with source ("stdout" or "stderr"). Used by LaunchGame to feed the
// live launch-log event stream (ADR-0004).
func streamLines(w io.Writer, r io.Reader, source string, logCallback func(source, line string), secrets ...string) {
	scanner := bufio.NewScanner(r)
	// Give the scanner headroom beyond the default 64 KiB token limit; game
	// output occasionally contains very long lines.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := redactCredentialValues(scanner.Text(), secrets...)
		fmt.Fprintln(w, line)
		if logCallback != nil {
			logCallback(source, line)
		}
	}
}

// ==================== Launcher Config Persistence ====================

// loadLauncherSettings reads all `settings` rows into a key→value map. Used by
// GetLauncherConfig to layer persisted user preferences over the defaults.
// Errors are intentionally swallowed (treated as empty) so a missing or
// corrupt settings table still returns a usable config.
func loadLauncherSettings() (map[string]string, error) {
	settingsRepo := repository.NewSettingRepository()
	all, err := settingsRepo.GetAll()
	if err != nil {
		return map[string]string{}, err
	}
	out := make(map[string]string, len(all))
	for _, s := range all {
		out[s.Key] = s.Value
	}
	return out, nil
}

// saveLauncherSetting writes a single key/value to the settings table. The
// value is formatted using fmt.Sprintf("%v", value) so callers can pass int or
// string interchangeably.
func saveLauncherSetting(key string, value interface{}, settingType, description string) error {
	settingsRepo := repository.NewSettingRepository()
	return settingsRepo.Set(key, fmt.Sprintf("%v", value), settingType, description)
}

// parseIntSetting converts a persisted setting value to int. Falls back to the
// provided default when the value is empty, missing, or not a valid integer.
func parseIntSetting(value string, defaultValue int) int {
	if value == "" {
		return defaultValue
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return defaultValue
	}
	return n
}
