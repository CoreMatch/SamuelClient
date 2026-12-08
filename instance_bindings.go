package main

// Instance library bindings (spec 0012 §6): create an instance in its own root
// and copy an existing instance into a new root. Both run under the shared
// install-cancel registry, so the existing CancelInstall(taskID) aborts them and
// the service removes its staging folder.

import (
	"fmt"
	"strings"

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
	ctx, entry := a.beginInstall(taskID)
	defer a.finishInstall(taskID, entry)
	progress, log := a.instanceProgress(taskID)
	result, err := services.CreateInstance(ctx, services.InstanceCreateRequest{
		Name: name, MCVersion: versionID, Loader: loader, LoaderVersion: loaderVersion,
	}, a.downloadService(), a.modpackJavaResolver(""), a.registerInstanceDir(), progress, log)
	return instanceResponse(result, err)
}

// CopyInstance duplicates an instance's launch identity into a new isolated
// root. options carries the five copy switches (配置 / 模组 / 资源包 / 光影 / 存档);
// empty version_id copies the instance's own recorded version.
func (a *App) CopyInstance(taskID string, req services.InstanceCopyRequest) *models.ApiResponse {
	if taskID == "" {
		taskID = "instance-" + newClientToken()
	}
	ctx, entry := a.beginInstall(taskID)
	defer a.finishInstall(taskID, entry)
	progress, log := a.instanceProgress(taskID)
	result, err := services.CopyInstance(ctx, req, a.downloadService(), a.registerInstanceDir(), progress, log)
	return instanceResponse(result, err)
}

// instanceProgress wires the stages a copy/install emits to the frontend events.
func (a *App) instanceProgress(taskID string) (services.PackProgress, func(string, string)) {
	progress := func(stage, name string, downloaded, total int64) {
		a.emit("download:progress", map[string]any{
			"version_id": taskID, "stage": stage, "name": name, "downloaded": downloaded, "total": total,
		})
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
