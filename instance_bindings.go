package main

// Instance library bindings (spec 0012 §6): create an instance in its own root
// and copy an existing instance into a new root. Both run under the shared
// install-cancel registry, so the existing CancelInstall(taskID) aborts them and
// the service removes its staging folder.

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"HRPMLW/internal/models"
	"HRPMLW/internal/services"
)

// CreateInstance installs a Minecraft version plus an optional Fabric/Forge
// Loader into a freshly allocated instance root. Data is the service result
// (name, version_id, game_dir, loader); the caller selects that exact row.
func (a *App) CreateInstance(taskID, name, versionID, loader, loaderVersion string) *models.ApiResponse {
	if taskID == "" {
		taskID = "instance-" + newClientToken()
	}
	ctx, entry, busy := a.beginInstall(taskID)
	if busy {
		return busyResponse(taskID)
	}
	defer a.finishInstall(taskID, entry)
	a.trackTask(downloadTaskSpec{
		ID: taskID, Kind: taskKindInstanceCreate, VersionID: versionID,
		Name:   name,
		Params: map[string]string{"instance": name, "version": versionID, "loader": loader, "loader_version": loaderVersion},
		Retry:  func() *models.ApiResponse { return a.CreateInstance(taskID, name, versionID, loader, loaderVersion) },
	})
	progress, log := a.instanceProgress(taskID)
	result, err := services.CreateInstance(ctx, services.InstanceCreateRequest{
		Name: name, MCVersion: versionID, Loader: loader, LoaderVersion: loaderVersion,
	}, a.downloadService(), a.modpackJavaResolver(""), a.registerInstanceDir(), progress, log)
	return a.installResult(ctx, taskID, instanceResponse(result, err))
}

// CopyInstance duplicates an instance's launch identity into a new isolated
// root. options carries the five copy switches (配置 / 模组 / 资源包 / 光影 / 存档);
// empty version_id copies the instance's own recorded version.
func (a *App) CopyInstance(taskID string, req services.InstanceCopyRequest) *models.ApiResponse {
	if taskID == "" {
		taskID = "instance-" + newClientToken()
	}
	ctx, entry, busy := a.beginInstall(taskID)
	if busy {
		return busyResponse(taskID)
	}
	defer a.finishInstall(taskID, entry)
	a.trackTask(downloadTaskSpec{
		ID: taskID, Kind: taskKindInstanceCopy, VersionID: req.VersionID,
		Name: req.Name, GameDir: req.SourceDir,
		Params: map[string]string{"instance": req.Name, "source": req.SourceDir, "version": req.VersionID},
		Retry:  func() *models.ApiResponse { return a.CopyInstance(taskID, req) },
	})
	progress, log := a.instanceProgress(taskID)
	result, err := services.CopyInstance(ctx, req, a.downloadService(), a.registerInstanceDir(), progress, log)
	return a.installResult(ctx, taskID, instanceResponse(result, err))
}

// instanceProgress wires the stages a copy/install emits to the download centre
// record and the frontend events.
func (a *App) instanceProgress(taskID string) (services.PackProgress, func(string, string)) {
	report := a.taskProgress(taskID)
	progress := func(stage, name string, downloaded, total int64) {
		report(stage, name, downloaded, total)
	}
	log := func(source, line string) {
		a.emit("launcher:log", map[string]any{"source": source, "line": line})
	}
	return progress, log
}

// registerInstanceDir registers a new instance root as a scan root. It must not
// use SetGameDir: the default install destination stays exactly as the user set
// it (spec 0012 §6.1).
func (a *App) registerInstanceDir() func(string) error {
	return func(dir string) error {
		if res := a.launcherService.AddGameDir(dir); !res.Success {
			return fmt.Errorf("%s", res.Error)
		}
		return nil
	}
}

func instanceResponse(data any, err error) *models.ApiResponse {
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "instance operation failed"
		}
		return &models.ApiResponse{Success: false, Error: message}
	}
	return &models.ApiResponse{Success: true, Data: data}
}

// repairPlanFor compares one instance root with every authority that speaks for it:
// the version recipe on disk (plus its inherited parent) and, for a launcher-managed
// pack, the repair inventory kept beside the archive. It writes nothing.
func (a *App) repairPlanFor(ctx context.Context, gameDir, versionID string) (*services.RepairPlan, services.PackPlan, error) {
	if !slices.Contains(a.launcherService.GameDirs(), gameDir) {
		return nil, services.PackPlan{}, fmt.Errorf("instance is not a launcher-managed game folder")
	}
	plan, err := a.downloadService().PlanInstanceRepair(ctx, gameDir, versionID)
	if err != nil {
		return nil, services.PackPlan{}, err
	}
	pack, packErr := services.NewModrinthService().PlanManagedPackRepair(ctx, gameDir)
	if packErr != nil {
		// A pack whose inventory cannot be read is reported, not guessed at: the
		// recipe half still stands, but the pack half contributes no verdict.
		plan.Notes = append(plan.Notes, packErr.Error())
	} else if pack.Managed {
		plan.MergeManagedPack(pack)
		plan.Notes = append(plan.Notes, pack.Notes...)
	}
	return plan, pack, nil
}

// GetInstanceRepairPlan is the read half of 补全文件: per-file verdicts for one
// instance root, where counts.actions == 0 means there is nothing to repair.
func (a *App) GetInstanceRepairPlan(gameDir, versionID string) *models.ApiResponse {
	if gameDir == "" || versionID == "" {
		return instanceResponse(nil, fmt.Errorf("game_dir and version_id are required"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	plan, _, err := a.repairPlanFor(ctx, gameDir, versionID)
	return instanceResponse(plan, err)
}

// RepairInstanceFiles is the write half of 补全文件. The plan runs through the same
// staging pipeline an install uses — a temporary name, length and SHA-1 verified,
// then moved into place by rename — so a failed or interrupted fetch leaves the
// previous bytes untouched, and content the player may have edited is never
// overwritten. The report is judged by re-comparing the disk afterwards.
func (a *App) RepairInstanceFiles(taskID, gameDir, versionID string) *models.ApiResponse {
	if gameDir == "" || versionID == "" {
		return instanceResponse(nil, fmt.Errorf("game_dir and version_id are required"))
	}
	// The task is named after the run, but a caller without an id still gets one
	// derived from the root it repairs, so a second request for the same instance is
	// refused instead of letting two runs write over each other.
	if taskID == "" {
		taskID = repairTaskID(gameDir)
	}
	if running := a.runningTaskForDir(gameDir); running != "" {
		return busyResponse(running)
	}
	ctx, entry, busy := a.beginInstall(taskID)
	if busy {
		return busyResponse(taskID)
	}
	defer a.finishInstall(taskID, entry)
	a.trackTask(downloadTaskSpec{
		ID: taskID, Kind: taskKindRepair, VersionID: versionID,
		Name: filepath.Base(gameDir), GameDir: gameDir,
		Params: map[string]string{"game_dir": gameDir, "version": versionID},
		Retry:  func() *models.ApiResponse { return a.RepairInstanceFiles(taskID, gameDir, versionID) },
	})
	progress, log := a.instanceProgress(taskID)
	plan, pack, err := a.repairPlanFor(ctx, gameDir, versionID)
	if err != nil {
		return a.installResult(ctx, taskID, instanceResponse(nil, err))
	}
	report := a.downloadService().RepairPlannedInstanceFiles(ctx, gameDir, plan, progress)
	if pack.Managed && pack.Actions > 0 {
		restored, failures, packErr := services.NewModrinthService().RepairPackFiles(ctx, gameDir, pack,
			a.downloadService(), a.modpackJavaResolver(""), progress, log)
		if packErr != nil {
			failures = append(failures, packErr.Error())
		}
		report.Summary.Restored = restored
		report.Failures = append(report.Failures, failures...)
		switch {
		case len(failures) > 0:
			report.Message = services.RepairMessagePartial
		case restored > 0 && report.Message == services.RepairMessageNoop:
			report.Message = services.RepairMessageRepaired
		}
	}
	return a.installResult(ctx, taskID, instanceResponse(report, nil))
}
