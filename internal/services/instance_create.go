package services

// Creating an instance in its own root (spec 0012 §6.1). Everything is built in
// a staging sibling of the final directory, validated, and only then published
// with a single rename; failure or cancellation removes the staging folder, so
// the library never lists a half-installed instance. Registration goes through
// the caller-supplied hook, which the App wires to AddGameDir (register, but
// never change the default download destination).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// regularFileOnDisk reports that path is an existing regular file of at least
// minSize bytes (0 accepts any size).
func regularFileOnDisk(path string, minSize int64) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() >= minSize
}

// nowUTC stamps instance markers with a stable, locale-free timestamp.
func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

// InstanceMeta is the launcher-owned metadata of an isolated instance root.
type InstanceMeta struct {
	Name          string `json:"name"`
	VersionID     string `json:"version_id"`
	MCVersion     string `json:"mc_version"`
	Loader        string `json:"loader"`
	LoaderVersion string `json:"loader_version"`
	CreatedAt     string `json:"created_at"`
	Origin        string `json:"origin"` // "created" or "copied"
}

// ReadInstanceMeta reports the metadata marker of an isolated instance root.
// A shared .minecraft root or a managed pack has no marker, so ok is false.
func ReadInstanceMeta(gameDir string) (meta InstanceMeta, ok bool) {
	raw, err := os.ReadFile(filepath.Join(gameDir, instanceMarker))
	if err != nil {
		return InstanceMeta{}, false
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return InstanceMeta{}, false
	}
	if strings.TrimSpace(meta.Name) == "" || strings.TrimSpace(meta.VersionID) == "" {
		return InstanceMeta{}, false
	}
	return meta, true
}

// writeInstanceMeta stores the marker through a temp file plus rename so a
// interrupted write cannot leave a truncated marker behind.
func writeInstanceMeta(dir string, meta InstanceMeta) error {
	payload, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, instanceMarker), payload, 0o644)
}

// writeFileAtomic writes through a sibling temp file, verifies the byte count,
// then renames (the mc_assets.go / writePackFile discipline).
func writeFileAtomic(path string, payload []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil && !onWindows() {
		_ = os.Remove(tmpName)
		return err
	}
	info, err := os.Stat(tmpName)
	if err != nil || info.Size() != int64(len(payload)) {
		_ = os.Remove(tmpName)
		if err == nil {
			err = fmt.Errorf("写 %s 长度不符", filepath.Base(path))
		}
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir flushes a directory entry so a published instance survives a crash.
// Failures are not fatal: the content is already on disk.
func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}

// InstanceCreateRequest describes a "创建实例 → 游戏版本" request.
type InstanceCreateRequest struct {
	Name          string `json:"name"`
	MCVersion     string `json:"mc_version"`
	Loader        string `json:"loader"` // vanilla | fabric | forge
	LoaderVersion string `json:"loader_version"`
}

// InstanceCreateResult is returned to the frontend so it can refresh and select
// exactly the new row (root + version id), not "the last version in the list".
type InstanceCreateResult struct {
	InstanceMeta
	GameDir string `json:"game_dir"`
}

// CreateInstance installs vanilla plus an optional Fabric/Forge Loader into a
// freshly allocated instance root, using the existing install services. The
// register hook makes the new root visible to the version scan (App supplies
// AddGameDir, which by itself does not touch the default download target).
func CreateInstance(ctx context.Context, req InstanceCreateRequest, installer packGameInstaller,
	resolveJava PackJavaResolver, register func(string) error, progress PackProgress, logf func(string, string)) (*InstanceCreateResult, error) {

	name, err := InstanceName(req.Name)
	if err != nil {
		return nil, err
	}
	mc := strings.TrimSpace(req.MCVersion)
	if !packVersion.MatchString(mc) {
		return nil, fmt.Errorf("无效的 Minecraft 版本号：%s", req.MCVersion)
	}
	kind := normalizeLoaderKind(req.Loader)
	if kind == "" {
		return nil, fmt.Errorf("未知的加载器：%s", req.Loader)
	}
	loaderVersion := strings.TrimSpace(req.LoaderVersion)
	if kind != "vanilla" && loaderVersion == "" {
		return nil, fmt.Errorf("%s 加载器版本不能为空", kind)
	}
	if installer == nil {
		return nil, errors.New("缺少版本安装服务")
	}

	parent, err := InstancesParent()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, fmt.Errorf("无法创建实例目录：%w", err)
	}
	dirName, err := DeriveInstanceDirName(mc, kind, name, instanceNameTaken(parent, registeredBaseNames()))
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(parent, dirName)
	if err := checkInstancePathLength(filepath.Join(dest, "versions", mc, mc+".jar")); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("实例目录已存在：%s", dirName)
	}
	staging, err := os.MkdirTemp(parent, "."+dirName+".import-")
	if err != nil {
		return nil, fmt.Errorf("无法准备实例暂存目录：%w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(staging)
		}
	}()

	preview := ModpackPreview{
		GameVersion:   mc,
		Loader:        kind,
		LoaderVersion: loaderVersion,
		Name:          name,
	}
	log := func(string, string) {}
	if logf != nil {
		log = logf
	}
	profileID, _, _, err := installPackGame(ctx, staging, preview, installer, resolveJava, progress, log)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	actualLoader := ""
	if kind != "vanilla" {
		actualLoader = profileID
	}
	meta := InstanceMeta{
		Name:          name,
		VersionID:     profileID,
		MCVersion:     mc,
		Loader:        kind,
		LoaderVersion: actualLoader,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Origin:        "created",
	}
	if err := writeInstanceMeta(staging, meta); err != nil {
		return nil, fmt.Errorf("无法写入实例信息：%w", err)
	}
	if err := verifyInstanceLaunchable(staging, profileID); err != nil {
		return nil, err
	}
	syncDir(staging)
	if err := os.Rename(staging, dest); err != nil {
		return nil, fmt.Errorf("无法发布实例目录：%w", err)
	}
	published = true
	syncDir(parent)
	if register != nil {
		if err := register(dest); err != nil {
			// Only the folder this call created is rolled back.
			_ = os.RemoveAll(dest)
			return nil, fmt.Errorf("无法登记实例目录：%w", err)
		}
	}
	result := InstanceCreateResult{InstanceMeta: meta, GameDir: dest}
	return &result, nil
}

// verifyInstanceLaunchable is the pre-publish check required by spec 0012 §6.1:
// the version JSON parses, carries a main class, and a client jar is reachable
// through the inheritance chain.
func verifyInstanceLaunchable(gameDir, versionID string) error {
	launcher := NewLauncherService()
	id := strings.TrimSpace(versionID)
	if id == "" {
		return errors.New("实例缺少版本标识")
	}
	for depth := 0; depth < 8; depth++ {
		meta, err := launcher.loadVersionJSON(id, gameDir)
		if err != nil {
			return fmt.Errorf("实例版本不可启动：%v", err)
		}
		if depth == 0 && strings.TrimSpace(meta.MainClass) == "" {
			return fmt.Errorf("实例版本 %s 缺少主类", id)
		}
		if jar := filepath.Join(gameDir, "versions", id, id+".jar"); regularFileOnDisk(jar, 1) {
			return nil
		}
		parent := strings.TrimSpace(meta.InheritsFrom)
		if parent == "" || parent == id {
			return fmt.Errorf("实例版本 %s 缺少客户端 JAR", id)
		}
		id = parent
	}
	return fmt.Errorf("实例版本 %s 的继承链过深或成环", versionID)
}

// registeredBaseNames lists the folder names of every registered game root, so
// an allocated instance folder never shadows an existing root.
func registeredBaseNames() map[string]bool {
	out := map[string]bool{}
	for _, dir := range NewLauncherService().GameDirs() {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			out[filepath.Base(trimmed)] = true
		}
	}
	return out
}
