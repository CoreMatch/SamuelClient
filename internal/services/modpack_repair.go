package services

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	packRepairDir   = ".samuel-modpack"
	packReceiptPath = packRepairDir + "/receipt.json"
	packArchivePath = packRepairDir + "/source.mrpack"
	maxPackReceipt  = 32 << 20
)

type packReceipt struct {
	Preview   ModpackPreview `json:"pack"`
	Source    ModpackSource  `json:"source"`
	Options   []string       `json:"options"`
	JavaMajor int            `json:"java_major"`
	GameFiles []string       `json:"game_files"`
	PackFiles []string       `json:"pack_files"`
	// Omitted lists instance-relative prefixes a *copied* pack deliberately did
	// not bring over (an unchecked copy switch). Missing detection skips these,
	// so a copy never regains content the user excluded.
	Omitted []string `json:"omitted_prefixes,omitempty"`
}

func makePackReceipt(dir string, pack *modpackArchive, source ModpackSource, options []string, selected map[string]bool, major int) (packReceipt, error) {
	source.LocalPath = ""
	preview := pack.preview
	preview.Options = nil
	receipt := packReceipt{Preview: preview, Source: source, Options: options, JavaMajor: major}
	for _, top := range []string{"versions", "libraries", "assets"} {
		root := filepath.Join(dir, top)
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		if err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dir, file)
			if err != nil {
				return err
			}
			receipt.GameFiles = append(receipt.GameFiles, filepath.ToSlash(rel))
			return nil
		}); err != nil {
			return receipt, err
		}
	}
	files := map[string]bool{}
	for _, file := range pack.files {
		if file.Env["client"] != "optional" || selected[file.Path] {
			files[file.Path] = true
		}
	}
	for _, layer := range pack.overrides {
		for _, entry := range layer {
			_, name, _ := strings.Cut(entry.Name, "/")
			files[name] = true
		}
	}
	for name := range files {
		receipt.PackFiles = append(receipt.PackFiles, name)
	}
	slices.Sort(receipt.PackFiles)
	return receipt, nil
}

func writePackReceipt(ctx context.Context, dir string, archive *os.File, receipt packReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil || len(data) > maxPackReceipt {
		return fmt.Errorf("could not create a repair inventory for this modpack")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := writePackFile(ctx, root, packArchivePath, archive, info.Size(), false, nil); err != nil {
		return err
	}
	return writePackFile(ctx, root, packReceiptPath, strings.NewReader(string(data)), int64(len(data)), false, nil)
}

func gamePackPath(name string) bool {
	top, _, _ := strings.Cut(name, "/")
	return safePackPath(name) && (top == "versions" || top == "libraries" || top == "assets")
}

func findMissingPackFiles(ctx context.Context, root *os.Root, names []string, valid func(string) bool, allowDisabled bool) (map[string]bool, error) {
	missing := map[string]bool{}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !valid(name) {
			return nil, fmt.Errorf("invalid repair path %q", name)
		}
		local, err := filepath.Localize(name)
		if err != nil {
			return nil, err
		}
		info, err := root.Lstat(local)
		if err == nil && info.Mode().IsRegular() {
			continue
		}
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("cannot repair non-regular or inaccessible file %q: %v", name, err)
		}
		if allowDisabled && path.Dir(name) == "mods" && strings.EqualFold(path.Ext(name), ".jar") {
			if backup, err := root.Lstat(local + ".bak"); err == nil && backup.Mode().IsRegular() {
				continue
			}
		}
		missing[name] = true
	}
	return missing, nil
}

// PrepareModpackLaunch checks the inventory even if the selected profile is
// missing. Repair stages new files first and never overwrites existing ones.
func (s *ModrinthService) PrepareModpackLaunch(ctx context.Context, dir string, pack ModpackInstance, installer packGameInstaller,
	resolveJava PackJavaResolver, progress PackProgress, log func(string, string)) (string, error) {
	if !pack.Managed {
		launcher := NewLauncherService()
		meta, err := launcher.loadVersionJSON(pack.VersionID, dir)
		if err != nil {
			return "", err
		}
		if packVersion.MatchString(meta.InheritsFrom) {
			meta, err = launcher.loadVersionJSON(meta.InheritsFrom, dir)
			if err != nil {
				return "", err
			}
		}
		return resolveJava(ctx, meta.JavaVersion.MajorVersion, progress)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(packReceiptPath)
	if err != nil {
		return "", err
	}
	var receipt packReceipt
	err = json.NewDecoder(io.LimitReader(f, maxPackReceipt)).Decode(&receipt)
	_ = f.Close()
	p := receipt.Preview
	if err != nil || !packVersion.MatchString(p.GameVersion) ||
		(p.Loader != "vanilla" && ((p.Loader != "forge" && p.Loader != "fabric") || !packLoaderVersion.MatchString(p.LoaderVersion))) {
		return "", fmt.Errorf("invalid modpack repair inventory")
	}
	game, err := findMissingPackFiles(ctx, root, activePackPaths(receipt, receipt.GameFiles), gamePackPath, false)
	if err != nil {
		return "", err
	}
	content, err := findMissingPackFiles(ctx, root, activePackPaths(receipt, receipt.PackFiles), packDestination, true)
	if err != nil {
		return "", err
	}
	java, err := resolveJava(ctx, receipt.JavaMajor, progress)
	if err != nil || (len(game) == 0 && len(content) == 0) {
		return java, err
	}

	if err := s.stageAndCopyPackRepair(ctx, root, dir, pack.Name, receipt, game, content, nil,
		installer, java, pack.VersionID, progress, log); err != nil {
		return java, err
	}
	return java, nil
}

// stageAndCopyPackRepair is the single pack publish path: everything is staged
// outside the instance root by the same install pipeline an install uses, then
// copied in. A staged file only replaces an existing one when the caller listed it
// in replace, so content the player edited is never overwritten by a repair.
func (s *ModrinthService) stageAndCopyPackRepair(ctx context.Context, root *os.Root, dir, label string,
	receipt packReceipt, game, content, replace map[string]bool, installer packGameInstaller, java, profile string,
	progress PackProgress, log func(string, string)) error {
	if len(game)+len(content) == 0 {
		return nil
	}
	progress("pack-repair", label, 0, 0)
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".repair-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if len(game) > 0 {
		installed, _, _, err := installPackGame(ctx, stage, receipt.Preview, installer,
			func(context.Context, int, PackProgress) (string, error) { return java, nil }, progress, log)
		if err != nil {
			return err
		}
		if profile != "" && installed != profile {
			return fmt.Errorf("repaired launch profile %q does not match %q", installed, profile)
		}
	}
	if len(content) > 0 {
		if err := s.stagePackRepair(ctx, root, stage, receipt, content, progress); err != nil {
			return err
		}
	}
	var done int64
	total := int64(len(game) + len(content))
	for _, files := range []map[string]bool{game, content} {
		for name := range files {
			if replace[name] {
				err = replacePackFile(ctx, root, stage, name)
			} else {
				err = copyMissingPackFile(ctx, root, stage, name)
			}
			if err != nil {
				return fmt.Errorf("restore %q: %w", name, err)
			}
			done++
			progress("pack-repair", label, done, total)
		}
	}
	return nil
}

func (s *ModrinthService) stagePackRepair(ctx context.Context, root *os.Root, stage string, receipt packReceipt, missing map[string]bool, progress PackProgress) error {
	var archive *modpackArchive
	f, parsed, err := readCachedPackArchive(ctx, root)
	if os.IsNotExist(err) && receipt.Source.ProjectID != "" {
		f, archive, err = s.openModpack(ctx, receipt.Source, progress)
		if err != nil {
			return err
		}
		defer closePack(f)
	} else if err != nil {
		return err
	} else {
		archive, f = parsed, f
		defer f.Close()
	}
	if archive.preview.Fingerprint != receipt.Preview.Fingerprint {
		return fmt.Errorf("modpack repair archive checksum mismatch")
	}
	// An override is the final content for its path; repairing that file
	// does not require downloading the superseded base file.
	overrides := map[string]bool{}
	for i, layer := range archive.overrides {
		archive.overrides[i] = slices.DeleteFunc(layer, func(entry *zip.File) bool {
			_, name, _ := strings.Cut(entry.Name, "/")
			if missing[name] {
				overrides[name] = true
			}
			return !missing[name]
		})
	}
	archive.files = slices.DeleteFunc(archive.files, func(file modpackFile) bool {
		return !missing[file.Path] || overrides[file.Path]
	})
	selected := map[string]bool{}
	for _, name := range receipt.Options {
		selected[name] = true
	}
	return s.installModpackContent(ctx, stage, archive, selected, progress)
}

func copyMissingPackFile(ctx context.Context, root *os.Root, stage, name string) error {
	file, err := os.Open(filepath.Join(stage, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("repair source is not a regular file")
	}
	if err := writePackFile(ctx, root, name, file, info.Size(), false, nil); os.IsExist(err) {
		local, localErr := filepath.Localize(name)
		if localErr == nil {
			if existing, statErr := root.Lstat(local); statErr == nil && existing.Mode().IsRegular() {
				return nil
			}
		}
		return err
	} else {
		return err
	}
}

// replacePackFile publishes a staged file over one the repair proved wrong. The
// bytes land beside the target inside the instance root and only then move by
// rename, so a failed or interrupted copy leaves the previous file intact instead
// of a truncated one, and a locked target (Windows) fails without losing anything.
func replacePackFile(ctx context.Context, root *os.Root, stage, name string) error {
	local, err := filepath.Localize(name)
	if err != nil {
		return err
	}
	source, err := os.Open(filepath.Join(stage, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("repair source is not a regular file")
	}
	dir := filepath.Dir(local)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	temp := filepath.Join(dir, ".samuel-repair-"+filepath.Base(local))
	_ = root.Remove(temp)
	target, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(target, packReader{ctx: ctx, Reader: io.LimitReader(source, info.Size()+1)})
	closeErr := target.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr == nil && written != info.Size() {
		copyErr = fmt.Errorf("expected %d bytes, read %d", info.Size(), written)
	}
	if copyErr != nil {
		_ = root.Remove(temp)
		return copyErr
	}
	if err := root.Rename(temp, local); err != nil {
		_ = root.Remove(temp)
		return err
	}
	return nil
}

// readCachedPackArchive opens the archive a managed instance keeps beside its
// receipt and hashes it while reading, so the caller can prove the archive really
// belongs to the pack before trusting anything it lists.
func readCachedPackArchive(ctx context.Context, root *os.Root) (*os.File, *modpackArchive, error) {
	f, err := root.Open(packArchivePath)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPackArchive {
		_ = f.Close()
		return nil, nil, fmt.Errorf("invalid cached modpack archive")
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, packReader{ctx: ctx, Reader: io.LimitReader(f, maxPackArchive+1)}); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	archive, err := parseModpack(z)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	archive.preview.Fingerprint = fmt.Sprintf("%x", digest.Sum(nil))
	return f, archive, nil
}

// readPackReceipt loads the inventory a managed instance carries. The bool answers
// "is this a managed pack", which is not the same question as a broken receipt.
func readPackReceipt(dir string) (packReceipt, bool, error) {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(packReceiptPath)))
	if err != nil {
		if os.IsNotExist(err) {
			return packReceipt{}, false, nil
		}
		return packReceipt{}, false, err
	}
	if len(raw) > maxPackReceipt {
		return packReceipt{}, false, fmt.Errorf("modpack repair inventory too large")
	}
	var receipt packReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return packReceipt{}, false, fmt.Errorf("unreadable modpack repair inventory: %w", err)
	}
	if !packVersion.MatchString(receipt.Preview.GameVersion) ||
		(receipt.Preview.Loader != "vanilla" && ((receipt.Preview.Loader != "forge" && receipt.Preview.Loader != "fabric") ||
			!packLoaderVersion.MatchString(receipt.Preview.LoaderVersion))) {
		return packReceipt{}, false, fmt.Errorf("invalid modpack repair inventory")
	}
	return receipt, true, nil
}

// PackPlan is the managed-pack half of a 补全文件 plan (spec 0012 §7 E2). The
// receipt is kept inside so the caller cannot repair against a list that has
// drifted from the inventory it was built from.
type PackPlan struct {
	Managed          bool         `json:"managed"`
	VersionID        string       `json:"version_id,omitempty"`
	ArchiveAvailable bool         `json:"archive_available"`
	Items            []RepairItem `json:"items"`
	Notes            []string     `json:"notes,omitempty"`
	Actions          int          `json:"actions"`

	dir     string
	receipt packReceipt
}

// packExpectation is one inventory entry as the pack comparison sees it.
type packExpectation struct {
	rel        string
	size       int64
	sha1       string
	restorable bool // a source exists that can supply the file
	overwrite  bool // a proven mismatch may be replaced (game data only)
}

// PlanManagedPackRepair compares a launcher-managed instance with the inventory it
// carries. Absence is provable from the inventory alone; an existing file is only
// called corrupt when the pack archive it came from can be read and pins its hash.
// With no archive the plan says "unverifiable" instead of asking for a repair,
// because a receipt that records an installed mod says nothing about its bytes.
func (s *ModrinthService) PlanManagedPackRepair(ctx context.Context, dir string) (PackPlan, error) {
	plan := PackPlan{dir: dir}
	receipt, managed, err := readPackReceipt(dir)
	if err != nil || !managed {
		return plan, err
	}
	plan.Managed, plan.receipt = true, receipt
	if pack, ok := ReadModpackInstance(dir); ok {
		plan.VersionID = pack.VersionID
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return plan, err
	}
	defer root.Close()

	var archive *modpackArchive
	f, parsed, err := readCachedPackArchive(ctx, root)
	switch {
	case err == nil:
		archive, plan.ArchiveAvailable = parsed, true
		defer f.Close()
	case os.IsNotExist(err):
		plan.Notes = append(plan.Notes, "no cached pack archive: the inventory can only prove that a file is absent")
	default:
		plan.Notes = append(plan.Notes, fmt.Sprintf("cached pack archive unusable: %v", err))
	}
	// A remote project id is a source too, so an absent file is still restorable
	// even when this machine no longer holds the archive.
	restorable := plan.ArchiveAvailable || receipt.Source.ProjectID != ""
	pinned := map[string]modpackFile{}
	if archive != nil {
		for _, file := range archive.files {
			pinned[filepath.ToSlash(file.Path)] = file
		}
	}
	seen := map[string]bool{}
	add := func(exp packExpectation) {
		if exp.rel == "" || seen[exp.rel] {
			return
		}
		seen[exp.rel] = true
		item := packItem(ctx, root, exp)
		if item.Action != RepairActionNone && item.Action != RepairActionSkip {
			plan.Actions++
		}
		plan.Items = append(plan.Items, item)
	}
	for _, name := range activePackPaths(receipt, receipt.GameFiles) {
		if !gamePackPath(name) {
			continue
		}
		file := pinned[filepath.ToSlash(name)]
		add(packExpectation{rel: name, size: file.Size, sha1: file.Hashes["sha1"], restorable: true, overwrite: true})
	}
	for _, name := range activePackPaths(receipt, receipt.PackFiles) {
		if !packDestination(name) {
			continue
		}
		file := pinned[filepath.ToSlash(name)]
		// mods, configs and the rest of the content area belong to the player:
		// an absent file is restored, an existing one is never replaced even when
		// the archive could prove it differs.
		add(packExpectation{rel: name, size: file.Size, sha1: file.Hashes["sha1"], restorable: restorable})
	}
	return plan, nil
}

// packItem compares one inventory entry with the instance root.
func packItem(ctx context.Context, root *os.Root, exp packExpectation) RepairItem {
	item := RepairItem{RelPath: exp.rel, Category: RepairCatPack, ExpectSize: exp.size, ExpectSHA1: exp.sha1}
	local, err := filepath.Localize(exp.rel)
	if err != nil {
		item.State, item.Action, item.Reason = RepairStateUnverifiable, RepairActionSkip, err.Error()
		return item
	}
	info, statErr := root.Lstat(local)
	if statErr != nil {
		item.State = RepairStateMissing
		switch {
		case exp.restorable:
			item.Action = RepairActionRestore
		default:
			item.Action = RepairActionSkip
			item.Reason = "no pack archive or project source can supply this file"
		}
		return item
	}
	if !info.Mode().IsRegular() {
		item.State, item.Action = RepairStateUnverifiable, RepairActionSkip
		item.Reason = "the path exists but is not a regular file"
		return item
	}
	if len(exp.sha1) != 40 {
		item.State, item.Action = RepairStateUnverifiable, RepairActionSkip
		item.Reason = "the inventory records no hash for this file"
		return item
	}
	digest, err := packFileSHA1(ctx, root, exp.rel)
	switch {
	case err != nil:
		item.State, item.Action = RepairStateUnverifiable, RepairActionSkip
		item.Reason = fmt.Sprintf("unreadable: %v", err)
	case strings.EqualFold(digest, exp.sha1):
		item.State = RepairStateOK
	default:
		item.State = RepairStateHashMismatch
		if exp.size > 0 && info.Size() != exp.size {
			item.State = RepairStateSizeMismatch
		}
		if exp.overwrite {
			item.Action = RepairActionReplace
		} else {
			item.Action = RepairActionSkip
			item.Reason = "content the player may have edited is never overwritten"
		}
	}
	return item
}

// packFileSHA1 hashes a file inside the instance root through the same sandbox the
// install uses, so a repair decision never follows a link out of the root.
func packFileSHA1(ctx context.Context, root *os.Root, name string) (string, error) {
	local, err := filepath.Localize(name)
	if err != nil {
		return "", err
	}
	f, err := root.Open(local)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest := sha1.New()
	if _, err := io.Copy(digest, packReader{ctx: ctx, Reader: f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// RepairPackFiles runs the pack half of a 补全文件 plan through the staging pipeline
// an install uses and reports what the disk looks like afterwards, not what the
// transfer claimed to do.
func (s *ModrinthService) RepairPackFiles(ctx context.Context, dir string, plan PackPlan, installer packGameInstaller,
	resolveJava PackJavaResolver, progress PackProgress, log func(string, string)) (int, []string, error) {
	if !plan.Managed || plan.Actions == 0 {
		return 0, nil, nil
	}
	if dir == "" {
		dir = plan.dir
	}
	if plan.receipt.Preview.GameVersion == "" {
		receipt, managed, err := readPackReceipt(dir)
		if err != nil {
			return 0, nil, err
		}
		if !managed {
			return 0, nil, fmt.Errorf("instance carries no readable modpack repair inventory")
		}
		plan.receipt = receipt
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, nil, err
	}
	defer root.Close()
	game, content, replace := packPlanTargets(plan.Items)
	if len(game)+len(content) == 0 {
		return 0, nil, nil
	}
	java, err := resolveJava(ctx, plan.receipt.JavaMajor, progress)
	if err != nil {
		return 0, nil, err
	}
	label := plan.receipt.Preview.Name
	if label == "" {
		label = plan.VersionID
	}
	if err := s.stageAndCopyPackRepair(ctx, root, dir, label, plan.receipt, game, content, replace,
		installer, java, plan.VersionID, progress, log); err != nil {
		return 0, nil, err
	}
	restored := 0
	var failures []string
	for _, item := range plan.Items {
		if item.Action != RepairActionRestore && item.Action != RepairActionReplace {
			continue
		}
		local, err := filepath.Localize(item.RelPath)
		if err != nil {
			failures = append(failures, err.Error())
			continue
		}
		info, err := root.Lstat(local)
		if err != nil || !info.Mode().IsRegular() {
			failures = append(failures, fmt.Sprintf("%s is still missing", item.RelPath))
			continue
		}
		if len(item.ExpectSHA1) == 40 {
			digest, err := packFileSHA1(ctx, root, item.RelPath)
			if err != nil || !strings.EqualFold(digest, item.ExpectSHA1) {
				failures = append(failures, fmt.Sprintf("%s is still not the pack's own bytes", item.RelPath))
				continue
			}
		}
		restored++
	}
	return restored, failures, nil
}

// packPlanTargets splits a pack plan into the staging sets the install pipeline
// understands: game-data files come from the version install, content files come
// from the archive, and replace marks whatever must be published by rename.
func packPlanTargets(items []RepairItem) (game, content, replace map[string]bool) {
	game, content, replace = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, item := range items {
		switch item.Action {
		case RepairActionRestore, RepairActionReplace:
			if gamePackPath(item.RelPath) {
				game[item.RelPath] = true
			} else {
				content[item.RelPath] = true
			}
			if item.Action == RepairActionReplace {
				replace[item.RelPath] = true
			}
		}
	}
	return
}
