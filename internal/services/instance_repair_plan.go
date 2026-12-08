package services

// 补全文件 (spec 0012 §7): the authoritative comparison between an installed
// instance root and the recipe it was built from.
//
// The judgment口径 is deliberately narrow. A file counts as needing repair only
// when the installed recipe (or the content-addressed asset index) pins a SHA-1
// that the bytes on disk contradict, or when the file is simply absent. An
// existing file without a recorded hash is reported as unverifiable and left
// exactly where it is: neither its size, nor its mtime, nor a remote HTTP 200 may
// declare it corrupt, because any of those would let a repair overwrite content
// the player changed themselves.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Repair item states (the E2 table).
const (
	RepairStateOK           = "ok"
	RepairStateMissing      = "missing"
	RepairStateSizeMismatch = "size_mismatch"
	RepairStateHashMismatch = "hash_mismatch"
	RepairStateUnverifiable = "unverifiable"
)

// Repair item actions. Everything except download/replace/restore leaves the
// disk untouched.
const (
	RepairActionNone     = ""
	RepairActionDownload = "download" // fill an absent artifact
	RepairActionReplace  = "replace"  // swap a provably wrong artifact
	RepairActionRestore  = "restore"  // managed pack file from the receipt
	RepairActionSkip     = "skip"     // never modified: user content or no authority
)

// Repair item categories, used by the UI to explain scope.
const (
	RepairCatJar     = "jar"
	RepairCatLibrary = "library"
	RepairCatNative  = "native"
	RepairCatAsset   = "asset"
	RepairCatPack    = "pack"
)

type RepairItem struct {
	RelPath    string `json:"rel_path"`
	Category   string `json:"category"`
	State      string `json:"state"`
	Action     string `json:"action"`
	ExpectSize int64  `json:"expect_size,omitempty"`
	ExpectSHA1 string `json:"expect_sha1,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type RepairCounts struct {
	Checked      int `json:"checked"`
	OK           int `json:"ok"`
	Missing      int `json:"missing"`
	SizeMismatch int `json:"size_mismatch"`
	HashMismatch int `json:"hash_mismatch"`
	Unverifiable int `json:"unverifiable"`
	Preserved    int `json:"preserved"`
	Actions      int `json:"actions"`
	Restorable   int `json:"restorable"`
	Unrestorable int `json:"unrestorable"`
}

type RepairPlan struct {
	GameDir     string       `json:"game_dir"`
	VersionID   string       `json:"version_id"`
	ManagedPack bool         `json:"managed_pack"`
	Items       []RepairItem `json:"items"`
	Notes       []string     `json:"notes,omitempty"`
	Counts      RepairCounts `json:"counts"`
}

type repairExpectation struct {
	rel      string
	category string
	size     int64
	sha1     string
	url      string
}

var ErrRepairNoRecipe = errors.New("no readable version recipe")

func (l *LauncherService) InstanceRecipe(gameDir, versionID string) (*BMCLVersionJSON, error) {
	child, err := l.loadVersionJSON(versionID, gameDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRepairNoRecipe, err)
	}
	merged := *child
	if child.InheritsFrom != "" {
		parent, perr := l.loadVersionJSON(child.InheritsFrom, gameDir)
		if perr != nil {
			return nil, fmt.Errorf("%w: inheritsFrom %q unreadable: %v", ErrRepairNoRecipe, child.InheritsFrom, perr)
		}
		mergeInheritedVersion(&merged, parent)
	}
	// InstallVersion always writes the jar under the requested profile id.
	merged.ID = versionID
	return &merged, nil
}

func readVersionRecipeOnDisk(gameDir, versionID string) (*BMCLVersionJSON, error) {
	return (&LauncherService{}).InstanceRecipe(gameDir, versionID)
}

func (b *BMCLAPIService) instanceExpectations(ctx context.Context, jarID string, recipe *BMCLVersionJSON) ([]repairExpectation, []string) {
	libs := make([]BMCLLibrary, len(recipe.Libraries))
	copy(libs, recipe.Libraries)
	b.fillMavenURLs(libs)

	var notes []string
	exps := make([]repairExpectation, 0, len(libs)+8)

	// --- client jar -------------------------------------------------------
	if client, ok := recipe.Downloads["client"]; ok && client.URL != "" {
		exps = append(exps, repairExpectation{
			rel:      fmt.Sprintf("versions/%s/%s.jar", jarID, jarID),
			category: RepairCatJar,
			size:     client.Size,
			sha1:     client.SHA1,
			url:      b.rewriteGameURL(client.URL),
		})
	} else {
		notes = append(notes, "the recipe pins no client jar")
	}

	// --- libraries --------------------------------------------------------
	for _, lib := range libs {
		if !shouldDownloadLibrary(lib) {
			continue
		}
		rel := libraryArtifactRel(lib)
		if rel == "" {
			continue
		}
		artifact := lib.Downloads.Artifact
		exps = append(exps, repairExpectation{
			rel: rel, category: RepairCatLibrary,
			size: artifact.Size, sha1: artifact.SHA1,
			url: b.rewriteGameURL(artifact.URL),
		})
	}

	// --- natives ----------------------------------------------------------
	// The archives are inputs (staged, verified, then removed), so the only
	// comparable object is the extracted directory itself.
	if b.nativesNeeded(libs) {
		exps = append(exps, repairExpectation{
			rel: fmt.Sprintf("versions/%s/natives", jarID), category: RepairCatNative,
		})
	}

	// --- assets -----------------------------------------------------------
	if recipe.AssetIndex.URL != "" {
		objects, err := b.fetchAssetObjects(ctx, &recipe.AssetIndex)
		if err != nil {
			notes = append(notes, err.Error())
		}
		seen := make(map[string]struct{}, len(objects))
		for _, obj := range objects {
			if len(obj.Hash) < 3 {
				continue
			}
			if _, ok := seen[obj.Hash]; ok {
				continue
			}
			seen[obj.Hash] = struct{}{}
			exps = append(exps, repairExpectation{
				rel:      "assets/objects/" + obj.Hash[:2] + "/" + obj.Hash,
				category: RepairCatAsset,
				size:     obj.Size,
				sha1:     obj.Hash,
				url:      b.assetURL("/" + obj.Hash[:2] + "/" + obj.Hash),
			})
		}
	}
	return exps, notes
}

// libraryArtifactRel is the instance-relative path a library artifact belongs at.
// downloadLibraries derives the same path from the maven coordinates when a recipe
// omits one, so planning and execution agree on which file a library owns.
func libraryArtifactRel(lib BMCLLibrary) string {
	if path := lib.Downloads.Artifact.Path; path != "" {
		return "libraries/" + filepath.ToSlash(path)
	}
	parts := strings.Split(lib.Name, ":")
	if len(parts) != 3 {
		return ""
	}
	return "libraries/" + strings.ReplaceAll(parts[0], ".", "/") + "/" + parts[1] + "/" + parts[2] +
		"/" + parts[1] + "-" + parts[2] + ".jar"
}

func (b *BMCLAPIService) nativesNeeded(libs []BMCLLibrary) bool {
	classifier := nativesClassifier()
	if classifier == "" {
		return false
	}
	for _, lib := range libs {
		if !shouldDownloadLibrary(lib) {
			continue
		}
		if artifact, ok := lib.Downloads.Classifiers[classifier]; ok && artifact.URL != "" {
			return true
		}
	}
	return false
}

func (b *BMCLAPIService) PlanInstanceRepair(ctx context.Context, gameDir, versionID string) (*RepairPlan, error) {
	recipe, err := readVersionRecipeOnDisk(gameDir, versionID)
	if err != nil {
		return nil, err
	}
	exps, notes := b.instanceExpectations(ctx, recipeJarVersionID(versionID, recipe), recipe)
	plan := &RepairPlan{GameDir: gameDir, VersionID: versionID, Notes: notes,
		Items: make([]RepairItem, 0, len(exps))}
	for _, exp := range exps {
		plan.add(classifyArtifact(gameDir, exp))
	}
	return plan, nil
}

// MergeManagedPack folds the managed-pack half into the recipe half so one list
// drives both the repair verdict and the repair run. A path the recipe can already
// judge keeps the recipe verdict: the version manifest pins its hash while the pack
// inventory only records that the file was installed.
func (p *RepairPlan) MergeManagedPack(pack PackPlan) {
	if !pack.Managed {
		return
	}
	p.ManagedPack = true
	p.Notes = append(p.Notes, pack.Notes...)
	seen := make(map[string]struct{}, len(p.Items))
	for _, item := range p.Items {
		seen[item.RelPath] = struct{}{}
	}
	for _, item := range pack.Items {
		if _, ok := seen[item.RelPath]; ok {
			continue
		}
		p.add(item)
	}
}

func (p *RepairPlan) add(item RepairItem) {
	p.Items = append(p.Items, item)
	p.Counts.Checked++
	switch item.State {
	case RepairStateOK:
		p.Counts.OK++
	case RepairStateMissing:
		p.Counts.Missing++
	case RepairStateSizeMismatch:
		p.Counts.SizeMismatch++
	case RepairStateHashMismatch:
		p.Counts.HashMismatch++
	case RepairStateUnverifiable:
		p.Counts.Unverifiable++
	}
	switch item.Action {
	case RepairActionDownload, RepairActionReplace, RepairActionRestore:
		p.Counts.Actions++
		p.Counts.Restorable++
	case RepairActionSkip:
		p.Counts.Preserved++
		if item.State == RepairStateMissing {
			p.Counts.Unrestorable++
		}
	}
}

// recipeJarVersionID names the version whose client jar and natives directory the
// recipe actually refers to. BuildLaunchCommand resolves both under the inherited
// parent for a loader or modpack profile, so a repair that expected them under the
// profile id would declare an intact instance broken and fetch a duplicate jar.
func recipeJarVersionID(versionID string, recipe *BMCLVersionJSON) string {
	if recipe.InheritsFrom != "" {
		return recipe.InheritsFrom
	}
	return versionID
}

func classifyArtifact(root string, exp repairExpectation) RepairItem {
	item := RepairItem{
		RelPath: exp.rel, Category: exp.category,
		ExpectSize: exp.size, ExpectSHA1: exp.sha1,
	}
	abs, err := instanceChildPath(root, exp.rel)
	if err != nil {
		item.State = RepairStateUnverifiable
		item.Action = RepairActionSkip
		item.Reason = err.Error()
		return item
	}
	info, statErr := os.Stat(abs)

	// Extracted natives: no manifest pins a per-file hash, so an absent or empty
	// directory may be refilled from a verified archive while anything already
	// present is left strictly alone.
	if exp.category == RepairCatNative {
		if statErr != nil || dirEmpty(abs) {
			item.State = RepairStateMissing
			item.Action = RepairActionDownload
		} else {
			item.State = RepairStateOK
			item.Reason = "extracted natives carry no manifest hash"
		}
		return item
	}

	if statErr != nil {
		item.State = RepairStateMissing
		item.Action = RepairActionDownload
		if exp.url == "" {
			item.Action = RepairActionSkip
			item.Reason = "the recipe gives no source for this file"
		}
		return item
	}
	if !info.Mode().IsRegular() {
		item.State = RepairStateUnverifiable
		item.Action = RepairActionSkip
		item.Reason = "the path exists but is not a regular file"
		return item
	}
	if len(exp.sha1) != 40 {
		// No authority: report and preserve, never judge by length or timestamp.
		item.State = RepairStateUnverifiable
		item.Action = RepairActionSkip
		if exp.size > 0 && info.Size() != exp.size {
			item.Reason = fmt.Sprintf("no recorded hash; the on-disk length %d differs from the recipe's %d", info.Size(), exp.size)
		} else {
			item.Reason = "no recorded hash"
		}
		return item
	}
	digest, err := sha1OfFile(abs)
	if err != nil {
		item.State = RepairStateUnverifiable
		item.Action = RepairActionSkip
		item.Reason = fmt.Sprintf("unreadable: %v", err)
		return item
	}
	if !strings.EqualFold(digest, exp.sha1) {
		// The hash is always the deciding evidence; the length only names the
		// observable symptom.
		if exp.size > 0 && info.Size() != exp.size {
			item.State = RepairStateSizeMismatch
		} else {
			item.State = RepairStateHashMismatch
		}
		item.Action = RepairActionReplace
		return item
	}
	item.State = RepairStateOK
	if exp.size > 0 && info.Size() != exp.size {
		item.Reason = fmt.Sprintf("length %d differs from the recipe's %d but the recorded hash matches", info.Size(), exp.size)
	}
	return item
}

func instanceChildPath(root, rel string) (string, error) {
	rel = filepath.ToSlash(rel)
	if rel == "" || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("unsafe instance path %q", rel)
	}
	if rel == ".." || strings.Contains(rel, "../") || strings.HasSuffix(rel, "/..") {
		return "", fmt.Errorf("path %q escapes the instance root", rel)
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if !dirContains(root, abs) {
		return "", fmt.Errorf("path %q escapes the instance root", rel)
	}
	return abs, nil
}

func dirEmpty(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err != nil || len(entries) == 0
}

func needsRepair(action string) bool {
	return action == RepairActionDownload || action == RepairActionReplace
}
