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
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"HRPMLW/internal/models"
)

// Repair result messages are machine keys; the UI owns the wording (i18n).
const (
	RepairMessageNoop     = "noop" // nothing needed fixing; must not claim a repair
	RepairMessageRepaired = "repaired"
	RepairMessagePartial  = "partial" // something still could not be fixed
)

// RepairItem is one comparison between the manifest and the disk.
// RepairCounts summarises a plan. Actions is the number of items a repair would
// attempt: zero actions is precisely "no repair needed".
// RepairPlan is the full comparison for one instance root.
// RepairSummary is what a completed run reports.
type RepairSummary struct {
	RepairCounts
	Downloaded int `json:"downloaded"` // absent items now present
	Replaced   int `json:"replaced"`   // provably wrong items now correct
	Cached     int `json:"cached"`
	Failed     int `json:"failed"`
	Restored   int `json:"restored"` // managed pack files restored from the archive
}

// RepairReport is the result of one 补全文件 run.
type RepairReport struct {
	Plan     RepairPlan    `json:"plan"`
	Summary  RepairSummary `json:"summary"`
	Message  string        `json:"message"`
	Failures []string      `json:"failures,omitempty"`
}

// repairExpectation is one artifact the recipe says must exist at rel, carrying
// the size and hash the recipe pins (either may be empty, which means "I have no
// authority here").
// ErrRepairNoRecipe means the instance carries no readable manifest, so no
// authoritative comparison exists. The UI must explain this instead of offering a
// repair.
// InstanceRecipe loads the on-disk manifest for an installed version and folds in
// the parent manifest exactly like the launch path does, so a loader profile
// inherits the vanilla client download, libraries and asset index.
// readVersionRecipeOnDisk is the package-level entry used by the repair service,
// which lives on BMCLAPIService so it can reuse the configured download client.
// instanceExpectations lists everything the recipe says must exist under the
// instance root, plus notes about what the recipe could not answer.
// nativesNeeded reports whether the recipe expects an extracted natives directory
// on this platform.
// PlanInstanceRepair compares the instance root against its recipe, file by file.
// add records one item and its counters.
// classifyArtifact compares one expected artifact with what is on disk.
//
// Order matters: a recorded hash is the only basis for judging an existing file,
// so "no hash" always lands on unverifiable instead of on a size heuristic.
// instanceChildPath resolves an instance-relative path and refuses anything that
// escapes the instance root.
// needsRepair reports whether an action means the disk must be written.
// repairLedger counts the per-file receipts a repair run produced. The download
// primitives already classify each file they touch; this only collects them.
type repairLedger struct {
	mu     sync.Mutex
	counts map[ArtifactAction]int
}

func newRepairLedger() *repairLedger {
	return &repairLedger{counts: map[ArtifactAction]int{}}
}

func (l *repairLedger) record(receipt ArtifactReceipt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.counts[receipt.Action]++
}

func (l *repairLedger) total(action ArtifactAction) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.counts[action]
}

// RepairInstanceFiles runs the 补全文件 pipeline for the version-recipe portion of
// one instance: every item the plan marked for action is fetched through the same
// staging + length/hash verification the creation path uses and published by an
// atomic rename, so a failed download leaves the previous bytes untouched.
//
// The managed pack portion is merged by the binding layer, which owns the
// Modrinth service; this covers the recipe: jar, libraries, natives, assets.
func (b *BMCLAPIService) RepairInstanceFiles(ctx context.Context, gameDir, versionID string, progress PackProgress) (*RepairReport, error) {
	plan, err := b.PlanInstanceRepair(ctx, gameDir, versionID)
	if err != nil {
		return nil, err
	}
	return b.repairPlan(ctx, gameDir, versionID, plan, progress), nil
}

// RepairPlannedInstanceFiles executes a plan the caller already assembled. The
// binding layer uses it to merge the managed-pack items into the same list before
// anything is written, so one run repairs both halves.
func (b *BMCLAPIService) RepairPlannedInstanceFiles(ctx context.Context, gameDir string, plan *RepairPlan, progress PackProgress) *RepairReport {
	return b.repairPlan(ctx, gameDir, plan.VersionID, plan, progress)
}

// repairPlan executes a plan. Planning and execution are split so the UI can show
// what would be touched, and so the binding layer can merge the managed-pack items
// into the very same list before anything is written.
func (b *BMCLAPIService) repairPlan(ctx context.Context, gameDir, versionID string, plan *RepairPlan, progress PackProgress) *RepairReport {
	report := &RepairReport{Plan: *plan, Summary: RepairSummary{RepairCounts: plan.Counts}}
	if plan.Counts.Actions == 0 {
		report.Message = RepairMessageNoop
		return report
	}

	recipe, err := readVersionRecipeOnDisk(gameDir, versionID)
	if err != nil {
		report.Message = RepairMessagePartial
		report.Failures = append(report.Failures, err.Error())
		return report
	}
	libs := make([]BMCLLibrary, len(recipe.Libraries))
	copy(libs, recipe.Libraries)
	b.fillMavenURLs(libs)

	ledger := newRepairLedger()
	ctx = WithArtifactReceipts(ctx, ledger.record)

	// What the plan intended to fix, remembered so the outcome is judged by
	// re-comparing the disk instead of by trusting a transfer's exit status.
	intended := make(map[string]string, len(plan.Items))
	actionable := make([]repairExpectation, 0, len(plan.Items))
	for _, item := range plan.Items {
		if !needsRepair(item.Action) || item.Category == RepairCatPack {
			continue
		}
		intended[item.RelPath] = item.State
		actionable = append(actionable, repairExpectation{
			rel: item.RelPath, category: item.Category,
			size: item.ExpectSize, sha1: item.ExpectSHA1,
		})
	}

	wanted := make(map[string]bool, len(actionable))
	for _, exp := range actionable {
		wanted[exp.rel] = true
	}

	report.Failures = append(report.Failures, b.repairJar(ctx, gameDir, recipeJarVersionID(versionID, recipe), recipe, progress)...)
	report.Failures = append(report.Failures, b.repairLibraries(ctx, gameDir, libs, wanted, progress)...)
	report.Failures = append(report.Failures, b.repairNatives(ctx, gameDir, recipeJarVersionID(versionID, recipe), libs, progress)...)
	report.Failures = append(report.Failures, b.repairAssets(ctx, gameDir, recipe, progress)...)

	for _, exp := range actionable {
		after := classifyArtifact(gameDir, exp)
		// The only proof that an item was fixed is that the disk now agrees with the
		// recipe. Trusting the transfer's exit status, or the plan's action alone,
		// made a gap that could not be filled look like a completed download, because
		// the plan-level expectation carried the source URL and this one does not.
		if after.State != RepairStateOK {
			report.Summary.Failed++
			report.Failures = append(report.Failures, fmt.Sprintf("%s is still %s", exp.rel, after.State))
			continue
		}
		if intended[exp.rel] == RepairStateMissing {
			report.Summary.Downloaded++
		} else {
			report.Summary.Replaced++
		}
	}
	report.Summary.Cached = ledger.total(ArtifactCached)

	switch {
	case report.Summary.Failed > 0:
		report.Message = RepairMessagePartial
	case report.Summary.Actions == 0:
		report.Message = RepairMessageNoop
	default:
		report.Message = RepairMessageRepaired
	}
	return report
}

// repairJar refetches the client jar when the recipe's hash says it is wrong or
// absent. jarID is the version whose jar the recipe refers to, which is the
// inherited parent for a loader or modpack profile.
func (b *BMCLAPIService) repairJar(ctx context.Context, gameDir, jarID string, recipe *BMCLVersionJSON, progress PackProgress) []string {
	client, ok := recipe.Downloads["client"]
	if !ok || client.URL == "" {
		return nil
	}
	rel := fmt.Sprintf("versions/%s/%s.jar", jarID, jarID)
	// The source is part of the expectation: without it an absent jar would be
	// classified "the recipe gives no source" and skipped instead of refilled.
	exp := repairExpectation{rel: rel, category: RepairCatJar, size: client.Size,
		sha1: client.SHA1, url: b.rewriteGameURL(client.URL)}
	if !needsRepair(classifyArtifact(gameDir, exp).Action) {
		return nil
	}
	abs, err := instanceChildPath(gameDir, rel)
	if err != nil {
		return []string{err.Error()}
	}
	artifact := BMCLArtifact{Path: fmt.Sprintf("%s/%s/%s.jar", jarID, jarID, jarID),
		URL: client.URL, SHA1: client.SHA1, Size: client.Size}
	resp := b.DownloadFileVerified(ctx, b.rewriteGameURL(client.URL), abs, artifact, func(downloaded, total int64) {
		if progress != nil {
			progress("jar", rel, downloaded, total)
		}
	})
	if !resp.Success {
		return []string{fmt.Sprintf("client jar: %s", messageOf(resp))}
	}
	return nil
}

// repairLibraries runs the hash-verifying library pass over the dependencies the
// plan marked for action. A library the plan preserved is never re-fetched: the
// transfer layer alone only pins a length when the recipe records no hash, so
// running it across the whole recipe would publish over a dependency the player
// replaced themselves.
func (b *BMCLAPIService) repairLibraries(ctx context.Context, gameDir string, libs []BMCLLibrary, wanted map[string]bool, progress PackProgress) []string {
	applicable := make([]BMCLLibrary, 0, len(libs))
	for _, lib := range libs {
		if !shouldDownloadLibrary(lib) {
			continue
		}
		if rel := libraryArtifactRel(lib); rel == "" || !wanted[rel] {
			continue
		}
		applicable = append(applicable, lib)
	}
	if len(applicable) == 0 {
		return nil
	}
	resp := b.DownloadLibrariesVerified(ctx, applicable, filepath.Join(gameDir, "libraries"), func(name string, downloaded, total int64) {
		if progress != nil {
			progress("library", name, downloaded, total)
		}
	})
	if !resp.Success {
		return []string{messageOf(resp)}
	}
	return nil
}

// repairNatives refills the extracted natives directory from hash-verified
// archives. Files already in the directory are not rewritten: no manifest pins
// their hashes, so nothing can call them corrupt.
func (b *BMCLAPIService) repairNatives(ctx context.Context, gameDir, versionID string, libs []BMCLLibrary, progress PackProgress) []string {
	if !b.nativesNeeded(libs) {
		return nil
	}
	rel := filepath.ToSlash(filepath.Join("versions", versionID, "natives"))
	nativesDir := filepath.Join(gameDir, "versions", versionID, "natives")
	if !needsRepair(classifyArtifact(gameDir, repairExpectation{rel: rel, category: RepairCatNative}).Action) {
		return nil
	}
	if err := os.MkdirAll(nativesDir, 0755); err != nil {
		return []string{fmt.Errorf("create natives directory: %w", err).Error()}
	}
	resp := b.DownloadNatives(ctx, libs, nativesDir, func(name string, downloaded, total int64) {
		if progress != nil {
			progress("native", name, downloaded, total)
		}
	})
	if !resp.Success {
		return []string{messageOf(resp)}
	}
	return nil
}

// repairAssets downloads the objects the asset index says are missing or wrong.
func (b *BMCLAPIService) repairAssets(ctx context.Context, gameDir string, recipe *BMCLVersionJSON, progress PackProgress) []string {
	if recipe.AssetIndex.URL == "" {
		return nil
	}
	resp := b.DownloadAssetsVerified(ctx, &recipe.AssetIndex, filepath.Join(gameDir, "assets"), func(name string, downloaded, total int64) {
		if progress != nil {
			progress("asset", name, downloaded, total)
		}
	})
	if !resp.Success {
		return []string{fmt.Sprintf("assets: %s", messageOf(resp))}
	}
	return nil
}

func messageOf(resp *models.ApiResponse) string {
	if resp == nil {
		return "no response"
	}
	if resp.Error != "" {
		return resp.Error
	}
	return "download failed"
}
