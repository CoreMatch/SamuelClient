package services

// 补全文件 acceptance (spec 0012 §7.5):
//   E3 — correct length but wrong hash, a 404 source and a corrupt existing jar:
//        every successful replacement happens exactly once and a failed refetch
//        never truncates the bytes that were already on disk.
//   E4 — no recorded hash, a locked or read-only target (Windows semantics
//        simulated through the publish seam), zero actions, missing managed
//        items and the protection of content the player touched.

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
	"strings"
	"sync"
	"testing"
)

// Authoritative bytes. Each one is the only body the fake source serves for its
// artifact, and the recipe pins a real 40-char SHA-1 over it, which is what gives
// the repair plan the authority to judge the disk.
const (
	repairJarBody    = "authoritative-client-jar"
	repairEditedBody = "library-the-player-never-touched"
	repairLostBody   = "library-the-mirror-no-longer-has"
	repairFreshBody  = "brand-new-library-jar"
	repairNatBody    = "natives-artifact-jar"
	repairAssetOne   = "one"
	repairAssetTwo   = "two"
)

// The recipe refers to the official hosts; rewriteGameURL folds them onto the test
// server, so the routes below are what the fake source must actually serve.
const (
	repairJarURL      = "https://piston-data.mojang.com/v1/objects/c1/client.jar"
	repairJarRoute    = "/v1/objects/c1/client.jar"
	repairIndexURL    = "https://piston-meta.mojang.com/v1/assets/5.json"
	repairIndexRoute  = "/v1/assets/5.json"
	repairEditedURL   = "https://libraries.minecraft.net/com/example/edited/1.0/edited-1.0.jar"
	repairEditedRoute = "/maven/com/example/edited/1.0/edited-1.0.jar"
	repairLostURL     = "https://libraries.minecraft.net/com/example/lost/1.0/lost-1.0.jar"
	repairLostRoute   = "/maven/com/example/lost/1.0/lost-1.0.jar"
	repairFreshURL    = "https://libraries.minecraft.net/com/example/fresh/1.0/fresh-1.0.jar"
	repairFreshRoute  = "/maven/com/example/fresh/1.0/fresh-1.0.jar"
	repairNatURL      = "https://libraries.minecraft.net/com/example/nat/1.0/nat-1.0.jar"
	repairNatRoute    = "/maven/com/example/nat/1.0/nat-1.0.jar"

	repairJarRel        = "versions/1.99/1.99.jar"
	repairEditedRel     = "libraries/com/example/edited/1.0/edited-1.0.jar"
	repairLostRel       = "libraries/com/example/lost/1.0/lost-1.0.jar"
	repairFreshRel      = "libraries/com/example/fresh/1.0/fresh-1.0.jar"
	repairNatRel        = "libraries/com/example/nat/1.0/nat-1.0.jar"
	repairNativesRel    = "versions/1.99/natives"
	repairNativesFile   = "versions/1.99/natives/libfoo.so"
	repairUserSaveRel   = "saves/world/level.dat"
	repairUnknownRel    = "screenshots/last.png"
	repairUnpinnedRel   = "libraries/com/example/homebrew/1.0/homebrew-1.0.jar"
	repairUnpinnedURL   = "https://libraries.minecraft.net/com/example/homebrew/1.0/homebrew-1.0.jar"
	repairUnpinnedRoute = "/maven/com/example/homebrew/1.0/homebrew-1.0.jar"
)

// Per-platform natives classifier and the content-addressed asset names.
var (
	repairZipRoute = fmt.Sprintf("/maven/com/example/nat/1.0/nat-1.0-%s.jar", nativesClassifier())
	repairZipURL   = fmt.Sprintf("https://libraries.minecraft.net/com/example/nat/1.0/nat-1.0-%s.jar", nativesClassifier())

	repairClassifier   = nativesClassifier()
	repairAssetOneHash = wantSHA1(repairAssetOne)
	repairAssetTwoHash = wantSHA1(repairAssetTwo)
)

func assetRoute(hash string) string {
	return "/assets/" + hash[:2] + "/" + hash
}

func assetRel(hash string) string {
	return "assets/objects/" + hash[:2] + "/" + hash
}

// repairRoute is one answer the fake source gives.
type repairRoute struct {
	body   string
	status int
}

// repairFixture is an instance root plus a fake download centre that carries the
// authoritative bytes for every artifact the installed recipe pins. Request counts
// come from the shared recordingMux, which is what lets the tests prove that a
// replacement is attempted exactly once.
type repairFixture struct {
	t       *testing.T
	routes  map[string]repairRoute
	recipe  BMCLVersionJSON
	rec     *recordingMux
	srv     *httptest.Server
	svc     *BMCLAPIService
	gameDir string
}

func newRepairFixture(t *testing.T) *repairFixture {
	t.Helper()
	natives := string(nativeZipFixture(t))
	f := &repairFixture{t: t, gameDir: t.TempDir(), routes: map[string]repairRoute{
		repairJarRoute:                 {body: repairJarBody},
		repairEditedRoute:              {body: repairEditedBody},
		repairFreshRoute:               {body: repairFreshBody},
		repairNatRoute:                 {body: repairNatBody},
		repairZipRoute:                 {body: natives},
		repairIndexRoute:               {body: repairAssetIndex()},
		assetRoute(repairAssetOneHash): {body: repairAssetOne},
		assetRoute(repairAssetTwoHash): {body: repairAssetTwo},
	}}
	f.recipe = BMCLVersionJSON{
		ID:        testVersionID,
		Assets:    "5",
		MainClass: "net.minecraft.client.main.Main",
		Type:      "release",
		AssetIndex: BMCLAssetIndex{ID: "5", URL: repairIndexURL,
			SHA1: wantSHA1(repairAssetIndex()), Size: int64(len(repairAssetIndex()))},
		Downloads: map[string]BMCLDownload{"client": {
			URL: repairJarURL, SHA1: wantSHA1(repairJarBody), Size: int64(len(repairJarBody))}},
		Libraries: []BMCLLibrary{
			{Name: "com.example:edited:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
				Path: "com/example/edited/1.0/edited-1.0.jar", URL: repairEditedURL,
				SHA1: wantSHA1(repairEditedBody), Size: int64(len(repairEditedBody))}}},
			{Name: "com.example:lost:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
				Path: "com/example/lost/1.0/lost-1.0.jar", URL: repairLostURL,
				SHA1: wantSHA1(repairLostBody), Size: int64(len(repairLostBody))}}},
			{Name: "com.example:fresh:1.0", Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
				Path: "com/example/fresh/1.0/fresh-1.0.jar", URL: repairFreshURL,
				SHA1: wantSHA1(repairFreshBody), Size: int64(len(repairFreshBody))}}},
			{Name: "com.example:nat:1.0", Downloads: BMCLLibraryDownloads{
				Artifact: BMCLArtifact{Path: "com/example/nat/1.0/nat-1.0.jar", URL: repairNatURL,
					SHA1: wantSHA1(repairNatBody), Size: int64(len(repairNatBody))},
				Classifiers: map[string]BMCLArtifact{nativesClassifier(): {
					Path: fmt.Sprintf("com/example/nat/1.0/nat-1.0-%s.jar", nativesClassifier()),
					URL:  repairZipURL, SHA1: wantSHA1(natives), Size: int64(len(natives))}}}},
		},
	}
	// The mirror no longer carries this one at all.
	f.reject(repairLostRoute, http.StatusNotFound)
	return f
}

// repairAssetIndex is the content-addressed object map the recipe points at.
func repairAssetIndex() string {
	return fmt.Sprintf(`{"objects":{"minecraft/sounds/one.ogg":{"hash":%q,"size":%d},`+
		`"minecraft/sounds/two.ogg":{"hash":%q,"size":%d}}}`,
		repairAssetOneHash, len(repairAssetOne), repairAssetTwoHash, len(repairAssetTwo))
}

func (f *repairFixture) reject(path string, status int) {
	f.routes[path] = repairRoute{status: status}
}

func (f *repairFixture) serve(path, body string) {
	f.routes[path] = repairRoute{body: body}
}

// start brings the fake source up and installs the recipe on disk, exactly as an
// earlier install would have left it.
func (f *repairFixture) start() {
	f.t.Helper()
	f.rec = newRecordingMux()
	for path, route := range f.routes {
		f.rec.Handle(path, func(w http.ResponseWriter, r *http.Request) {
			if route.status != 0 && route.status != http.StatusOK {
				w.WriteHeader(route.status)
				return
			}
			io.WriteString(w, route.body)
		})
	}
	f.srv = f.rec.server()
	f.t.Cleanup(f.srv.Close)
	f.svc = NewBMCLAPIServiceWithBaseURL(f.srv.URL)
	writeVersionJSON(f.t, f.gameDir, testVersionID, string(f.json(f.recipe)))
}

func (f *repairFixture) json(v interface{}) []byte {
	f.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		f.t.Fatalf("marshal fixture: %v", err)
	}
	return raw
}

// hits counts the requests the fake source saw for one path.
func (f *repairFixture) hits(path string) int {
	n := 0
	for _, p := range f.rec.recorded() {
		if p == path {
			n++
		}
	}
	return n
}

func (f *repairFixture) write(rel, body string) {
	f.t.Helper()
	full := filepath.Join(f.gameDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		f.t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(body), 0644); err != nil {
		f.t.Fatalf("write %s: %v", rel, err)
	}
}

func (f *repairFixture) read(rel string) string {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.gameDir, filepath.FromSlash(rel)))
	if err != nil {
		f.t.Fatalf("read %s: %v", rel, err)
	}
	return string(raw)
}

// corrupt puts a file on disk that has the exact length the recipe records but
// different bytes, which is the case a size-only check would wave through.
func (f *repairFixture) corrupt(rel, authoritative string) string {
	f.t.Helper()
	bad := sameLengthAs(authoritative, "corrupt")
	f.write(rel, bad)
	return bad
}

// seedIntact fills the instance the way a successful install would, leaving only
// the caller's deliberate damage on top.
func (f *repairFixture) seedIntact() {
	f.t.Helper()
	f.write(repairJarRel, repairJarBody)
	f.write(repairEditedRel, repairEditedBody)
	f.write(repairLostRel, repairLostBody)
	f.write(repairFreshRel, repairFreshBody)
	f.write(repairNatRel, repairNatBody)
	f.write(repairNativesFile, "native-bytes")
	f.write(assetRel(repairAssetOneHash), repairAssetOne)
	f.write(assetRel(repairAssetTwoHash), repairAssetTwo)
}

// collectStages records the stage names a run reports, in order.
type collectStages struct {
	mu     sync.Mutex
	stages []string
}

func (c *collectStages) progress(stage, name string, downloaded, total int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stages = append(c.stages, stage)
}

func (c *collectStages) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.stages...)
}

// sameLengthAs returns a payload exactly as long as body but holding other bytes.
func sameLengthAs(body, seed string) string {
	if len(seed) > len(body) {
		seed = seed[:len(body)]
	}
	return seed + strings.Repeat("!", len(body)-len(seed))
}

// assertNoStaging walks the instance root for staging files left behind.
func assertNoStaging(t *testing.T, root string) {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), ".samuel-dl-") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk instance root: %v", err)
	}
	if len(found) != 0 {
		t.Errorf("staging files survived the repair run: %v", found)
	}
}

// wantItem asserts the verdict the plan reached for one instance-relative path.
func wantItem(t *testing.T, plan *RepairPlan, rel, state, action string) *RepairItem {
	t.Helper()
	for i := range plan.Items {
		if plan.Items[i].RelPath != rel {
			continue
		}
		if plan.Items[i].State != state {
			t.Errorf("%s state = %q, want %q", rel, plan.Items[i].State, state)
		}
		if plan.Items[i].Action != action {
			t.Errorf("%s action = %q, want %q", rel, plan.Items[i].Action, action)
		}
		return &plan.Items[i]
	}
	t.Errorf("plan carries no item for %s (items: %v)", rel, plan.Items)
	return nil
}

// E3 §7.5: the plan must call a same-length-different-bytes artifact a hash
// mismatch (never "ok"), and the run must fetch each replacement exactly once.
func TestInstanceRepairE3ReplacesEachCorruptArtifactOnce(t *testing.T) {
	f := newRepairFixture(t)
	f.start()

	// Corrupt, but only the hash can tell: identical length for jar and library.
	f.corrupt(repairJarRel, repairJarBody)
	f.corrupt(repairEditedRel, repairEditedBody)
	// An existing library whose source is gone: right length, wrong bytes, 404.
	lostOnDisk := f.corrupt(repairLostRel, repairLostBody)
	// An asset object sitting under the correct content-addressed name but
	// holding other bytes.
	f.corrupt(assetRel(repairAssetTwoHash), repairAssetTwo)
	// Player content no repair may touch.
	f.write(repairUserSaveRel, "player-progress")
	f.write(repairUnknownRel, "a screenshot")

	plan, err := f.svc.PlanInstanceRepair(context.Background(), f.gameDir, testVersionID)
	if err != nil {
		t.Fatalf("PlanInstanceRepair: %v", err)
	}
	wantItem(t, plan, repairJarRel, RepairStateHashMismatch, RepairActionReplace)
	wantItem(t, plan, repairEditedRel, RepairStateHashMismatch, RepairActionReplace)
	wantItem(t, plan, repairLostRel, RepairStateHashMismatch, RepairActionReplace)
	wantItem(t, plan, assetRel(repairAssetTwoHash), RepairStateHashMismatch, RepairActionReplace)
	wantItem(t, plan, assetRel(repairAssetOneHash), RepairStateMissing, RepairActionDownload)
	wantItem(t, plan, repairFreshRel, RepairStateMissing, RepairActionDownload)
	wantItem(t, plan, repairNatRel, RepairStateMissing, RepairActionDownload)
	wantItem(t, plan, repairNativesRel, RepairStateMissing, RepairActionDownload)
	if plan.Counts.SizeMismatch != 0 {
		t.Errorf("size_mismatch = %d, want 0: the injected damage keeps the recorded length", plan.Counts.SizeMismatch)
	}
	if plan.Counts.HashMismatch != 4 || plan.Counts.Missing != 4 || plan.Counts.Actions != 8 {
		t.Errorf("counts = %+v, want 4 hash mismatches, 4 missing, 8 actions", plan.Counts)
	}

	stages := &collectStages{}
	report, err := f.svc.RepairInstanceFiles(context.Background(), f.gameDir, testVersionID, stages.progress)
	if err != nil {
		t.Fatalf("RepairInstanceFiles: %v", err)
	}
	if report.Message != RepairMessagePartial {
		t.Errorf("message = %q, want %q because the 404 library could not be refilled", report.Message, RepairMessagePartial)
	}
	if report.Summary.Replaced != 3 || report.Summary.Downloaded != 4 || report.Summary.Failed != 1 {
		t.Errorf("summary = %+v, want 3 replaced, 4 downloaded, 1 failed", report.Summary)
	}
	if !strings.Contains(strings.Join(report.Failures, "|"), repairLostRel+" is still "+RepairStateHashMismatch) {
		t.Errorf("failures = %v, want them to name the 404 library as still corrupt", report.Failures)
	}

	// A successful replacement happens exactly once: no stage re-fetches an
	// artifact another stage already published.
	for _, route := range []string{repairJarRoute, repairEditedRoute, repairFreshRoute,
		repairNatRoute, repairZipRoute, assetRoute(repairAssetOneHash), assetRoute(repairAssetTwoHash)} {
		if n := f.hits(route); n != 1 {
			t.Errorf("fake source saw %s %d times, want exactly 1", route, n)
		}
	}
	if n := f.hits(repairLostRoute); n != 1 {
		t.Errorf("the 404 source was retried %d times, want 1 attempt", n)
	}

	// The repaired artifacts now carry the authoritative bytes.
	for rel, want := range map[string]string{
		repairJarRel:                 repairJarBody,
		repairEditedRel:              repairEditedBody,
		repairFreshRel:               repairFreshBody,
		repairNatRel:                 repairNatBody,
		assetRel(repairAssetOneHash): repairAssetOne,
		assetRel(repairAssetTwoHash): repairAssetTwo,
	} {
		if got := f.read(rel); got != want {
			t.Errorf("%s = %q after the repair, want the authoritative bytes", rel, got)
		}
	}
	if !regularFileExists(t, f.gameDir, repairNativesFile) {
		t.Error("the natives directory was not refilled from the verified archive")
	}

	// E3 also demands that a failure leaves the old bytes exactly as they were:
	// the 404 must not truncate or delete the library it could not replace.
	if got := f.read(repairLostRel); got != lostOnDisk {
		t.Errorf("the 404 library was rewritten: %q, want the original bytes %q", got, lostOnDisk)
	}
	if got := f.read(repairUserSaveRel); got != "player-progress" {
		t.Errorf("player save changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.gameDir, filepath.FromSlash(repairUnknownRel))); err != nil {
		t.Errorf("an unknown file was removed by the repair: %v", err)
	}
	assertNoStaging(t, f.gameDir)

	// The stages a run reports are the ones the queue labels.
	seen := map[string]bool{}
	for _, s := range stages.seen() {
		seen[s] = true
	}
	for _, want := range []string{"jar", "library", "native", "asset"} {
		if !seen[want] {
			t.Errorf("progress never reported stage %q (stages: %v)", want, stages.seen())
		}
	}
}

func regularFileExists(t *testing.T, root, rel string) bool {
	t.Helper()
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil && info.Mode().IsRegular()
}

// E3 §7.5: a loader or pack profile inherits its client jar from the parent
// version, so the repair must judge and refill the inherited path rather than
// fetching a second jar under the profile id.
func TestInstanceRepairE3FollowsInheritsFromForTheJar(t *testing.T) {
	f := newRepairFixture(t)
	parent := "1.20.1"
	f.recipe.ID = testVersionID
	f.recipe.InheritsFrom = parent
	// The parent's own recipe carries the client download and the asset index.
	writeVersionJSON(t, f.gameDir, parent, string(f.json(BMCLVersionJSON{
		ID: parent, MainClass: "net.minecraft.client.main.Main", Assets: "5",
		AssetIndex: f.recipe.AssetIndex, Downloads: f.recipe.Downloads, Type: "release",
	})))
	f.recipe.Downloads = nil
	f.recipe.AssetIndex = BMCLAssetIndex{}
	f.start()

	// The inherited jar exists and is corrupt; nothing sits under the profile id.
	f.corrupt("versions/"+parent+"/"+parent+".jar", repairJarBody)

	plan, err := f.svc.PlanInstanceRepair(context.Background(), f.gameDir, testVersionID)
	if err != nil {
		t.Fatalf("PlanInstanceRepair: %v", err)
	}
	wantItem(t, plan, "versions/"+parent+"/"+parent+".jar", RepairStateHashMismatch, RepairActionReplace)
	for _, item := range plan.Items {
		if strings.Contains(item.RelPath, testVersionID) {
			t.Errorf("plan expects a duplicate artifact under the profile id: %s", item.RelPath)
		}
	}

	if _, err := f.svc.RepairInstanceFiles(context.Background(), f.gameDir, testVersionID, nil); err != nil {
		t.Fatalf("RepairInstanceFiles: %v", err)
	}
	if n := f.hits(repairJarRoute); n != 1 {
		t.Errorf("the inherited jar was fetched %d times, want exactly 1", n)
	}
	if got := f.read("versions/" + parent + "/" + parent + ".jar"); got != repairJarBody {
		t.Errorf("inherited jar = %q, want the authoritative bytes", got)
	}
	if _, err := os.Stat(filepath.Join(f.gameDir, "versions", testVersionID, testVersionID+".jar")); !os.IsNotExist(err) {
		t.Error("the repair published a second jar under the profile id")
	}
}

// E4 §7.5: with no recorded hash there is no authority to judge existing bytes,
// so the plan reports unverifiable and preserves the file even when its length
// disagrees with the recipe. A gap the recipe can still name is fillable.
func TestInstanceRepairE4WithoutARecordedHashNothingIsDeclaredCorrupt(t *testing.T) {
	f := newRepairFixture(t)
	// The recipe pins a length but no hash for the jar and for one library, and
	// names no source at all for another library.
	f.recipe.Downloads["client"] = BMCLDownload{URL: repairJarURL, Size: int64(len(repairJarBody))}
	f.recipe.Libraries = append(f.recipe.Libraries, BMCLLibrary{
		Name: "com.example:homebrew:1.0",
		Downloads: BMCLLibraryDownloads{Artifact: BMCLArtifact{
			Path: "com/example/homebrew/1.0/homebrew-1.0.jar", URL: repairUnpinnedURL,
			Size: int64(len(repairFreshBody))}},
	})
	f.serve(repairUnpinnedRoute, repairFreshBody)
	f.start()

	// A hand-edited jar of a different length and a player-owned library.
	f.write(repairJarRel, "totally different and longer than the recipe says")
	f.write(repairUnpinnedRel, "the player replaced this dependency themselves")

	plan, err := f.svc.PlanInstanceRepair(context.Background(), f.gameDir, testVersionID)
	if err != nil {
		t.Fatalf("PlanInstanceRepair: %v", err)
	}
	jar := wantItem(t, plan, repairJarRel, RepairStateUnverifiable, RepairActionSkip)
	if jar != nil && !strings.Contains(jar.Reason, "no recorded hash") {
		t.Errorf("jar reason = %q, want it to say the hash is what is missing", jar.Reason)
	}
	wantItem(t, plan, repairUnpinnedRel, RepairStateUnverifiable, RepairActionSkip)
	if plan.Counts.HashMismatch != 0 || plan.Counts.SizeMismatch != 0 {
		t.Errorf("counts = %+v, want no corruption verdicts without a recorded hash", plan.Counts)
	}
	if plan.Counts.Unverifiable != 2 || plan.Counts.Preserved != 2 {
		t.Errorf("counts = %+v, want exactly the two unhashed files counted as preserved", plan.Counts)
	}

	jarBefore := f.read(repairJarRel)
	homebrewBefore := f.read(repairUnpinnedRel)
	report, err := f.svc.RepairInstanceFiles(context.Background(), f.gameDir, testVersionID, nil)
	if err != nil {
		t.Fatalf("RepairInstanceFiles: %v", err)
	}
	if report.Message == RepairMessageRepaired {
		t.Errorf("message = %q, a run that cannot judge anything must not claim a clean repair", report.Message)
	}
	if got := f.read(repairJarRel); got != jarBefore {
		t.Errorf("the unhashed jar was overwritten: %q", got)
	}
	if got := f.read(repairUnpinnedRel); got != homebrewBefore {
		t.Errorf("the player's own library was overwritten: %q", got)
	}
	if n := f.hits(repairJarRoute); n != 0 {
		t.Errorf("an unhashed existing jar was re-fetched %d times, want 0", n)
	}
	if n := f.hits(repairUnpinnedRoute); n != 0 {
		t.Errorf("an unhashed existing library was re-fetched %d times, want 0", n)
	}
	// A file the recipe can pin is still completed, hash and all.
	if got := f.read(repairFreshRel); got != repairFreshBody {
		t.Errorf("the missing pinned library = %q, want it filled from the recipe", got)
	}
	assertNoStaging(t, f.gameDir)
}

// E4 §7.5: a target held open by the running game, or a rename refused by the
// operating system, is simulated through the publish seam because cross-compiling
// cannot reproduce Windows file locking. The old bytes must survive byte-for-byte
// and the staging file must be cleaned; there is deliberately no delete-then-write
// fallback.
func TestInstanceRepairE4LockedAndReadOnlyTargetsSimulatedWindowsSemantics(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"target held open by the running game (sharing violation)",
			errors.New("The process cannot access the file because it is being used by another process.")},
		{"read-only target refuses the publish", os.ErrPermission},
		{"volume full refuses the publish", errors.New("no space left on device")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRepairFixture(t)
			f.start()
			f.seedIntact()
			jarBad := f.corrupt(repairJarRel, repairJarBody)
			editedBad := f.corrupt(repairEditedRel, repairEditedBody)

			original := publishFile
			t.Cleanup(func() { publishFile = original })
			var mu sync.Mutex
			var attempts []string
			publishFile = func(_, dest string) error {
				mu.Lock()
				attempts = append(attempts, dest)
				mu.Unlock()
				return tc.err
			}

			report, err := f.svc.RepairInstanceFiles(context.Background(), f.gameDir, testVersionID, nil)
			if err != nil {
				t.Fatalf("RepairInstanceFiles: %v", err)
			}
			if report.Message != RepairMessagePartial {
				t.Errorf("message = %q, want %q: a refused publish is not a repair", report.Message, RepairMessagePartial)
			}
			if report.Summary.Replaced != 0 {
				t.Errorf("replaced = %d, want 0 when no publish succeeded", report.Summary.Replaced)
			}
			if report.Summary.Failed != 2 {
				t.Errorf("failed = %d, want 2 (the jar and the one corrupt library)", report.Summary.Failed)
			}
			for _, rel := range []string{repairJarRel, repairEditedRel} {
				if !strings.Contains(strings.Join(report.Failures, "|"), rel+" is still "+RepairStateHashMismatch) {
					t.Errorf("failures = %v, want them to name %s as still corrupt", report.Failures, rel)
				}
			}
			// The transaction boundary is one file: the second target is still
			// attempted after the first publish was refused.
			mu.Lock()
			defer mu.Unlock()
			if len(attempts) != 2 {
				t.Errorf("publish attempted %d times (%v), want exactly 2", len(attempts), attempts)
			}
			if got := f.read(repairJarRel); got != jarBad {
				t.Errorf("locked jar no longer holds the old bytes: %q", got)
			}
			if got := f.read(repairEditedRel); got != editedBad {
				t.Errorf("refused publish damaged the library: %q", got)
			}
			assertNoStaging(t, f.gameDir)
		})
	}
}

// E4 §7.5: a fully intact instance reports "no repair needed" and provably does
// nothing — no artifact request, no write, no staging file, and no claim that
// bytes were replaced.
func TestInstanceRepairE4ZeroActionsReportsNoRepairNeeded(t *testing.T) {
	f := newRepairFixture(t)
	f.start()
	f.seedIntact()
	// A file the recipe never lists, sitting in the libraries tree.
	f.write("libraries/com/example/extra/1.0/extra-1.0.jar", "not listed in the recipe at all")

	plan, err := f.svc.PlanInstanceRepair(context.Background(), f.gameDir, testVersionID)
	if err != nil {
		t.Fatalf("PlanInstanceRepair: %v", err)
	}
	if plan.Counts.Actions != 0 {
		t.Fatalf("actions = %d, want 0 for an intact instance (items: %+v)", plan.Counts.Actions, plan.Items)
	}
	if plan.Counts.OK != 8 {
		t.Errorf("ok = %d, want the eight satisfied artifacts", plan.Counts.OK)
	}

	jarBefore := f.read(repairJarRel)
	report, err := f.svc.RepairInstanceFiles(context.Background(), f.gameDir, testVersionID, nil)
	if err != nil {
		t.Fatalf("RepairInstanceFiles: %v", err)
	}
	if report.Message != RepairMessageNoop {
		t.Errorf("message = %q, want %q", report.Message, RepairMessageNoop)
	}
	if report.Summary.Replaced != 0 || report.Summary.Downloaded != 0 || report.Summary.Failed != 0 {
		t.Errorf("summary = %+v, want a run that did nothing", report.Summary)
	}
	for _, route := range []string{repairJarRoute, repairEditedRoute, repairLostRoute, repairFreshRoute,
		repairNatRoute, repairZipRoute, assetRoute(repairAssetOneHash), assetRoute(repairAssetTwoHash)} {
		if n := f.hits(route); n != 0 {
			t.Errorf("%s fetched %d times during a run that needed no repair", route, n)
		}
	}
	if got := f.read(repairJarRel); got != jarBefore {
		t.Errorf("the jar changed on a no-op run: %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.gameDir, "libraries", "com", "example", "extra", "1.0", "extra-1.0.jar")); err != nil {
		t.Errorf("a file the recipe does not list was removed: %v", err)
	}
	assertNoStaging(t, f.gameDir)
}

// managedPackInstance lays out a launcher-managed instance root: the repair
// inventory it carries, the pack archive it came from (when this machine still has
// it) and whatever the player has since changed.
// pinnedContent is what the pack archive says each managed file must be.
var pinnedContent = map[string]string{
	"mods/user.jar":  "the mod as the pack shipped it",
	"mods/gone.jar":  "a mod the player deleted by accident",
	"mods/trunc.jar": "a mod that came down truncated",
}

func managedPackInstance(t *testing.T, withArchive bool, projectID string) string {
	t.Helper()
	// pinnedContent says what the archive claims each managed file must be.
	index := testPackManifest()
	index.Files = []modpackFile{
		testPackFile("mods/user.jar", pinnedContent["mods/user.jar"], "required"),
		testPackFile("mods/gone.jar", pinnedContent["mods/gone.jar"], "required"),
		testPackFile("mods/trunc.jar", pinnedContent["mods/trunc.jar"], "required"),
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, packRepairDir), 0755); err != nil {
		t.Fatalf("mkdir repair dir: %v", err)
	}
	if withArchive {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(packArchivePath)),
			testPackZIP(t, index, map[string]string{"overrides/config/example.txt": "pack default"}), 0644); err != nil {
			t.Fatalf("write cached archive: %v", err)
		}
	}
	receipt := packReceipt{
		Preview: ModpackPreview{Name: "Example pack", Version: "v1", GameVersion: "1.20.1",
			Loader: "fabric", LoaderVersion: "0.16.0"},
		Source:    ModpackSource{ProjectID: projectID, VersionID: "v1abc"},
		JavaMajor: 17,
		PackFiles: []string{"mods/user.jar", "mods/gone.jar", "mods/trunc.jar", "config/example.txt"},
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatalf("marshal receipt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(packReceiptPath)), raw, 0644); err != nil {
		t.Fatalf("write receipt: %v", err)
	}
	return dir
}

// E4 §7.5: the managed-pack half of the list. An absent selected file is restorable
// from the receipt, one no source can supply is reported unrestorable instead of
// being promised, and content the player may have edited is never replaced — even
// when the archive can prove the bytes differ.
func TestInstanceRepairE4ManagedPackGapsAndUserContentAreProtected(t *testing.T) {
	dir := managedPackInstance(t, true, "project-1")
	// The player edited a mod and truncated another one; both stay put.
	if err := os.MkdirAll(filepath.Join(dir, "mods"), 0755); err != nil {
		t.Fatal(err)
	}
	editedMod := sameLengthAs(pinnedContent["mods/user.jar"], "player")
	if err := os.WriteFile(filepath.Join(dir, "mods", "user.jar"), []byte(editedMod), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mods", "trunc.jar"), []byte("a mo"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "example.txt"), []byte("tweaked by hand"), 0644); err != nil {
		t.Fatal(err)
	}

	plan, err := NewModrinthService().PlanManagedPackRepair(context.Background(), dir)
	if err != nil {
		t.Fatalf("PlanManagedPackRepair: %v", err)
	}
	if !plan.Managed || !plan.ArchiveAvailable {
		t.Fatalf("plan = %+v, want a managed pack with the cached archive in play", plan)
	}
	wantItem(t, plan.asRepairPlan(), "mods/gone.jar", RepairStateMissing, RepairActionRestore)
	edited := wantItem(t, plan.asRepairPlan(), "mods/user.jar", RepairStateHashMismatch, RepairActionSkip)
	if edited != nil && !strings.Contains(edited.Reason, "never overwritten") {
		t.Errorf("edited mod reason = %q, want it to say player content is never overwritten", edited.Reason)
	}
	wantItem(t, plan.asRepairPlan(), "mods/trunc.jar", RepairStateSizeMismatch, RepairActionSkip)
	// The inventory records no hash for an override, so a hand-edited config is
	// unverifiable rather than corrupt.
	wantItem(t, plan.asRepairPlan(), "config/example.txt", RepairStateUnverifiable, RepairActionSkip)
	if plan.Actions != 1 {
		t.Errorf("actions = %d, want only the one absent file to be restorable", plan.Actions)
	}

	// Without the cached archive and with no project source, absence is still
	// provable but damage is not: nothing may be declared needing a repair.
	orphan := managedPackInstance(t, false, "")
	if err := os.MkdirAll(filepath.Join(orphan, "mods"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "mods", "user.jar"),
		[]byte(sameLengthAs(pinnedContent["mods/user.jar"], "player")), 0644); err != nil {
		t.Fatal(err)
	}
	bare, err := NewModrinthService().PlanManagedPackRepair(context.Background(), orphan)
	if err != nil {
		t.Fatalf("PlanManagedPackRepair without archive: %v", err)
	}
	if bare.ArchiveAvailable {
		t.Error("ArchiveAvailable = true with no archive on disk")
	}
	for _, item := range bare.Items {
		if item.RelPath == "mods/user.jar" {
			if item.State != RepairStateUnverifiable || item.Action != RepairActionSkip {
				t.Errorf("existing mod without an archive judged as %s/%s, want unverifiable/skip", item.State, item.Action)
			}
		}
		if item.RelPath == "mods/gone.jar" && item.Action != RepairActionSkip {
			t.Errorf("absent mod with no source judged restorable: %s/%s", item.State, item.Action)
		}
	}
	if bare.Actions != 0 {
		t.Errorf("actions = %d, want 0: a receipt with no archive cannot prove damage", bare.Actions)
	}
	if !strings.Contains(strings.Join(bare.Notes, "|"), "no cached pack archive") {
		t.Errorf("notes = %v, want the missing archive explained", bare.Notes)
	}
	// An absent managed file with neither an archive nor a project source is
	// reported unrestorable rather than quietly left out of the list.
	orphanPlan := &RepairPlan{}
	orphanPlan.MergeManagedPack(bare)
	if orphanPlan.Counts.Unrestorable != 3 {
		t.Errorf("unrestorable = %d, want the three absent managed files (items: %+v)", orphanPlan.Counts.Unrestorable, bare.Items)
	}

	// Merging the pack verdicts into the recipe plan must not turn protected
	// player content into an action, and running the recipe half must leave the
	// player's pack files untouched.
	f := newRepairFixture(t)
	f.start()
	recipePlan, err := f.svc.PlanInstanceRepair(context.Background(), f.gameDir, testVersionID)
	if err != nil {
		t.Fatalf("PlanInstanceRepair: %v", err)
	}
	actionsBefore := recipePlan.Counts.Actions
	recipePlan.MergeManagedPack(plan)
	if got := recipePlan.Counts.Unrestorable; got != 0 {
		t.Errorf("merged unrestorable = %d, want 0: every gap here has a source", got)
	}
	if recipePlan.Counts.Actions != actionsBefore+plan.Actions {
		t.Errorf("merged actions = %d, want %d + %d", recipePlan.Counts.Actions, actionsBefore, plan.Actions)
	}
	for _, item := range recipePlan.Items {
		if item.Category == RepairCatPack && needsRepair(item.Action) &&
			(item.RelPath == "mods/user.jar" || item.RelPath == "mods/trunc.jar" || item.RelPath == "config/example.txt") {
			t.Errorf("the merged plan promises to repair player content: %+v", item)
		}
	}
	report := f.svc.RepairPlannedInstanceFiles(context.Background(), f.gameDir, recipePlan, nil)
	// The pack files live in another instance root, so this run can only prove it
	// left them alone by their bytes.
	for rel, want := range map[string]string{
		"mods/user.jar":      editedMod,
		"mods/trunc.jar":     "a mo",
		"config/example.txt": "tweaked by hand",
	} {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Errorf("pack file %s was touched by the recipe repair: %q (%v)", rel, got, err)
		}
	}
	if report.Summary.Replaced != 0 {
		t.Errorf("replaced = %d, want 0: nothing was pinned as corrupt in this instance", report.Summary.Replaced)
	}
	// Only the absent artifacts were filled, and the mirror gap is still honest.
	if report.Summary.Downloaded != actionsBefore-1 {
		t.Errorf("downloaded = %d, want %d", report.Summary.Downloaded, actionsBefore-1)
	}
	if !strings.Contains(strings.Join(report.Failures, "|"), repairLostRel) {
		t.Errorf("failures = %v, want the 404 library listed", report.Failures)
	}
}

// asRepairPlan lets the pack assertions reuse the shared item checker.
func (p PackPlan) asRepairPlan() *RepairPlan {
	return &RepairPlan{Items: p.Items, Counts: RepairCounts{Actions: p.Actions}}
}
