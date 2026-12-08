package services

// Copying an instance into its own root (spec 0012 §6.2).
//
// The copy is allow-list driven: the version chain, the run dependencies and the
// five user switches (配置 / 模组 / 资源包 / 光影 / 存档). Nothing else is ever
// read, so logs, crash reports, tmp, launcher profiles, launcher/Microsoft
// account files, screenshots and the extracted native cache cannot leak into the
// new root even when the source is a shared .minecraft directory.
//
// Everything is staged in a sibling temp folder of the instances root and only
// published with one rename once the result is verified; cancellation, failure or
// a rejected entry removes the staging folder, so a half-published instance is
// impossible.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"HRPMLW/internal/models"
)

// InstanceCopyOptions carries the five independent copy switches. Defaults are
// conservative: only 配置 and 模组 start enabled.
type InstanceCopyOptions struct {
	Configs       bool `json:"configs"`
	Mods          bool `json:"mods"`
	ResourcePacks bool `json:"resource_packs"`
	ShaderPacks   bool `json:"shader_packs"`
	Saves         bool `json:"saves"`
}

// DefaultInstanceCopyOptions is the checkbox state a copy dialog starts from.
func DefaultInstanceCopyOptions() InstanceCopyOptions {
	return InstanceCopyOptions{Configs: true, Mods: true}
}

// instanceCopyCategory is one switch: which instance-relative directories and
// root files it owns, and which receipt prefixes it omits for a managed pack.
type instanceCopyCategory struct {
	Name     string
	Dirs     []string
	Files    []string
	Prefixes []string
	Enabled  func(InstanceCopyOptions) bool
}

var instanceCopyCategories = []instanceCopyCategory{
	{Name: "configs", Dirs: []string{"config", "defaultconfigs"}, Files: []string{"options.txt"},
		Prefixes: []string{"config", "defaultconfigs", "options.txt"},
		Enabled:  func(o InstanceCopyOptions) bool { return o.Configs }},
	{Name: "mods", Dirs: []string{"mods"}, Prefixes: []string{"mods"},
		Enabled: func(o InstanceCopyOptions) bool { return o.Mods }},
	{Name: "resource_packs", Dirs: []string{"resourcepacks"}, Prefixes: []string{"resourcepacks"},
		Enabled: func(o InstanceCopyOptions) bool { return o.ResourcePacks }},
	{Name: "shader_packs", Dirs: []string{"shaderpacks"}, Prefixes: []string{"shaderpacks"},
		Enabled: func(o InstanceCopyOptions) bool { return o.ShaderPacks }},
	{Name: "saves", Dirs: []string{"saves"}, Prefixes: []string{"saves"},
		Enabled: func(o InstanceCopyOptions) bool { return o.Saves }},
}

// omittedCopyCategories lists the switches the user turned off.
func omittedCopyCategories(opts InstanceCopyOptions) []string {
	var out []string
	for _, category := range instanceCopyCategories {
		if !category.Enabled(opts) {
			out = append(out, category.Name)
		}
	}
	return out
}

// copyOmissionPrefixes turns the unchecked switches into instance-relative
// prefixes recorded in a copy's repair receipt, so a later repair cannot
// silently restore content the user chose not to copy.
func copyOmissionPrefixes(opts InstanceCopyOptions) []string {
	var out []string
	for _, category := range instanceCopyCategories {
		if category.Enabled(opts) {
			continue
		}
		out = append(out, category.Prefixes...)
	}
	return out
}

// pathOmitted reports an instance-relative (slash) path against omission prefixes.
func pathOmitted(rel string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
			return true
		}
	}
	return false
}

// activePackPaths drops receipt entries a copy deliberately omitted. Missing
// detection uses this so an unchecked switch never turns into a repair request.
func activePackPaths(receipt packReceipt, names []string) []string {
	if len(receipt.Omitted) == 0 {
		return names
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if !pathOmitted(filepath.ToSlash(name), receipt.Omitted) {
			out = append(out, name)
		}
	}
	return out
}

// instanceVersionSafe accepts an installed version id used as a path component:
// a single, non-empty, control-character-free name without separators.
func instanceVersionSafe(id string) bool {
	if id == "" || len(id) > 120 || id != filepath.Base(id) || id == "." || id == ".." {
		return false
	}
	if strings.HasPrefix(id, ".") || strings.HasSuffix(id, ".") || strings.HasSuffix(id, " ") {
		return false
	}
	return !strings.ContainsFunc(id, unicode.IsControl)
}

// dirContains reports whether child lives strictly inside parent.
func dirContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// windowsReparseDir is the seam that rejects Windows junctions and mount points
// (and unreadable directories), whose targets may escape the source root or
// recurse. Tests flip onWindows plus this probe to cover the branch on Linux,
// which is labelled "Windows 语义模拟" there; it is not verified on real Windows.
var windowsReparseDir = func(dir string) bool {
	if !onWindows() {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return true
	}
	mode := info.Mode()
	return mode&os.ModeSymlink != 0 || mode == fs.ModeIrregular
}

// instanceSourceRoot validates the copy source: an existing absolute directory.
func instanceSourceRoot(raw string) (string, error) {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		return "", errors.New("必须指定源实例目录")
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("源实例目录必须是绝对路径")
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("无法读取源实例目录：%v", err)
	}
	if !info.IsDir() {
		return "", errors.New("源实例目录不是文件夹")
	}
	return dir, nil
}

// instanceDependencyFiller is the part of the install service a copy reuses for
// whatever could not be recovered from a local cache.
type instanceDependencyFiller interface {
	DownloadLibraries(ctx context.Context, libraries []BMCLLibrary, libsDir string, progressCallback func(name string, downloaded, total int64)) *models.ApiResponse
	DownloadAssets(ctx context.Context, assetIndex *BMCLAssetIndex, assetsDir string, progressCallback func(name string, downloaded, total int64)) *models.ApiResponse
}

// InstanceCopyRequest is the frontend's copy request.
type InstanceCopyRequest struct {
	SourceDir string              `json:"source_dir"`
	VersionID string              `json:"version_id"`
	Name      string              `json:"name"`
	Options   InstanceCopyOptions `json:"options"`
}

// InstanceCopyResult names the new root so the library can select exactly it.
type InstanceCopyResult struct {
	InstanceMeta
	GameDir string   `json:"game_dir"`
	Managed bool     `json:"managed"`
	Omitted []string `json:"omitted"`
}

// CopyInstance duplicates the launch identity of an instance into a new isolated
// root. `register` makes the copy visible to the version scan (App supplies
// AddGameDir, which never changes the default download destination).
func CopyInstance(ctx context.Context, req InstanceCopyRequest, deps instanceDependencyFiller,
	register func(string) error, progress PackProgress, logf func(string, string)) (*InstanceCopyResult, error) {

	name, err := InstanceName(req.Name)
	if err != nil {
		return nil, err
	}
	sourceDir, err := instanceSourceRoot(req.SourceDir)
	if err != nil {
		return nil, err
	}
	sourceMeta, hasMeta := ReadInstanceMeta(sourceDir)
	pack, managed := ReadModpackInstance(sourceDir)
	versionID := strings.TrimSpace(req.VersionID)
	if versionID == "" {
		if managed {
			versionID = pack.VersionID
		} else if hasMeta {
			versionID = sourceMeta.VersionID
		}
	}
	if !instanceVersionSafe(versionID) {
		return nil, fmt.Errorf("无效的实例版本标识：%s", req.VersionID)
	}
	if managed && versionID != pack.VersionID {
		return nil, fmt.Errorf("受管整合包实例只能复制其自身版本 %s", pack.VersionID)
	}

	launcher := NewLauncherService()
	profiles, ids, err := instanceVersionChain(launcher, sourceDir, versionID)
	if err != nil {
		return nil, err
	}
	mc := ids[len(ids)-1]
	kind := copyLoaderKind(sourceMeta, profiles[0])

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
	if sameGameDir(dest, sourceDir) || dirContains(sourceDir, dest) || dirContains(dest, sourceDir) {
		return nil, errors.New("源目录与目标目录重叠，已拒绝复制")
	}
	staging, err := os.MkdirTemp(parent, "."+dirName+".copy-")
	if err != nil {
		return nil, fmt.Errorf("无法准备实例暂存目录：%w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(staging)
		}
	}()

	cases := caseTracker{}
	for _, category := range instanceCopyCategories {
		if !category.Enabled(req.Options) {
			continue
		}
		// Cancellation is honoured between categories as well as inside a walk.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if progress != nil {
			progress("copy", category.Name, 0, 0)
		}
		for _, rel := range category.Dirs {
			if _, err := mirrorTree(ctx, sourceDir, staging, rel, copyDeep, cases); err != nil {
				return nil, fmt.Errorf("复制 %s 失败：%v", category.Name, err)
			}
		}
		for _, rel := range category.Files {
			if err := copySingleFile(sourceDir, staging, rel, cases); err != nil {
				return nil, fmt.Errorf("复制 %s 失败：%v", category.Name, err)
			}
		}
	}
	for _, id := range ids {
		if err := copyVersionDir(sourceDir, staging, id, cases); err != nil {
			return nil, err
		}
	}
	if err := stageLibraries(ctx, sourceDir, staging, profiles, deps, progress, cases); err != nil {
		return nil, err
	}
	if err := stageAssets(ctx, sourceDir, staging, profiles, deps, progress, cases); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	meta := InstanceMeta{
		Name:          name,
		VersionID:     versionID,
		MCVersion:     mc,
		Loader:        kind,
		LoaderVersion: sourceMeta.LoaderVersion,
		CreatedAt:     nowUTC(),
		Origin:        "copied",
	}
	log := func(string, string) {}
	if logf != nil {
		log = logf
	}
	if managed {
		if err := stageModpackCopy(ctx, sourceDir, staging, pack, meta, req.Options, log); err != nil {
			return nil, err
		}
	} else if err := writeInstanceMeta(staging, meta); err != nil {
		return nil, fmt.Errorf("无法写入实例信息：%w", err)
	}
	if err := verifyInstanceLaunchable(staging, versionID); err != nil {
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
	return &InstanceCopyResult{
		InstanceMeta: meta,
		GameDir:      dest,
		Managed:      managed,
		Omitted:      omittedCopyCategories(req.Options),
	}, nil
}

// instanceVersionChain loads the profile plus its inheritsFrom chain from the
// source root, returning the parsed profiles (profile first) and their ids.
func instanceVersionChain(launcher *LauncherService, sourceDir, versionID string) ([]*BMCLVersionJSON, []string, error) {
	var (
		profiles []*BMCLVersionJSON
		ids      []string
	)
	id := versionID
	for depth := 0; depth < 8; depth++ {
		meta, err := launcher.loadVersionJSON(id, sourceDir)
		if err != nil {
			if depth == 0 {
				return nil, nil, fmt.Errorf("源实例缺少版本说明 versions/%s/%s.json", id, id)
			}
			return nil, nil, fmt.Errorf("源实例缺少被继承的版本说明 versions/%s/%s.json", id, id)
		}
		profiles = append(profiles, meta)
		ids = append(ids, id)
		parent := strings.TrimSpace(meta.InheritsFrom)
		if parent == "" {
			return profiles, ids, nil
		}
		if !instanceVersionSafe(parent) {
			return nil, nil, fmt.Errorf("源实例的继承版本标识无效：%s", parent)
		}
		for _, seen := range ids {
			if seen == parent {
				return nil, nil, fmt.Errorf("源实例版本 %s 的继承链成环", versionID)
			}
		}
		id = parent
	}
	return nil, nil, fmt.Errorf("源实例版本 %s 的继承链过深", versionID)
}

// copyLoaderKind derives the loader token used in the instance folder name.
func copyLoaderKind(meta InstanceMeta, profile *BMCLVersionJSON) string {
	if kind := normalizeLoaderKind(meta.Loader); kind != "" && kind != "vanilla" {
		return kind
	}
	id := strings.ToLower(profile.ID)
	switch {
	case strings.Contains(id, "fabric"):
		return "fabric"
	case strings.Contains(id, "forge"):
		return "forge"
	case strings.Contains(id, "quilt"):
		return "quilt"
	case strings.Contains(id, "neoforge"), strings.Contains(id, "neo"):
		return "neoforge"
	}
	if strings.TrimSpace(profile.InheritsFrom) != "" {
		return "loader"
	}
	return "vanilla"
}

// caseTracker records copied instance-relative paths so a Windows destination
// never receives two names that differ only by case (or only by a trailing
// dot/space). On Linux both names stay distinct and are copied, which preserves
// case-sensitive semantics.
type caseTracker map[string]string

func (c caseTracker) add(rel string) error {
	lower := strings.ToLower(strings.TrimRight(rel, ". "))
	if onWindows() {
		if previous, ok := c[lower]; ok && previous != rel {
			return fmt.Errorf("%s 与 %s 仅大小写或尾点不同，Windows 目录无法同时容纳", previous, rel)
		}
	}
	c[lower] = rel
	return nil
}

// mirrorMode selects how one tree is brought into staging.
type mirrorMode int

const (
	// copyDeep duplicates bytes: user content, version files and libraries must
	// be independently writable, because the existing download path rewrites a
	// destination file in place (os.Create) and a shared inode would corrupt the
	// source.
	copyDeep mirrorMode = iota
	// linkObjects hard-links asset objects only, then skips a file it cannot
	// link: objects are content-addressed and are written exclusively through
	// create-temp-plus-rename, so a link is safe and the verified download path
	// fetches whatever a filesystem without hardlinks leaves out.
	linkObjects
)

// mirrorTree copies a source subdirectory into the same relative place under
// staging, rejecting links, special files and Windows reparse directories.
func mirrorTree(ctx context.Context, sourceDir, staging, relDir string, mode mirrorMode, cases caseTracker) (int, error) {
	root := filepath.Join(sourceDir, filepath.FromSlash(relDir))
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("%s 不是文件夹", relDir)
	}
	if windowsReparseDir(root) {
		return 0, fmt.Errorf("%s 是 Windows 重解析目录，拒绝复制", relDir)
	}
	copied := 0
	err = filepath.WalkDir(root, func(entry string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, entry)
		if err != nil {
			return err
		}
		outRel := path.Clean(path.Join(filepath.ToSlash(relDir), filepath.ToSlash(rel)))
		target := filepath.Join(staging, filepath.FromSlash(outRel))
		if d.IsDir() {
			if outRel != filepath.ToSlash(relDir) && windowsReparseDir(entry) {
				return fmt.Errorf("%s 是 Windows 重解析目录，拒绝复制", outRel)
			}
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("%s 不是普通文件（链接或特殊文件），拒绝复制", outRel)
		}
		if err := cases.add(outRel); err != nil {
			return err
		}
		info, err := os.Lstat(entry)
		if err != nil {
			return err
		}
		if mode == linkObjects {
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if _, err := os.Lstat(target); err == nil {
				return nil
			}
			if err := os.Link(entry, target); err == nil {
				copied++
				return nil
			}
			// No usable hardlink: leave the gap to the verified download path.
			return nil
		}
		if err := copyFileTo(entry, target, info.Size()); err != nil {
			return err
		}
		copied++
		return nil
	})
	return copied, err
}

// copySingleFile copies one root-relative file (options.txt) when present.
func copySingleFile(sourceDir, staging, rel string, cases caseTracker) error {
	src := filepath.Join(sourceDir, filepath.FromSlash(rel))
	info, err := os.Lstat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件，拒绝复制", rel)
	}
	if err := cases.add(rel); err != nil {
		return err
	}
	return copyFileTo(src, filepath.Join(staging, filepath.FromSlash(rel)), info.Size())
}

// copyVersionDir copies versions/<id>/ top-level files (profile, jar, loader
// artifacts). Sub-directories are the extracted native cache and are skipped.
func copyVersionDir(sourceDir, staging, id string, cases caseTracker) error {
	srcDir := filepath.Join(sourceDir, "versions", id)
	dstDir := filepath.Join(staging, "versions", id)
	entries, err := os.ReadDir(srcDir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("源实例缺少版本目录 versions/%s", id)
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	have := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || skipVersionFile(name) {
			continue
		}
		rel := path.Join("versions", id, name)
		if err := cases.add(rel); err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if err := copyFileTo(filepath.Join(srcDir, name), filepath.Join(dstDir, name), info.Size()); err != nil {
			return err
		}
		have[name] = true
	}
	if !have[id+".json"] {
		return fmt.Errorf("源实例缺少版本说明 versions/%s/%s.json", id, id)
	}
	return nil
}

// skipVersionFile drops the junk an install may leave beside a profile.
func skipVersionFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, ".") || strings.HasSuffix(lower, ".old") ||
		strings.HasSuffix(lower, ".bak") || strings.HasSuffix(lower, ".log")
}

// libraryRelPath is the instance-relative path of a library artifact.
func libraryRelPath(lib BMCLLibrary) string {
	if rel := strings.TrimSpace(filepath.ToSlash(lib.Downloads.Artifact.Path)); rel != "" && fs.ValidPath(rel) {
		return rel
	}
	parts := strings.Split(lib.Name, ":")
	if len(parts) != 3 {
		return ""
	}
	return path.Join(strings.ReplaceAll(parts[0], ".", "/"), parts[1], parts[2], parts[1]+"-"+parts[2]+".jar")
}

// stageLibraries reuses library jars already on disk (source first, then the
// other registered roots) and sends the remainder through the existing download
// path. A jar that still cannot be obtained aborts the copy with its exact path.
func stageLibraries(ctx context.Context, sourceDir, staging string, profiles []*BMCLVersionJSON,
	deps instanceDependencyFiller, progress PackProgress, cases caseTracker) error {

	var libraries []BMCLLibrary
	for _, profile := range profiles {
		libraries = append(libraries, profile.Libraries...)
	}
	wanted := map[string]int64{}
	for _, lib := range libraries {
		if !shouldDownloadLibrary(lib) {
			continue
		}
		rel := libraryRelPath(lib)
		if rel == "" {
			continue
		}
		if err := cases.add(path.Join("libraries", rel)); err != nil {
			return err
		}
		wanted[rel] = lib.Downloads.Artifact.Size
	}
	caches := []string{sourceDir}
	for _, root := range NewLauncherService().GameDirs() {
		if !sameGameDir(root, sourceDir) {
			caches = append(caches, root)
		}
	}
	var missing []string
	for _, rel := range sortedKeys(wanted) {
		dst := filepath.Join(staging, "libraries", filepath.FromSlash(rel))
		if regularFileOnDisk(dst, 1) {
			continue
		}
		placed := false
		for _, root := range caches {
			src := filepath.Join(root, "libraries", filepath.FromSlash(rel))
			info, err := os.Lstat(src)
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				continue
			}
			// A cached jar whose size disagrees with the manifest is not trusted;
			// it falls through to the verified download path.
			if size := wanted[rel]; size > 0 && info.Size() != size {
				continue
			}
			if err := copyFileTo(src, dst, info.Size()); err != nil {
				return err
			}
			placed = true
			break
		}
		if !placed {
			missing = append(missing, rel)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if deps == nil {
		return fmt.Errorf("以下运行库在本地不可用且没有可用的下载服务：%s", strings.Join(missing, ", "))
	}
	var libProgress func(name string, downloaded, total int64)
	if progress != nil {
		libProgress = func(name string, downloaded, total int64) { progress("library", name, downloaded, total) }
	}
	if resp := deps.DownloadLibraries(ctx, libraries, filepath.Join(staging, "libraries"), libProgress); resp != nil && !resp.Success {
		return fmt.Errorf("补齐运行库失败：%s", resp.Error)
	}
	for _, rel := range missing {
		if !regularFileOnDisk(filepath.Join(staging, "libraries", filepath.FromSlash(rel)), 1) {
			return fmt.Errorf("运行库无法补齐：libraries/%s", rel)
		}
	}
	return nil
}

// stageAssets mirrors the asset index files and hard-links objects where the
// filesystem allows it; the verified download path fills the remaining gaps.
func stageAssets(ctx context.Context, sourceDir, staging string, profiles []*BMCLVersionJSON,
	deps instanceDependencyFiller, progress PackProgress, cases caseTracker) error {

	if _, err := mirrorTree(ctx, sourceDir, staging, "assets/indexes", copyDeep, cases); err != nil {
		return err
	}
	if _, err := mirrorTree(ctx, sourceDir, staging, "assets/objects", linkObjects, cases); err != nil {
		return err
	}
	var index *BMCLAssetIndex
	for _, profile := range profiles {
		if strings.TrimSpace(profile.AssetIndex.ID) != "" {
			clone := profile.AssetIndex
			index = &clone
			break
		}
	}
	if index == nil {
		return nil
	}
	if deps == nil {
		return nil
	}
	var assetProgress func(name string, downloaded, total int64)
	if progress != nil {
		assetProgress = func(name string, downloaded, total int64) { progress("asset", name, downloaded, total) }
	}
	if resp := deps.DownloadAssets(ctx, index, filepath.Join(staging, "assets"), assetProgress); resp != nil && !resp.Success {
		return fmt.Errorf("补齐资源文件失败：%s", resp.Error)
	}
	return nil
}

// stageModpackCopy gives a managed-pack copy its own identity: a receipt that
// lists only the files the copy actually holds, omission prefixes for the
// unchecked switches, and the source archive re-verified by fingerprint when this
// machine still has it. No credential and no absolute source path is written.
func stageModpackCopy(ctx context.Context, sourceDir, staging string, pack ModpackInstance,
	meta InstanceMeta, opts InstanceCopyOptions, log func(string, string)) error {

	raw, err := os.ReadFile(filepath.Join(sourceDir, filepath.FromSlash(packReceiptPath)))
	if err != nil {
		return errors.New("受管整合包实例缺少修复收据，已拒绝复制")
	}
	if len(raw) > maxPackReceipt {
		return errors.New("受管整合包实例的修复收据过大，已拒绝复制")
	}
	var source packReceipt
	if err := json.Unmarshal(raw, &source); err != nil ||
		!packVersion.MatchString(source.Preview.GameVersion) || source.Preview.Fingerprint == "" {
		return errors.New("受管整合包实例的修复收据无效，已拒绝复制")
	}
	omitted := copyOmissionPrefixes(opts)

	preview := source.Preview
	preview.Options = nil
	preview.Name = meta.Name
	src := source.Source
	src.LocalPath = ""
	receipt := packReceipt{
		Preview:   preview,
		Source:    src,
		Options:   source.Options,
		JavaMajor: source.JavaMajor,
		GameFiles: stagedRunFiles(staging),
		PackFiles: stagedPackFiles(staging, activePackPaths(source, source.PackFiles)),
		Omitted:   omitted,
	}
	if len(receipt.GameFiles) == 0 {
		return errors.New("副本没有可记录的运行文件，已拒绝发布")
	}
	archive := filepath.Join(sourceDir, filepath.FromSlash(packArchivePath))
	if info, err := os.Lstat(archive); err == nil && info.Mode().IsRegular() {
		target := filepath.Join(staging, filepath.FromSlash(packArchivePath))
		if err := copyFileTo(archive, target, info.Size()); err != nil {
			return err
		}
		digest, err := fileSHA256(target)
		if err != nil {
			return fmt.Errorf("无法校验来源整合包归档：%v", err)
		}
		if digest != receipt.Preview.Fingerprint {
			return fmt.Errorf("来源整合包归档与修复收据不符（%s），已拒绝复制", packArchivePath)
		}
		log("info", "复制实例：已重新校验来源整合包归档指纹")
	} else {
		// No archive on this machine: the receipt alone decides, so a copy is not
		// reported as needing repair just because the archive is absent.
		log("warn", "复制实例：来源整合包归档不可用，改用修复收据判定")
	}
	if err := writeCopyReceipt(ctx, staging, receipt); err != nil {
		return fmt.Errorf("无法写入修复收据：%w", err)
	}
	marker, err := json.MarshalIndent(ModpackInstance{Name: meta.Name, VersionID: meta.VersionID, Managed: true}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(staging, packMarker), marker, 0o644); err != nil {
		return fmt.Errorf("无法写入实例标记：%w", err)
	}
	return nil
}

// stagedRunFiles lists the run files a copy really holds, mirroring the
// walk makePackReceipt performs after a fresh install.
func stagedRunFiles(staging string) []string {
	var out []string
	for _, top := range []string{"versions", "libraries", "assets"} {
		root := filepath.Join(staging, top)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		_ = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			rel, relErr := filepath.Rel(staging, file)
			if relErr != nil {
				return relErr
			}
			out = append(out, filepath.ToSlash(rel))
			return nil
		})
	}
	sort.Strings(out)
	return out
}

// stagedPackFiles keeps receipt-listed pack files that exist in the copy, so a
// launch check never demands content that was deliberately left out.
func stagedPackFiles(staging string, names []string) []string {
	var out []string
	for _, name := range names {
		name = filepath.ToSlash(strings.TrimSpace(name))
		if name == "" || !safePackPath(name) || !packDestination(name) {
			continue
		}
		if regularFileOnDisk(filepath.Join(staging, filepath.FromSlash(name)), 1) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// writeCopyReceipt stores the copy's receipt inside its own .samuel-modpack
// directory through the pack sandbox writer (O_EXCL, size, rename).
func writeCopyReceipt(ctx context.Context, staging string, receipt packReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil || len(data) > maxPackReceipt {
		return errors.New("副本的修复收据过大")
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer root.Close()
	return writePackFile(ctx, root, packReceiptPath, strings.NewReader(string(data)), int64(len(data)), false, nil)
}

// fileSHA256 fingerprints a staged file.
func fileSHA256(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}

// copyFileTo streams src into dst through a temp file, verifies the size and
// renames. Source permissions are carried over best-effort.
func copyFileTo(src, dst string, size int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", filepath.Base(src))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	written, err := os.Stat(tmpName)
	if err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if size > 0 && written.Size() != size {
		_ = os.Remove(tmpName)
		return fmt.Errorf("复制 %s 后大小不符", filepath.Base(dst))
	}
	if err := os.Chmod(tmpName, info.Mode().Perm()); err != nil && !onWindows() {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func sortedKeys(values map[string]int64) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
