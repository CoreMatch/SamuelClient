package services

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// The download primitives have to say what happened to every file they reached a
// decision about (spec 0012 §7 E1.2): "the stage succeeded" hides fetched bytes,
// already-good bytes and bytes nobody could vouch for.

// receiptLog collects the action recorded for each path, last decision winning,
// the way the download centre stores them.
type receiptLog struct {
	mu      sync.Mutex
	actions map[string]ArtifactAction
}

func newReceiptLog() *receiptLog {
	return &receiptLog{actions: map[string]ArtifactAction{}}
}

func (l *receiptLog) context() context.Context {
	return WithArtifactReceipts(context.Background(), func(r ArtifactReceipt) {
		if r.Path == "" {
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		l.actions[r.Path] = r.Action
	})
}

func (l *receiptLog) action(path string) ArtifactAction {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.actions[path]
}

func (l *receiptLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.actions)
}

// countedServer serves the given bodies and counts requests per route, so a
// receipt claiming "cached" can be checked against the network being untouched.
func countedServer(t *testing.T, bodies map[string]string) (*httptest.Server, func(route string) int) {
	t.Helper()
	var mu sync.Mutex
	seen := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		seen[r.URL.Path]++
		mu.Unlock()
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	count := func(route string) int {
		mu.Lock()
		defer mu.Unlock()
		return seen[route]
	}
	return srv, count
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestLibraryReceiptsNameEachFileDecision(t *testing.T) {
	const (
		freshBody  = "brand-new-library-bytes"
		cachedBody = "already-installed-bytes"
		badBody    = "corrupt-on-disk-bytes"
		rawBody    = "library-without-manifest-measure"
	)
	srv, count := countedServer(t, map[string]string{
		"/fresh":  freshBody,
		"/cached": cachedBody,
		"/bad":    badBody,
		"/raw":    rawBody,
	})

	libsDir := t.TempDir()
	libraryPath := func(name string) string {
		return filepath.Join(libsDir, "com", "example", name, "1.0", name+"-1.0.jar")
	}
	writeFile(t, libraryPath("cached"), cachedBody)
	// Same length, different bytes: only the hash can prove this one is wrong.
	writeFile(t, libraryPath("bad"), "x"+badBody[1:])
	writeFile(t, libraryPath("raw"), rawBody)

	libs := []BMCLLibrary{
		{Name: "com.example:fresh:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			URL: srv.URL + "/fresh", SHA1: wantSHA1(freshBody), Size: int64(len(freshBody))}}},
		{Name: "com.example:cached:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			URL: srv.URL + "/cached", SHA1: wantSHA1(cachedBody), Size: int64(len(cachedBody))}}},
		{Name: "com.example:bad:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			URL: srv.URL + "/bad", SHA1: wantSHA1(badBody), Size: int64(len(badBody))}}},
		// The recipe gives nothing to check this file against.
		{Name: "com.example:raw:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			URL: srv.URL + "/raw"}}},
	}

	log := newReceiptLog()
	if res := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadLibrariesVerified(log.context(), libs, libsDir, nil); !res.Success {
		t.Fatalf("DownloadLibrariesVerified failed: %s", res.Error)
	}

	want := map[string]ArtifactAction{
		libraryPath("fresh"):  ArtifactDownloaded,
		libraryPath("cached"): ArtifactCached,
		libraryPath("bad"):    ArtifactReplaced,
		libraryPath("raw"):    ArtifactUnverifiable,
	}
	if log.count() != len(want) {
		t.Fatalf("receipts = %d, want one per library", log.count())
	}
	for path, action := range want {
		if got := log.action(path); got != action {
			t.Errorf("receipt for %s = %q, want %q", filepath.Base(path), got, action)
		}
	}
	// The receipts must match the bytes that actually moved.
	if n := count("/cached"); n != 0 {
		t.Errorf("cached library fetched %d times, want 0", n)
	}
	if n := count("/raw"); n != 0 {
		t.Errorf("unverifiable library fetched %d times, want 0 (it is on disk)", n)
	}
	if n := count("/bad"); n != 1 {
		t.Errorf("corrupt library fetched %d times, want 1", n)
	}
	if data, err := os.ReadFile(libraryPath("bad")); err != nil || string(data) != badBody {
		t.Errorf("corrupt library was not replaced: %q %v", data, err)
	}
}

func TestAssetReceiptsDistinguishDownloadedCachedAndReplaced(t *testing.T) {
	contents := map[string]string{
		"missing":   "fetched-bytes",
		"intact":    "already-on-disk",
		"truncated": "a-complete-object",
	}
	type object struct {
		Hash string `json:"hash"`
		Size int64  `json:"size"`
	}
	index := struct {
		Objects map[string]object `json:"objects"`
	}{Objects: map[string]object{}}
	routes := map[string]string{}
	for name, content := range contents {
		index.Objects[name] = object{Hash: wantSHA1(content), Size: int64(len(content))}
		routes["/assets/"+wantSHA1(content)[:2]+"/"+wantSHA1(content)] = content
	}
	encoded, err := json.Marshal(index)
	if err != nil {
		t.Fatalf("encode asset index: %v", err)
	}
	routes["/v1/assets/index.json"] = string(encoded)
	srv, _ := countedServer(t, routes)

	assetsDir := t.TempDir()
	objectPath := func(content string) string {
		hash := wantSHA1(content)
		return filepath.Join(assetsDir, "objects", hash[:2], hash)
	}
	writeFile(t, objectPath(contents["intact"]), contents["intact"])
	writeFile(t, objectPath(contents["truncated"]), "a-comp")

	log := newReceiptLog()
	result := NewBMCLAPIServiceWithBaseURL(srv.URL).DownloadAssets(log.context(),
		&BMCLAssetIndex{ID: "5", URL: "https://piston-meta.mojang.com/v1/assets/index.json"}, assetsDir, nil)
	if !result.Success {
		t.Fatalf("DownloadAssets failed: %s", result.Error)
	}

	if got := log.action(objectPath(contents["missing"])); got != ArtifactDownloaded {
		t.Errorf("missing object action = %q, want %q", got, ArtifactDownloaded)
	}
	if got := log.action(objectPath(contents["intact"])); got != ArtifactCached {
		t.Errorf("intact object action = %q, want %q", got, ArtifactCached)
	}
	if got := log.action(objectPath(contents["truncated"])); got != ArtifactReplaced {
		t.Errorf("truncated object action = %q, want %q", got, ArtifactReplaced)
	}
	if log.count() != len(contents) {
		t.Errorf("receipts = %d, want one per object", log.count())
	}
	if data, err := os.ReadFile(objectPath(contents["truncated"])); err != nil || string(data) != contents["truncated"] {
		t.Errorf("truncated object was not repaired: %q %v", data, err)
	}
}

// A task that starts a sub-task must not silence the outer recorder, and a
// context with no listener must simply drop the receipt.
func TestWithArtifactReceiptsNestsAndIgnoresMissingRecorder(t *testing.T) {
	var outer, inner []ArtifactAction
	ctx := WithArtifactReceipts(context.Background(), func(r ArtifactReceipt) { outer = append(outer, r.Action) })
	ctx = WithArtifactReceipts(ctx, func(r ArtifactReceipt) { inner = append(inner, r.Action) })
	recordArtifact(ctx, ArtifactReceipt{Path: "/tmp/a", Action: ArtifactDownloaded})
	recordArtifact(context.Background(), ArtifactReceipt{Path: "/tmp/a", Action: ArtifactDownloaded})
	if len(outer) != 1 || len(inner) != 1 {
		t.Fatalf("outer = %v, inner = %v, want one receipt in each recorder", outer, inner)
	}
	if got := WithArtifactReceipts(ctx, nil); got != ctx {
		t.Error("a nil recorder must not wrap the context")
	}
}
