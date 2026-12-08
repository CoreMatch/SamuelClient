package services

// last_launch_test.go covers the last-launch persistence behind the instance
// library ordering (spec 0012 §5.2): row identity per game root (A1) and the
// persisted, reload-surviving timestamps with their corrupt-data fallback (A3).

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"HRPMLW/internal/repository"
)

// registerRoots adds dirs to the launcher's registered game folders.
func registerRoots(t *testing.T, svc *LauncherService, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if res := svc.AddGameDir(dir); !res.Success {
			t.Fatalf("AddGameDir(%s): %s", dir, res.Error)
		}
	}
}

// A1: the same version id installed in two registered roots produces two rows
// whose persisted state cannot leak into each other.
func TestA1InstanceRowsAreScopedToTheirGameRoot(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	root := t.TempDir()
	swapDataDir(t, root)

	first := makeGameDir(t, root, "folder-a", "1.99")
	second := makeGameDir(t, root, "folder-b", "1.99")
	svc := NewLauncherService()
	registerRoots(t, svc, first, second)

	keyFirst, keySecond := InstanceRowKey("1.99", first), InstanceRowKey("1.99", second)
	if keyFirst == keySecond {
		t.Fatalf("row keys collide for the same id in different roots: %q", keyFirst)
	}
	// The key format is shared with frontend/src/types.ts versionKey, which is
	// JSON.stringify([id, gameDir]).
	var decoded []string
	if err := json.Unmarshal([]byte(keyFirst), &decoded); err != nil || len(decoded) != 2 ||
		decoded[0] != "1.99" || decoded[1] != first {
		t.Fatalf("InstanceRowKey = %q, want the JSON pair [1.99, %s]", keyFirst, first)
	}
	if got := InstanceRowKey("1.99", ""); !strings.HasSuffix(got, `,""]`) {
		t.Fatalf("InstanceRowKey without a root = %q, want an empty second element", got)
	}

	if err := svc.RecordLastLaunch("1.99", second, time.UnixMilli(1_700_000_000_000)); err != nil {
		t.Fatalf("RecordLastLaunch: %v", err)
	}
	times := svc.LastLaunchTimes()
	if times[keySecond] != 1_700_000_000_000 {
		t.Fatalf("clicked root not recorded: %+v", times)
	}
	if _, ok := times[keyFirst]; ok {
		t.Fatalf("the sibling root must not inherit the launch time: %+v", times)
	}
}

// A3: last-launch times persist across reloads (a fresh service reading the
// same settings table) and corrupt data falls back to no recorded times.
func TestA3LastLaunchPersistenceAndCorruptFallback(t *testing.T) {
	clearLauncherSettings(t)
	t.Cleanup(func() { clearLauncherSettings(t) })
	root := t.TempDir()
	swapDataDir(t, root)
	dir := makeGameDir(t, root, ".minecraft", "1.20")

	svc := NewLauncherService()
	stamp := time.UnixMilli(1_700_000_100_000)
	if err := svc.RecordLastLaunch("1.20", dir, stamp); err != nil {
		t.Fatalf("RecordLastLaunch: %v", err)
	}
	// A second row is recorded without dropping the first.
	if err := svc.RecordLastLaunch("1.19", dir, stamp.Add(time.Minute)); err != nil {
		t.Fatalf("RecordLastLaunch(second row): %v", err)
	}

	reloaded := NewLauncherService()
	times := reloaded.LastLaunchTimes()
	if got := times[InstanceRowKey("1.20", dir)]; got != stamp.UnixMilli() {
		t.Fatalf("reloaded times = %+v, want 1.20 at %d", times, stamp.UnixMilli())
	}
	if len(times) != 2 {
		t.Fatalf("reloaded times = %+v, want two rows", times)
	}

	// A malformed payload must not surface as garbage ordering.
	repo := repository.NewSettingRepository()
	if err := repo.Set(settingKeyLastLaunch, "{not json", "json", "corrupt"); err != nil {
		t.Fatalf("seed corrupt setting: %v", err)
	}
	if got := NewLauncherService().LastLaunchTimes(); len(got) != 0 {
		t.Fatalf("corrupt last-launch data = %+v, want an empty map", got)
	}
	// Recovery: recording again rewrites a usable map.
	if err := NewLauncherService().RecordLastLaunch("1.20", dir, stamp); err != nil {
		t.Fatalf("RecordLastLaunch after corruption: %v", err)
	}
	if got := NewLauncherService().LastLaunchTimes(); got[InstanceRowKey("1.20", dir)] != stamp.UnixMilli() {
		t.Fatalf("times after recovery = %+v", got)
	}
}
