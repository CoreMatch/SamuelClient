package main

import (
	"crypto/sha1"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"HRPMLW/internal/models"
	"HRPMLW/internal/repository"
	"HRPMLW/internal/services"
)

func hexSHA1(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// findTask returns the download-centre row with the given task id.
func findTask(t *testing.T, app *App, taskID string) taskView {
	t.Helper()
	res := app.GetDownloadTasks()
	if !res.Success {
		t.Fatalf("GetDownloadTasks failed: %s", res.Error)
	}
	views, ok := res.Data.([]taskView)
	if !ok {
		t.Fatalf("GetDownloadTasks data is %T, want []taskView", res.Data)
	}
	for _, view := range views {
		if view.TaskID == taskID {
			return view
		}
	}
	t.Fatalf("no task %q in %d rows", taskID, len(views))
	return taskView{}
}

func receiptFor(t *testing.T, view taskView, path string) services.ArtifactReceipt {
	t.Helper()
	for _, receipt := range view.Receipts {
		if receipt.Path == path {
			return receipt
		}
	}
	t.Fatalf("task %s has no receipt for %s: %+v", view.TaskID, path, view.Receipts)
	return services.ArtifactReceipt{}
}

// E1.1: two requests for the same target must not fight over one install. The
// previous behaviour cancelled the running install, which destroyed work the
// second dialog could not even see.
func TestBeginInstallRefusesSecondRunForSameTarget(t *testing.T) {
	app := newTestApp()
	ctx, entry, busy := app.beginInstall("1.20.1")
	if busy {
		t.Fatalf("the first install must not be busy")
	}
	defer app.finishInstall("1.20.1", entry)

	_, _, busy = app.beginInstall("1.20.1")
	if !busy {
		t.Fatal("a second install for the same target must report busy")
	}
	select {
	case <-ctx.Done():
		t.Fatal("the refused request must not cancel the install in flight")
	default:
	}

	// A different target is unaffected.
	otherCtx, otherEntry, busy := app.beginInstall("1.19.4")
	if busy {
		t.Fatal("another version must not be blocked by 1.20.1")
	}
	defer app.finishInstall("1.19.4", otherEntry)
	if otherCtx == ctx {
		t.Error("each install must own its context")
	}
}

// E1.1 + E1.4: one row per task id across retries, carrying the per-file
// receipts, and a retry that only refetches what is missing or provably wrong.
func TestDownloadTaskRetryKeepsRowAndRefetchesOnlyBrokenFile(t *testing.T) {
	requests := map[string]*atomic.Int32{"one": new(atomic.Int32), "two": new(atomic.Int32)}
	one, two := "library-one-bytes", "library-two-bytes"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/one.jar":
			requests["one"].Add(1)
			io.WriteString(w, one)
		case "/two.jar":
			requests["two"].Add(1)
			io.WriteString(w, two)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	libsDir := t.TempDir()
	pathOne := filepath.Join(libsDir, "com", "example", "one", "1.0", "one-1.0.jar")
	pathTwo := filepath.Join(libsDir, "com", "example", "two", "1.0", "two-1.0.jar")
	libs := []services.BMCLLibrary{
		{Name: "com.example:one:1.0", Downloads: services.BMCLLibraryDownloads{Artifact: services.BMCLArtifact{
			Path: "com/example/one/1.0/one-1.0.jar", URL: srv.URL + "/one.jar", SHA1: hexSHA1(one), Size: int64(len(one)),
		}}},
		{Name: "com.example:two:1.0", Downloads: services.BMCLLibraryDownloads{Artifact: services.BMCLArtifact{
			Path: "com/example/two/1.0/two-1.0.jar", URL: srv.URL + "/two.jar", SHA1: hexSHA1(two), Size: int64(len(two)),
		}}},
	}

	app := newTestApp()
	const taskID = "1.20.1"

	var run func() *models.ApiResponse
	run = func() *models.ApiResponse {
		app.trackTask(downloadTaskSpec{
			ID: taskID, Kind: taskKindVersion, VersionID: taskID,
			Name:   "Minecraft " + taskID,
			Params: map[string]string{"version": taskID},
			Retry:  func() *models.ApiResponse { return run() },
		})
		ctx, entry, busy := app.beginInstall(taskID)
		if busy {
			return busyResponse(taskID)
		}
		defer app.finishInstall(taskID, entry)
		service := services.NewBMCLAPIServiceWithBaseURL(srv.URL)
		report := app.taskProgress(taskID)
		return app.installResult(ctx, taskID, service.DownloadLibraries(ctx, libs, libsDir, func(name string, downloaded, total int64) {
			report("library", name, downloaded, total)
		}))
	}

	if res := run(); !res.Success {
		t.Fatalf("first install failed: %s", res.Error)
	}
	first := findTask(t, app, taskID)
	if first.Attempt != 1 || first.Status != taskStatusCompleted {
		t.Fatalf("first attempt = %d/%s, want 1/completed", first.Attempt, first.Status)
	}
	if got := receiptFor(t, first, pathOne).Action; got != services.ArtifactDownloaded {
		t.Errorf("fresh library action = %s, want downloaded", got)
	}
	if len(first.Receipts) != 2 {
		t.Errorf("receipts = %d, want one per library", len(first.Receipts))
	}

	// Crash-truncating one artifact must not make the row a new task.
	if err := os.WriteFile(pathOne, []byte("lib"), 0o644); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	res := app.RetryDownload(taskID)
	if !res.Success {
		t.Fatalf("RetryDownload failed: %s", res.Error)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		view := findTask(t, app, taskID)
		if view.Attempt >= 2 && (view.Status == taskStatusCompleted || view.Status == taskStatusFailed) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retry did not run: %+v", findTask(t, app, taskID))
		}
		time.Sleep(10 * time.Millisecond)
	}

	second := findTask(t, app, taskID)
	if second.Attempt != 2 {
		t.Errorf("attempt = %d, want 2 for the same task id", second.Attempt)
	}
	if rows := len(app.taskSnapshot()); rows != 1 {
		t.Errorf("task rows = %d, want the retry to reuse the same row", rows)
	}
	if got := receiptFor(t, second, pathOne).Action; got != services.ArtifactReplaced {
		t.Errorf("truncated library action = %s, want replaced", got)
	}
	if got := receiptFor(t, second, pathTwo).Action; got != services.ArtifactCached {
		t.Errorf("intact library action = %s, want cached", got)
	}
	if n := requests["two"].Load(); n != 1 {
		t.Errorf("intact library was fetched %d times, want exactly 1 (retry refetches nothing)", n)
	}
	if n := requests["one"].Load(); n != 2 {
		t.Errorf("broken library was fetched %d times, want 2", n)
	}
	if second.Total <= 0 || second.Downloaded != second.Total {
		t.Errorf("byte counters = %d/%d, want a complete stage", second.Downloaded, second.Total)
	}
	if second.Kind != taskKindVersion || second.VersionID != taskID {
		t.Errorf("row = %s of %s, want the operation and the version it fills", second.Kind, second.VersionID)
	}
	if !second.Retryable || second.UpdatedAt <= 0 {
		t.Errorf("row = retryable:%v updated:%d, a finished task must still offer its next step",
			second.Retryable, second.UpdatedAt)
	}
}

// Every event names the task, the attempt it belongs to and what the centre may
// offer next, so a listener can render an entry without fetching the list first.
func TestDownloadPayloadNamesTaskAttemptAndNextStep(t *testing.T) {
	app := newTestApp()
	app.trackTask(downloadTaskSpec{ID: "1.20.1", Kind: taskKindVersion, VersionID: "1.20.1",
		Name: "Minecraft 1.20.1", Retry: func() *models.ApiResponse { return &models.ApiResponse{Success: true} }})

	payload := app.downloadPayload("1.20.1", map[string]interface{}{"stage": "jar"})
	if payload["task_id"] != "1.20.1" || payload["version_id"] != "1.20.1" {
		t.Errorf("payload ids = %v/%v, want the task key in both fields", payload["task_id"], payload["version_id"])
	}
	if payload["attempt"] != 1 || payload["kind"] != taskKindVersion || payload["retryable"] != true {
		t.Errorf("payload = %+v, want attempt 1, kind %s and a retry offer", payload, taskKindVersion)
	}

	// An event for a task the registry never saw still identifies itself, but it
	// cannot invent an operation kind or a retry promise.
	orphan := app.downloadPayload("orphan", map[string]interface{}{"stage": "failed"})
	if orphan["task_id"] != "orphan" || orphan["attempt"] != 1 || orphan["stage"] != "failed" {
		t.Errorf("orphan payload = %+v, want the id echoed with attempt 1 and its own stage", orphan)
	}
	if _, hasKind := orphan["kind"]; hasKind {
		t.Errorf("orphan payload invented an operation kind: %+v", orphan)
	}
	if _, hasRetry := orphan["retryable"]; hasRetry {
		t.Errorf("orphan payload promised a retry it cannot perform: %+v", orphan)
	}
}

// E1.3: cancelling leaves the artifacts that are already complete on disk and
// moves the row to "cancelled", not "failed".
func TestCancelInstallMarksTaskCancellingAndKeepsReceipts(t *testing.T) {
	app := newTestApp()
	const taskID = "1.20.1"
	app.trackTask(downloadTaskSpec{ID: taskID, Kind: taskKindVersion, VersionID: taskID, Name: "Minecraft 1.20.1"})
	app.setTaskStage(taskID, "library", "com.example:one:1.0", 4096, 8192)
	app.addReceipt(taskID, services.ArtifactReceipt{Path: "/tmp/one.jar", Name: "com.example:one:1.0", Size: 4096, Action: services.ArtifactDownloaded})

	ctx, entry, busy := app.beginInstall(taskID)
	if busy {
		t.Fatalf("beginInstall reported busy for a fresh task")
	}
	defer app.finishInstall(taskID, entry)
	res := app.CancelInstall(taskID)
	if !res.Success {
		t.Fatalf("CancelInstall failed: %s", res.Error)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("cancel must interrupt the install context")
	}
	if row := findTask(t, app, taskID); row.Status != taskStatusCancelling {
		t.Errorf("status = %s, want cancelling", row.Status)
	}
	// Cancelling by the version id reaches the same task, and the receipts the
	// task already collected survive the interruption.
	if row := findTask(t, app, taskID); len(row.Receipts) != 1 {
		t.Errorf("receipts = %d, want the completed file to survive a cancel", len(row.Receipts))
	}
	// The interrupted binding reports its own terminal state.
	app.installResult(ctx, taskID, &models.ApiResponse{Success: false, Error: services.ErrInstallCancelled.Error()})
	if row := findTask(t, app, taskID); row.Status != taskStatusCancelled {
		t.Errorf("final status = %s, want cancelled", row.Status)
	}
	// Cancelling an already finished task is an idempotent answer, not a crash.
	if res := app.CancelInstall(taskID); !res.Success {
		t.Errorf("second CancelInstall = %+v, want a successful no-op", res)
	}
}

// E1.1 boundary: a task that was never registered cannot be retried, and a task
// still running is refused instead of double-downloading.
func TestRetryDownloadRejectsUnknownRunningAndUnretryableTasks(t *testing.T) {
	app := newTestApp()
	if res := app.RetryDownload(""); res.Success {
		t.Error("an empty task id must be rejected")
	}
	if res := app.RetryDownload("nope"); res.Success || res.Error != "unknown download task" {
		t.Errorf("unknown task = %+v, want a not-found error", res)
	}

	app.trackTask(downloadTaskSpec{ID: "running", Kind: taskKindVersion, VersionID: "running"})
	_, entry, _ := app.beginInstall("running")
	defer app.finishInstall("running", entry)
	if res := app.RetryDownload("running"); res.Success {
		t.Error("retrying a running task must be refused")
	} else if busy, _ := res.Data.(map[string]interface{})["busy"].(bool); !busy {
		t.Errorf("refusal must carry data.busy so the UI can say 已在下载: %+v", res.Data)
	}

	app.finishTask("running", taskStatusFailed, "boom")
	if res := app.RetryDownload("running"); res.Success {
		t.Error("a task without a retry closure must not claim to restart")
	}
}

// E1.1 / E5.2 at the binding level: while an install of a version is in flight, a
// second request for the same version is refused and the running row keeps its
// attempt counter, stage and byte counts.
func TestSecondInstallOfSameVersionIsRefusedAndKeepsTheRunningRow(t *testing.T) {
	t.Cleanup(func() { _ = repository.NewSettingRepository().Delete("launcher.download") })
	app := newTestApp()

	reached := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mc/game/version_manifest_v2.json":
			io.WriteString(w, `{"latest":{"release":"1.20.1"},"versions":[{"id":"1.20.1",`+
				`"url":"http://`+r.Host+`/blocked.json","type":"release"}]}`)
		case "/blocked.json":
			select {
			case reached <- struct{}{}:
			default:
			}
			<-release
			io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if res := app.SetDownloadSettings("custom", "official", srv.URL, 4); !res.Success {
		t.Fatalf("SetDownloadSettings: %s", res.Error)
	}

	gameDir := t.TempDir()
	done := make(chan *models.ApiResponse, 1)
	go func() { done <- app.DownloadVersion("1.20.1", gameDir) }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the install never reached the version json fetch")
	}

	if res := app.DownloadVersion("1.20.1", gameDir); res.Success {
		t.Fatalf("a second install of the same version was accepted: %+v", res)
	} else if data, ok := res.Data.(map[string]interface{}); !ok || data["busy"] != true {
		t.Fatalf("second install = %+v, want data.busy so the UI can say 已在下载", res)
	} else if !strings.Contains(res.Error, "already running") {
		t.Errorf("busy error = %q, want the stable busy message", res.Error)
	}

	row := findTask(t, app, "1.20.1")
	if row.Attempt != 1 || row.Status != taskStatusRunning {
		t.Errorf("refused start changed the row: attempt=%d status=%s, want attempt=1 running", row.Attempt, row.Status)
	}
	if row.Kind != taskKindVersion || row.Source != "custom" {
		t.Errorf("row = %s/%s, want a custom-source version task", row.Kind, row.Source)
	}

	close(release)
	select {
	case first := <-done:
		if first == nil || first.Success {
			t.Errorf("first install result = %+v, want the stalled run to fail", first)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the first install never finished")
	}
	if row := findTask(t, app, "1.20.1"); row.Attempt != 1 {
		t.Errorf("attempt = %d after the refused second request, want 1", row.Attempt)
	} else if row.Status != taskStatusFailed || row.Error == "" {
		t.Errorf("final row = %s %q, want a failed task that says why", row.Status, row.Error)
	}
}

// The launch-time repair is keyed by the instance root, so two launches of one
// instance collide instead of racing two repairs over the same files.
func TestRepairTaskKeyNamesTheInstanceRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "instances", "pack-0123456789abcdef")
	if got, want := repairTaskKey(root), repairTaskKey(root+string(filepath.Separator)); got != want {
		t.Errorf("trailing separator produced a different task %q vs %q", got, want)
	}
	if repairTaskKey(root) == repairTaskKey(filepath.Join(filepath.Dir(root), "other-pack")) {
		t.Error("two instance roots share one repair task")
	}
	if !strings.HasPrefix(repairTaskKey(root), "modpack-repair-") {
		t.Errorf("repair task id %q lost its kind prefix", repairTaskKey(root))
	}
}
