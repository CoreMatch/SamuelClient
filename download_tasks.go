package main

// download_tasks.go is the in-session download centre backing (spec 0012 §7 E1).
//
// Every binding that moves bytes over the network registers a task here, so the
// frontend can list what is running, what failed and what was already complete
// after a page change — the "download:progress" events alone are lost when the
// wizard unmounts. The boundaries the spec sets for this slice are deliberate:
// the registry is memory-only (no persistence across restarts), tasks start only
// because the user started them (no queueing or scheduling) and nothing here
// paces the transfer (no bandwidth control).

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"
	"time"

	"HRPMLW/internal/models"
	"HRPMLW/internal/services"
)

// repairTaskKey names a launch-time modpack repair after the instance root it
// repairs instead of after the launch that needed it. Two launches of the same
// broken instance then collide on one task, which is the point: the second one
// is told the instance is already being modified.
func repairTaskKey(gameDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(gameDir)))
	return "modpack-repair-" + hex.EncodeToString(sum[:8])
}

// repairTaskID names a user-requested 补全文件 run after the instance root it
// repairs, so starting the same repair twice reports busy on the second attempt
// and a retry keeps the row the download centre is already showing.
func repairTaskID(gameDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(gameDir)))
	return "repair-" + hex.EncodeToString(sum[:8])
}

// runningTaskForDir returns the id of a task that is still writing into gameDir,
// whatever kind of work it is. A repair must not start next to a version download,
// a copy or a launch-time pack repair that targets the same root.
func (a *App) runningTaskForDir(gameDir string) string {
	cleaned := filepath.Clean(gameDir)
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	for _, id := range a.taskOrder {
		task := a.tasks[id]
		if task == nil || (task.Status != taskStatusRunning && task.Status != taskStatusCancelling) {
			continue
		}
		if task.GameDir != "" && filepath.Clean(task.GameDir) == cleaned {
			return task.ID
		}
	}
	return ""
}

// Task kinds the download centre knows about. The kind selects the label and
// the retry path; it is never used to decide what gets written to disk.
const (
	taskKindVersion        = "version"
	taskKindLoader         = "loader"
	taskKindJava           = "java"
	taskKindModpack        = "modpack"
	taskKindModpackRepair  = "modpack-repair"
	taskKindInstanceCreate = "instance-create"
	taskKindInstanceCopy   = "instance-copy"
	taskKindRepair         = "repair"
)

// Task lifecycle. "cancelling" is transient: the user asked for a stop and the
// running stage has not observed the context yet.
const (
	taskStatusRunning    = "running"
	taskStatusCancelling = "cancelling"
	taskStatusCompleted  = "completed"
	taskStatusFailed     = "failed"
	taskStatusCancelled  = "cancelled"
)

// ErrTaskBusy reports that the same target already has a task in flight. The
// launcher used to cancel the running install when a second request arrived for
// the same version, which silently destroyed the work the first dialog was
// doing; a second request is now refused instead.
var ErrTaskBusy = errors.New("a download for this target is already running")

// maxFinishedTasks bounds the completed/failed history kept in memory. Running
// tasks are never evicted.
const maxFinishedTasks = 20

// downloadTask is one entry of the download centre list.
type downloadTask struct {
	ID         string
	Kind       string
	VersionID  string
	Name       string
	GameDir    string
	Source     string
	Stage      string
	Status     string
	Attempt    int
	Downloaded int64
	Total      int64
	Error      string
	StartedAt  time.Time
	UpdatedAt  time.Time
	Params     []string
	receipts   []services.ArtifactReceipt
	retry      func() *models.ApiResponse
	retryKnown bool
}

// downloadTaskSpec carries what the caller knows when a task starts. Params is
// the sanitized, credential-free description of the request (project id, version
// id, target directory) and exists so the download centre can explain a task
// and offer a retry without the caller having to keep its own copy.
type downloadTaskSpec struct {
	ID        string
	Kind      string
	VersionID string
	Name      string
	GameDir   string
	Params    map[string]string
	Retry     func() *models.ApiResponse
}

// trackTask registers the start of a download task and returns the live record.
// A task that already finished under the same id is reused rather than replaced:
// a retry must keep the task id the user is looking at and only raise the
// attempt counter, so the download centre row does not jump or reset its
// receipts.
func (a *App) trackTask(spec downloadTaskSpec) *downloadTask {
	a.taskMu.Lock()
	if a.tasks == nil {
		a.tasks = map[string]*downloadTask{}
	}
	now := time.Now()
	task, ok := a.tasks[spec.ID]
	if !ok {
		task = &downloadTask{ID: spec.ID, StartedAt: now}
		a.tasks[spec.ID] = task
		a.taskOrder = append(a.taskOrder, spec.ID)
	}
	task.Kind = spec.Kind
	task.VersionID = spec.VersionID
	if spec.Name != "" {
		task.Name = spec.Name
	}
	if spec.GameDir != "" {
		task.GameDir = spec.GameDir
	}
	if len(spec.Params) > 0 {
		task.Params = task.Params[:0]
		keys := make([]string, 0, len(spec.Params))
		for key := range spec.Params {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			task.Params = append(task.Params, key+"="+spec.Params[key])
		}
	}
	if spec.Retry != nil {
		task.retry = spec.Retry
		task.retryKnown = true
	}
	task.Attempt++
	task.Status = taskStatusRunning
	task.Stage = ""
	task.Downloaded = 0
	task.Total = 0
	task.Error = ""
	task.Source = services.GetDownloadSettings().Source
	task.UpdatedAt = now
	a.evictFinishedLocked()
	started := payloadFor(task.ID, task, map[string]interface{}{
		"stage":      "started",
		"name":       task.Name,
		"downloaded": int64(0),
		"total":      int64(0),
	})
	a.taskMu.Unlock()

	// Announce the row before the first byte moves so a task that fails during
	// the version-JSON fetch still appears in the download centre.
	a.emit("download:progress", started)
	return task
}

// evictFinishedLocked drops the oldest finished tasks once the history grows
// past the cap, keeping the list bounded during a long session.
func (a *App) evictFinishedLocked() {
	for len(a.taskOrder) > maxFinishedTasks {
		removed := false
		for i, id := range a.taskOrder {
			task := a.tasks[id]
			if task == nil || task.Status == taskStatusRunning || task.Status == taskStatusCancelling {
				continue
			}
			delete(a.tasks, id)
			a.taskOrder = append(a.taskOrder[:i], a.taskOrder[i+1:]...)
			removed = true
			break
		}
		if !removed {
			return
		}
	}
}

// setTaskStage records the stage and byte counters of a progress event.
func (a *App) setTaskStage(taskID, stage, name string, downloaded, total int64) {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	task, ok := a.tasks[taskID]
	if !ok {
		return
	}
	task.Stage = stage
	if name != "" {
		task.Name = name
	}
	if downloaded >= 0 {
		task.Downloaded = downloaded
	}
	if total > 0 {
		task.Total = total
	}
	task.UpdatedAt = time.Now()
}

// finishTask records the terminal state of a task.
func (a *App) finishTask(taskID, status, failure string) {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	task, ok := a.tasks[taskID]
	if !ok {
		return
	}
	task.Status = status
	task.Error = failure
	task.UpdatedAt = time.Now()
	a.evictFinishedLocked()
}

// cancelTask marks a running task as cancelling and reports whether it was in a
// state that can be cancelled at all.
func (a *App) cancelTask(taskID string) (bool, string) {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	task, ok := a.tasks[taskID]
	if !ok {
		return false, ""
	}
	if task.Status == taskStatusCompleted || task.Status == taskStatusFailed || task.Status == taskStatusCancelled {
		return false, task.Status
	}
	task.Status = taskStatusCancelling
	task.Stage = "cancelling"
	task.UpdatedAt = time.Now()
	return true, task.Status
}

// markCancelling records the user's cancel request on the task and repeats its
// current counters under the "cancelling" stage, so the download centre row can
// show what is happening without resetting the progress bar. The terminal
// cancelled event still comes from the interrupted binding itself.
func (a *App) markCancelling(taskID string) {
	if requested, _ := a.cancelTask(taskID); !requested {
		return
	}
	task := a.taskByID(taskID)
	if task == nil {
		return
	}
	a.emit("download:progress", a.downloadPayload(taskID, map[string]interface{}{
		"stage":      "cancelling",
		"name":       "",
		"downloaded": task.Downloaded,
		"total":      task.Total,
	}))
}

// addReceipt stores the per-file decision the download path reported. The last
// decision for a path wins, because a file that was fetched and then found to
// overwrite a bad copy is a replacement, not a plain download.
func (a *App) addReceipt(taskID string, receipt services.ArtifactReceipt) {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	task, ok := a.tasks[taskID]
	if !ok {
		return
	}
	for i, existing := range task.receipts {
		if existing.Path == receipt.Path {
			task.receipts[i] = receipt
			return
		}
	}
	task.receipts = append(task.receipts, receipt)
}

// taskSnapshot returns the current download centre list in the order the tasks
// started, with running work first so the list does not shuffle underneath the
// user.
func (a *App) taskSnapshot() []downloadTask {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	out := make([]downloadTask, 0, len(a.taskOrder))
	for _, id := range a.taskOrder {
		if task, ok := a.tasks[id]; ok {
			snapshot := *task
			snapshot.receipts = append([]services.ArtifactReceipt(nil), task.receipts...)
			snapshot.retry = nil
			out = append(out, snapshot)
		}
	}
	return out
}

// taskView is the JSON shape GetDownloadTasks returns.
type taskView struct {
	TaskID     string                     `json:"task_id"`
	Kind       string                     `json:"kind"`
	VersionID  string                     `json:"version_id"`
	Name       string                     `json:"name"`
	GameDir    string                     `json:"game_dir,omitempty"`
	Source     string                     `json:"source,omitempty"`
	Stage      string                     `json:"stage"`
	Status     string                     `json:"status"`
	Attempt    int                        `json:"attempt"`
	Downloaded int64                      `json:"downloaded"`
	Total      int64                      `json:"total"`
	Error      string                     `json:"error,omitempty"`
	Params     []string                   `json:"params,omitempty"`
	Receipts   []services.ArtifactReceipt `json:"receipts"`
	// Retryable tells the download centre whether a retry button can restart
	// this task on its own. A task without safe parameters (the launch-time
	// modpack repair, for instance) is reported as not retryable so the UI
	// offers to go back to the entry that started it instead.
	Retryable bool `json:"retryable"`
	// UpdatedAt is when the task last changed, in epoch milliseconds. A refresh
	// of the list must not overwrite an event the frontend has already applied,
	// so the two views carry the same clock.
	UpdatedAt int64 `json:"updated_at"`
}

// GetDownloadTasks lists the download tasks this session has started, newest
// first, so the download centre can restore its whole state after the user
// navigates away and back: what the task is doing, how far it got, whether it
// can be retried, and what it decided about every file it reached. The receipt
// list belongs to the attempt now on screen: a retry re-records a file under its
// new decision, so a file fetched on the first try that was then replaced on the
// second is listed once, as replaced. It never reads the disk.
func (a *App) GetDownloadTasks() *models.ApiResponse {
	tasks := a.taskSnapshot()
	views := make([]taskView, 0, len(tasks))
	for i := len(tasks) - 1; i >= 0; i-- {
		task := tasks[i]
		views = append(views, taskView{
			TaskID:     task.ID,
			Kind:       task.Kind,
			VersionID:  task.VersionID,
			Name:       task.Name,
			GameDir:    task.GameDir,
			Source:     task.Source,
			Stage:      task.Stage,
			Status:     task.Status,
			Attempt:    task.Attempt,
			Downloaded: task.Downloaded,
			Total:      task.Total,
			Error:      task.Error,
			Params:     task.Params,
			Receipts:   task.receipts,
			Retryable:  task.retryKnown,
			UpdatedAt:  task.UpdatedAt.UnixMilli(),
		})
	}
	return &models.ApiResponse{Success: true, Data: views}
}

// RetryDownload re-runs a finished task under the same task id. The service
// layer decides what actually needs fetching again: artifacts that are complete
// on disk are credited as cached and never retransferred, so a retry after a
// dropped connection only downloads what is still missing or provably wrong.
func (a *App) RetryDownload(taskID string) *models.ApiResponse {
	if taskID == "" {
		return &models.ApiResponse{Success: false, Error: "task_id is required"}
	}
	a.taskMu.Lock()
	task, ok := a.tasks[taskID]
	if !ok {
		a.taskMu.Unlock()
		return &models.ApiResponse{Success: false, Error: "unknown download task"}
	}
	if task.Status == taskStatusRunning || task.Status == taskStatusCancelling {
		a.taskMu.Unlock()
		return busyResponse(taskID)
	}
	if !task.retryKnown || task.retry == nil {
		a.taskMu.Unlock()
		return &models.ApiResponse{Success: false, Error: "this download task cannot be retried"}
	}
	retry := task.retry
	a.taskMu.Unlock()

	go retry()
	return &models.ApiResponse{Success: true, Data: map[string]interface{}{"task_id": taskID, "restarted": true}}
}

// busyResponse is the uniform answer for a second request against a target that
// is already downloading. Data carries the flag so the frontend can show "this
// instance is still downloading" without matching on an error string.
func busyResponse(taskID string) *models.ApiResponse {
	return &models.ApiResponse{
		Success: false,
		Error:   ErrTaskBusy.Error(),
		Data:    map[string]interface{}{"busy": true, "task_id": taskID},
	}
}

// taskProgress returns the progress callback for a tracked task. It records the
// event on the task and forwards it to the frontend, so the download centre and
// the dialog that started the work stay in sync from one emission.
func (a *App) taskProgress(taskID string) func(stage, name string, downloaded, total int64) {
	return func(stage, name string, downloaded, total int64) {
		a.setTaskStage(taskID, stage, name, downloaded, total)
		a.emit("download:progress", a.downloadPayload(taskID, map[string]interface{}{
			"stage":      stage,
			"name":       name,
			"downloaded": downloaded,
			"total":      total,
		}))
	}
}

// downloadPayload fills in the task identity fields every download:progress
// event carries. version_id keeps its exact previous meaning — the key the task
// was started under, which the frontend already cancels by — so listeners that
// predate the download centre are unaffected by the added task_id and attempt
// fields.
func (a *App) downloadPayload(taskID string, fields map[string]interface{}) map[string]interface{} {
	return payloadFor(taskID, a.taskByID(taskID), fields)
}

// payloadFor composes the event payload for a task id from a task record (or a
// snapshot of one). A key with no registered record keeps attempt 1, which is
// what the pre-download-centre events implied, and a nil task keeps the id the
// caller supplied so version_id never goes empty.
func payloadFor(taskID string, task *downloadTask, fields map[string]interface{}) map[string]interface{} {
	payload := make(map[string]interface{}, len(fields)+5)
	attempt := 1
	if task != nil {
		taskID = task.ID
		if task.Attempt > 0 {
			attempt = task.Attempt
		}
		payload["kind"] = task.Kind
		payload["retryable"] = task.retryKnown
	}
	payload["task_id"] = taskID
	payload["version_id"] = taskID
	payload["attempt"] = attempt
	for key, value := range fields {
		payload[key] = value
	}
	return payload
}

func (a *App) taskByID(taskID string) *downloadTask {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	if task, ok := a.tasks[taskID]; ok {
		snapshot := *task
		snapshot.retry = nil
		return &snapshot
	}
	return nil
}
