package main

// Binding-level acceptance for slice B (spec 0012 §6): registering an instance
// root must never move the default install destination, the new bindings must
// reject bad input before touching the network, and a copied instance root must
// reach the managed-pack repair path.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"HRPMLW/internal/models"
	"HRPMLW/internal/services"
)

// B1: AddGameDir-based registration makes the instance visible while the default
// download target stays exactly where the user put it.
func TestB1RegisterInstanceDirKeepsDefaultTarget(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	shared := filepath.Join(dataDir, ".minecraft")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := app.SetGameDir(shared); !res.Success {
		t.Fatalf("SetGameDir: %s", res.Error)
	}
	before := append([]string(nil), app.launcherService.GameDirs()...)

	isolated := filepath.Join(dataDir, "instances", "instance-1.20.1-fabric-revolution-6946763db9")
	if err := os.MkdirAll(isolated, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := app.registerInstanceDir()(isolated); err != nil {
		t.Fatalf("register: %v", err)
	}

	after := app.launcherService.GameDirs()
	if len(after) == 0 || !sameDir(after[0], before[0]) {
		t.Fatalf("default download target moved from %v to %v", before, after)
	}
	if sameDir(after[0], isolated) {
		t.Fatalf("registering an instance must not make it the default target: %v", after)
	}
	found := false
	for _, dir := range after {
		if sameDir(dir, isolated) {
			found = true
		}
	}
	if !found {
		t.Fatalf("instance root %s is not registered for scanning: %v", isolated, after)
	}
}

// B1/B2: invalid requests fail through the bindings without creating anything.
func TestB1B2InstanceBindingsRejectInvalidRequests(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	missing := filepath.Join(dataDir, "instances", "does-not-exist")
	if res := app.CreateInstance("t-blank", "   ", "1.20.1", "vanilla", ""); res.Success {
		t.Fatal("an empty instance name was accepted")
	} else if res.Error == "" {
		t.Fatal("rejection carried no message")
	}
	if res := app.CreateInstance("t-version", "Ok", "not a version!", "vanilla", ""); res.Success {
		t.Fatal("an invalid Minecraft version was accepted")
	}
	if res := app.CreateInstance("t-loader", "Ok", "1.20.1", "quilt", "1.2"); res.Success {
		t.Fatal("an unsupported loader was accepted")
	}
	if res := app.CreateInstance("t-loader-version", "Ok", "1.20.1", "fabric", ""); res.Success {
		t.Fatal("a Fabric request without a loader version was accepted")
	}
	if res := app.CopyInstance("t-copy", services.InstanceCopyRequest{
		SourceDir: missing, Name: "Copy", VersionID: "1.20.1",
	}); res.Success {
		t.Fatal("a missing source directory was accepted")
	}
	if res := app.CopyInstance("t-copy-self", services.InstanceCopyRequest{
		SourceDir: filepath.Join(dataDir, "instances"), Name: "Copy", VersionID: "1.20.1",
	}); res.Success {
		t.Fatal("copying the instances root onto itself was accepted")
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "instances"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Fatalf("a rejected request left %q behind", entry.Name())
	}
}

// B2: a copied instance root (instance-* prefix) reaches the modpack repair
// gate, while a look-alike outside the instances root keeps the user's Java.
func TestB2CopiedInstanceRootReachesRepairGate(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	parent := filepath.Join(dataDir, "instances")
	copied := filepath.Join(parent, "instance-1.20.1-fabric-revolution-6946763db9")
	outside := filepath.Join(dataDir, "elsewhere", "instance-1.20.1-fabric-revolution-6946763db9")
	for _, dir := range []string{copied, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		marker, _ := json.Marshal(services.ModpackInstance{Name: "Revolution 副本", VersionID: "fabric-loader-0.16.0-1.20.1", Managed: true})
		if err := os.WriteFile(filepath.Join(dir, ".samuel-modpack.json"), marker, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Both roots must be registered or the gate short-circuits before the prefix.
	for _, dir := range []string{copied, outside, app.launcherService.GetMinecraftDir()} {
		if res := app.AddGameDir(dir); !res.Success {
			t.Fatalf("AddGameDir %s: %s", dir, res.Error)
		}
	}

	// The marker says "managed" but the repair inventory is absent, so an
	// admitted root fails loudly instead of quietly returning the preferred Java.
	if _, err := app.prepareModpackLaunch(copied, "fabric-loader-0.16.0-1.20.1", "/jdk/bin/java"); err == nil {
		t.Fatal("an instance-* managed root was not admitted to the repair path")
	}
	launchDir, err := app.prepareModpackLaunch(outside, "fabric-loader-0.16.0-1.20.1", "/jdk/bin/java")
	if err != nil || launchDir != "/jdk/bin/java" {
		t.Fatalf("root outside the instances dir was modified: %q, %v", launchDir, err)
	}
	// A different profile id in the same root is not this pack; keep the Java.
	launchDir, err = app.prepareModpackLaunch(copied, "other-profile", "/jdk/bin/java")
	if err != nil || launchDir != "/jdk/bin/java" {
		t.Fatalf("mismatched profile changed the launch: %q, %v", launchDir, err)
	}
}

// B1: a managed pack root keeps the prefix behaviour it always had.
func TestB1ManagedPackRootStillReachesRepairGate(t *testing.T) {
	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	pack := filepath.Join(dataDir, "instances", "pack-0123456789abcdef")
	if err := os.MkdirAll(pack, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(services.ModpackInstance{Name: "Origin", VersionID: "1.20.1-forge-47.2.0", Managed: true})
	if err := os.WriteFile(filepath.Join(pack, ".samuel-modpack.json"), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := app.AddGameDir(pack); !res.Success {
		t.Fatalf("AddGameDir: %s", res.Error)
	}
	if _, err := app.prepareModpackLaunch(pack, "1.20.1-forge-47.2.0", "/jdk/bin/java"); err == nil {
		t.Fatal("a pack-* root lost its repair path")
	}
}

func sameDir(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// registerRepairInstance lays out an instance root whose recipe pins exactly one
// client jar (served by url) and registers it as a launcher-managed game folder.
func registerRepairInstance(t *testing.T, app *App, dir, url, sha1 string, size int64) {
	t.Helper()
	profile := filepath.Join(dir, "versions", "1.99")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatalf("mkdir profile: %v", err)
	}
	recipe := map[string]interface{}{
		"id": "1.99", "mainClass": "net.minecraft.client.main.Main", "type": "release",
		"downloads": map[string]interface{}{"client": map[string]interface{}{
			"url": url, "sha1": sha1, "size": size,
		}},
	}
	raw, err := json.Marshal(recipe)
	if err != nil {
		t.Fatalf("marshal recipe: %v", err)
	}
	if err := os.WriteFile(filepath.Join(profile, "1.99.json"), raw, 0o644); err != nil {
		t.Fatalf("write recipe: %v", err)
	}
	if res := app.AddGameDir(dir); !res.Success {
		t.Fatalf("AddGameDir: %s", res.Error)
	}
}

// §7 E1 + E2 at the binding level: one 补全文件 run is one named row in the
// download centre. The read half writes nothing, a second request for the same
// instance root is refused while the first is still publishing, the report the UI
// gets is judged by the disk, and a finished instance honestly says "nothing to
// repair" instead of fetching again.
func TestR1RepairBindingRunsAsOneRepairTask(t *testing.T) {
	const jarBody = "authoritative-client-jar-for-the-binding-test"
	var (
		hits    atomic.Int32
		reached = make(chan struct{}, 1)
		release = make(chan struct{})
		once    sync.Once
	)
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case reached <- struct{}{}:
		default:
		}
		<-release
		io.WriteString(w, jarBody)
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	dir := filepath.Join(dataDir, "instances", "instance-repair")
	registerRepairInstance(t, app, dir, srv.URL+"/client.jar", hexSHA1(jarBody), int64(len(jarBody)))
	jarPath := filepath.Join(dir, "versions", "1.99", "1.99.jar")
	taskID := repairTaskID(dir)

	// The read half is pure: it names the gap, writes nothing, asks nothing.
	res := app.GetInstanceRepairPlan(dir, "1.99")
	if !res.Success {
		t.Fatalf("GetInstanceRepairPlan: %s", res.Error)
	}
	plan, ok := res.Data.(*services.RepairPlan)
	if !ok {
		t.Fatalf("plan data is %T, want *services.RepairPlan", res.Data)
	}
	if plan.Counts.Actions != 1 || plan.Counts.Missing != 1 {
		t.Errorf("plan counts = %+v, want exactly one missing artifact", plan.Counts)
	}
	if hits.Load() != 0 {
		t.Errorf("the plan made %d requests, want 0", hits.Load())
	}
	if _, err := os.Stat(jarPath); !os.IsNotExist(err) {
		t.Errorf("the plan created %s: %v", jarPath, err)
	}
	// An unregistered root is refused before the network, and so is empty input.
	if bad := app.GetInstanceRepairPlan(filepath.Join(dataDir, "elsewhere"), "1.99"); bad.Success ||
		!strings.Contains(bad.Error, "launcher-managed") {
		t.Errorf("unregistered root = %+v, want a managed-folder refusal", bad)
	}
	if bad := app.RepairInstanceFiles(taskID, "", ""); bad.Success {
		t.Error("a repair request without a target was accepted")
	}

	// The write half: stalled on the only artifact so the second request arrives
	// while the first is still publishing.
	done := make(chan *models.ApiResponse, 1)
	go func() { done <- app.RepairInstanceFiles("", dir, "1.99") }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the repair never reached the jar fetch")
	}

	// A caller-supplied id does not get to run alongside the repair in flight.
	second := app.RepairInstanceFiles("a-different-id", dir, "1.99")
	if second.Success {
		t.Fatal("a second repair of the same instance root was accepted")
	}
	if second.Error != ErrTaskBusy.Error() {
		t.Errorf("busy error = %q, want the stable busy sentence the UI translates", second.Error)
	}
	data, _ := second.Data.(map[string]interface{})
	if data["busy"] != true || data["task_id"] != taskID {
		t.Errorf("busy data = %+v, want the running task %q echoed", data, taskID)
	}

	row := findTask(t, app, taskID)
	if row.Kind != taskKindRepair {
		t.Errorf("row kind = %q, want %q so the download centre has a real producer", row.Kind, taskKindRepair)
	}
	if row.Status != taskStatusRunning || row.Attempt != 1 || !sameDir(row.GameDir, dir) {
		t.Errorf("running row = %+v, want attempt 1 running for this instance root", row)
	}
	if !row.Retryable {
		t.Error("a repair row must be retryable from the download centre")
	}
	if hits.Load() != 1 {
		t.Errorf("the refused second request fetched %d times, want the first attempt only", hits.Load())
	}

	unblock()
	var first *models.ApiResponse
	select {
	case first = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the repair never finished")
	}
	if !first.Success {
		t.Fatalf("RepairInstanceFiles = %+v", first)
	}
	report, ok := first.Data.(*services.RepairReport)
	if !ok {
		t.Fatalf("report data is %T, want *services.RepairReport", first.Data)
	}
	if report.Message != services.RepairMessageRepaired {
		t.Errorf("message = %q, want %q", report.Message, services.RepairMessageRepaired)
	}
	if report.Summary.Downloaded != 1 || report.Summary.Failed != 0 {
		t.Errorf("summary = %+v, want one download and no failure", report.Summary)
	}
	if raw, err := os.ReadFile(jarPath); err != nil || string(raw) != jarBody {
		t.Errorf("jar after the repair = %q (%v), want the authoritative bytes", raw, err)
	}
	if hits.Load() != 1 {
		t.Errorf("the jar was fetched %d times, want exactly 1", hits.Load())
	}
	if row := findTask(t, app, taskID); row.Status != taskStatusCompleted {
		t.Errorf("final row status = %s, want completed", row.Status)
	}

	// The instance is whole now, so a repeat run must say so without writing.
	again := app.RepairInstanceFiles("", dir, "1.99")
	if !again.Success {
		t.Fatalf("second RepairInstanceFiles = %+v", again)
	}
	repeat, ok := again.Data.(*services.RepairReport)
	if !ok {
		t.Fatalf("repeat report is %T", again.Data)
	}
	if repeat.Message != services.RepairMessageNoop || repeat.Plan.Counts.Actions != 0 {
		t.Errorf("repeat report = %q with %d actions, want noop and nothing to do",
			repeat.Message, repeat.Plan.Counts.Actions)
	}
	if hits.Load() != 1 {
		t.Errorf("a run that needed no repair fetched %d times, want the jar left alone", hits.Load())
	}
	if n := repairRowCount(app, taskID); n != 1 {
		t.Errorf("download centre carries %d rows for %s, want the one repair task", n, taskID)
	}
}

// repairRowCount counts the download-centre rows bearing one task id.
func repairRowCount(app *App, taskID string) int {
	n := 0
	for _, view := range app.GetDownloadTasks().Data.([]taskView) {
		if view.TaskID == taskID {
			n++
		}
	}
	return n
}

// §7 E1 retry semantics: a repair run that could not close every gap stays
// retryable under the same row, and the row never forks into a second writer.
func TestR2RepairBindingRetryReusesTheRepairRow(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	app := newTestApp()
	swapDataDir(t, dataDir)
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })

	dir := filepath.Join(dataDir, "instances", "instance-repair-404")
	registerRepairInstance(t, app, dir, srv.URL+"/client.jar", hexSHA1("whatever-the-recipe-pins"), 24)
	taskID := repairTaskID(dir)

	res := app.RepairInstanceFiles("", dir, "1.99")
	if !res.Success {
		t.Fatalf("RepairInstanceFiles = %+v", res)
	}
	report := res.Data.(*services.RepairReport)
	if report.Message != services.RepairMessagePartial || report.Summary.Failed != 1 {
		t.Errorf("report = %q %+v, want a partial run that admits the failure", report.Message, report.Summary)
	}
	if len(report.Failures) == 0 {
		t.Error("a partial repair reported no failures to explain itself")
	}
	// The failed fetch must not have published anything.
	if _, err := os.Stat(filepath.Join(dir, "versions", "1.99", "1.99.jar")); !os.IsNotExist(err) {
		t.Errorf("the failed jar was published anyway: %v", err)
	}

	if retry := app.RetryDownload(taskID); !retry.Success {
		t.Fatalf("RetryDownload = %+v, want the repair row to be restartable", retry)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if row := findTask(t, app, taskID); row.Attempt >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the retried repair never started a second attempt")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if row := findTask(t, app, taskID); row.Kind != taskKindRepair {
		t.Errorf("retried row kind = %q, want %q", row.Kind, taskKindRepair)
	}
	if n := repairRowCount(app, taskID); n != 1 {
		t.Errorf("download centre carries %d rows for %s, want one row across the retry", n, taskID)
	}
}
