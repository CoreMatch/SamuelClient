package services

// Acceptance tests for spec 0012 §8 (slice F · startup diagnostics) and the
// NO-LOG-CREDENTIALS rule it gates. The process under test is always a fake
// java (the real launcher path is BuildLaunchCommand → exec), so the fixtures
// exercise the same code on a normal machine without a JRE.
//
// Each process case runs under both fake java fixtures from
// fakejava_fixture_test.go — the POSIX shell script and the compiled helper —
// so the slice also runs natively on Windows. Only a process that signals its
// own death is POSIX-bound, because Windows has no such thing; the "no exit
// code available" branch it feeds is asserted directly in TestClassifyExit on
// every platform, and TestRedactDiagnosticWindowsPaths pins the Windows-shaped
// record through the onWindows seam.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"HRPMLW/internal/models"
)

// diagFeed collects the sink callbacks so a test can look events up by launch
// id instead of racing a channel.
type diagFeed struct {
	mu   sync.Mutex
	recs []LaunchDiagnostics
}

func (f *diagFeed) add(d LaunchDiagnostics) {
	f.mu.Lock()
	f.recs = append(f.recs, d)
	f.mu.Unlock()
}

func (f *diagFeed) snapshot() []LaunchDiagnostics {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]LaunchDiagnostics(nil), f.recs...)
}

func (f *diagFeed) forID(launchID string) []LaunchDiagnostics {
	var out []LaunchDiagnostics
	for _, rec := range f.snapshot() {
		if rec.LaunchID == launchID {
			out = append(out, rec)
		}
	}
	return out
}

// waitFor polls until a record with the given stage arrived for launchID.
func (f *diagFeed) waitFor(t *testing.T, launchID, stage string) LaunchDiagnostics {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, rec := range f.forID(launchID) {
			if rec.Stage == stage {
				return rec
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no %q diagnostic for launch %s; saw %+v", stage, launchID, f.snapshot())
	return LaunchDiagnostics{}
}

// latest returns the most recent update recorded for one launch id.
func (f *diagFeed) latest(t *testing.T, launchID string) LaunchDiagnostics {
	t.Helper()
	recs := f.forID(launchID)
	if len(recs) == 0 {
		t.Fatalf("no diagnostic for launch %s; saw %+v", launchID, f.snapshot())
	}
	return recs[len(recs)-1]
}

// started reports whether any update for launchID already claims the process
// terminated.
func (f *diagFeed) exited(launchID string) bool {
	for _, rec := range f.forID(launchID) {
		if rec.Stage == LaunchStageExited {
			return true
		}
	}
	return false
}

func newDiagLauncher(t *testing.T) (*LauncherService, *diagFeed) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	swapDataDir(t, home)
	svc := NewLauncherService()
	feed := &diagFeed{}
	svc.SetDiagnosticsSink(feed.add)
	return svc, feed
}

// eachFakeJava runs body once per fake java fixture that can express spec on
// this OS, naming the fixture in the subtest so the evidence is readable.
func eachFakeJava(t *testing.T, spec fakeJavaSpec, body func(t *testing.T, kind, javaPath string)) {
	t.Helper()
	for _, kind := range fakeJavaKindsFor(spec) {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			body(t, kind, newFakeJava(t, kind, spec))
		})
	}
}

// useWindowsSemantics flips the onWindows seam so the Windows-shaped record and
// path handling can be asserted on Linux. Returns the restore function.
func useWindowsSemantics(t *testing.T) func() {
	t.Helper()
	previous := onWindows
	onWindows = func() bool { return true }
	return func() { onWindows = previous }
}

// diagInstance prepares an instance directory holding the version profile.
func diagInstance(t *testing.T, versionID string) string {
	t.Helper()
	gameDir := t.TempDir()
	writeVersionJSON(t, gameDir, versionID, testVersionJSON)
	return gameDir
}

func diagAccount(token string) *models.MinecraftAccount {
	return &models.MinecraftAccount{
		Username:    "DiagSteve",
		UUID:        "6b18-3c4f",
		AccessToken: token,
		ClientToken: "diag-client-token",
		AuthType:    "microsoft",
	}
}

// launchDiag starts one fake-java launch and returns its trace plus the data
// the binding would hand to the frontend.
func launchDiag(t *testing.T, svc *LauncherService, javaPath, gameDir, versionID string) (LaunchTrace, map[string]interface{}) {
	t.Helper()
	trace := svc.StartLaunch(versionID, "", gameDir)
	resp := svc.LaunchGameTraced(trace, models.LauncherConfig{
		JavaPath:  javaPath,
		GameDir:   gameDir,
		MaxMemory: 1024,
		MinMemory: 512,
	}, &models.MinecraftVersion{VersionID: versionID, VersionType: "release"}, diagAccount("diag-token"), nil)
	if !resp.Success {
		return trace, nil
	}
	data, ok := resp.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("LaunchGame data is %T, want map", resp.Data)
	}
	if got, _ := data["launch_id"].(string); got != trace.ID {
		t.Fatalf("launch_id = %q, want %q", got, trace.ID)
	}
	return trace, data
}

// startTracedLaunch starts one launch under an already-open trace and fails the
// test if the launcher refused it.
func startTracedLaunch(t *testing.T, svc *LauncherService, trace LaunchTrace, javaPath, gameDir, versionID string) {
	t.Helper()
	resp := svc.LaunchGameTraced(trace, models.LauncherConfig{JavaPath: javaPath, GameDir: gameDir},
		&models.MinecraftVersion{VersionID: versionID, VersionType: "release"}, diagAccount("diag-token"), nil)
	if !resp.Success {
		t.Fatalf("LaunchGame(%s): %s", versionID, resp.Error)
	}
}

// TestLaunchDiagnosticsExitCodes covers the outcomes the summary must tell
// apart: a clean 0, a preserved non-zero code, and a death that reports no code.
func TestLaunchDiagnosticsExitCodes(t *testing.T) {
	cases := []struct {
		name     string
		spec     fakeJavaSpec
		wantKind string
		wantCode *int
		wantIn   string
	}{
		{name: "clean", wantKind: ExitKindCode, wantCode: intPtr(0), wantIn: "code 0"},
		{name: "nonzero", spec: fakeJavaSpec{exitCode: 7}, wantKind: ExitKindCode, wantCode: intPtr(7), wantIn: "code 7"},
		// Only a shell can kill its own process, so this row runs under the
		// POSIX fixture alone; on Windows it skips with that reason and
		// TestClassifyExit still pins the no-code branch natively.
		{name: "signal", spec: fakeJavaSpec{scriptBody: "kill -TERM $$\nexit 99\n"},
			wantKind: ExitKindSignal, wantCode: nil, wantIn: "signal"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			eachFakeJava(t, tc.spec, func(t *testing.T, kind, javaPath string) {
				svc, feed := newDiagLauncher(t)
				gameDir := diagInstance(t, "1.99")
				trace, _ := launchDiag(t, svc, javaPath, gameDir, "1.99")

				rec := feed.waitFor(t, trace.ID, LaunchStageExited)
				if rec.ExitKind != tc.wantKind {
					t.Errorf("exit kind = %q, want %q (%+v)", rec.ExitKind, tc.wantKind, rec)
				}
				if tc.wantCode == nil {
					if rec.ExitCode != nil {
						t.Errorf("exit code = %d, want none", *rec.ExitCode)
					}
				} else if rec.ExitCode == nil || *rec.ExitCode != *tc.wantCode {
					t.Errorf("exit code = %v, want %d", rec.ExitCode, *tc.wantCode)
				}
				if !strings.Contains(rec.Exit, tc.wantIn) {
					t.Errorf("exit = %q, want it to contain %q", rec.Exit, tc.wantIn)
				}
				// The stage sequence must stay preparing -> exited for a started
				// process: no fabricated start_failed in between.
				for _, seen := range feed.forID(trace.ID) {
					if seen.Stage == LaunchStageStartFailed {
						t.Errorf("unexpected start_failed for a process that ran: %+v", feed.forID(trace.ID))
					}
				}
				if last, ok := svc.LastLaunchDiagnostic(); !ok || last.LaunchID != trace.ID {
					t.Errorf("LastLaunchDiagnostic = %+v, want the record for %s", last, trace.ID)
				}
			})
		})
	}
}

// TestLaunchDiagnosticsBeforeStartHasNoExitCode proves the two "never ran"
// stages report a readable reason and deliberately no exit code.
func TestLaunchDiagnosticsBeforeStartHasNoExitCode(t *testing.T) {
	t.Run("preparing", func(t *testing.T) {
		eachFakeJava(t, fakeJavaSpec{}, func(t *testing.T, kind, javaPath string) {
			svc, feed := newDiagLauncher(t)
			// An instance whose profile json was never written: the check phase
			// fails before any command exists.
			gameDir := t.TempDir()
			trace, _ := launchDiag(t, svc, javaPath, gameDir, "1.99")

			rec := feed.latest(t, trace.ID)
			if rec.Stage != LaunchStagePreparing {
				t.Errorf("stage = %q, want %q", rec.Stage, LaunchStagePreparing)
			}
			if rec.ExitCode != nil {
				t.Errorf("exit code = %d, want none for a launch that never started", *rec.ExitCode)
			}
			if rec.ExitKind != ExitKindNone {
				t.Errorf("exit kind = %q, want %q", rec.ExitKind, ExitKindNone)
			}
			if strings.TrimSpace(rec.Reason) == "" {
				t.Errorf("preparing failure carries no readable reason: %+v", rec)
			}
			// The attempt is still in the session diary for the UI to show.
			if _, ok := svc.LastLaunchDiagnostic(); !ok {
				t.Error("failed launch left no diagnostic in the diary")
			}
		})
	})

	// An unlaunchable java is named the way both platforms agree on it: a path
	// the OS refuses to run. No permission bit, no shell, no /proc.
	t.Run("start_failed", func(t *testing.T) {
		svc, feed := newDiagLauncher(t)
		gameDir := diagInstance(t, "1.99")
		javaDir := t.TempDir()
		javaPath := filepath.Join(javaDir, "no-such-java")
		trace, _ := launchDiag(t, svc, javaPath, gameDir, "1.99")
		assertStartFailed(t, svc, feed, trace, javaDir, filepath.Base(javaPath))
	})

	// A binary that exists but is not runnable stays as extra POSIX coverage of
	// the same stage; the executable bit it needs is a POSIX-only concept.
	t.Run("start_failed_not_executable", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permission bits: Windows has no executable bit to clear")
		}
		svc, feed := newDiagLauncher(t)
		gameDir := diagInstance(t, "1.99")
		javaPath := newFakeJava(t, fakeJavaScript, fakeJavaSpec{})
		javaDir := filepath.Dir(javaPath)
		if err := os.Chmod(javaPath, 0o644); err != nil {
			t.Fatalf("make java non-executable: %v", err)
		}
		trace, _ := launchDiag(t, svc, javaPath, gameDir, "1.99")
		assertStartFailed(t, svc, feed, trace, javaDir, filepath.Base(javaPath))
	})
}

// assertStartFailed pins what a launch that never reached a process reports:
// the real stage, a readable error naming the failing binary, and no exit code.
func assertStartFailed(t *testing.T, svc *LauncherService, feed *diagFeed, trace LaunchTrace, javaDir, binaryName string) {
	t.Helper()
	rec := feed.waitFor(t, trace.ID, LaunchStageStartFailed)
	if rec.ExitCode != nil {
		t.Errorf("exit code = %d, want none when the process did not start", *rec.ExitCode)
	}
	if rec.ExitKind != ExitKindNone {
		t.Errorf("exit kind = %q, want %q", rec.ExitKind, ExitKindNone)
	}
	if !strings.Contains(rec.Reason, "start game") {
		t.Errorf("reason = %q, want the readable start error", rec.Reason)
	}
	// The failing path is named by file, never by directory.
	if strings.Contains(rec.Reason, javaDir) {
		t.Errorf("reason leaked the absolute path: %q", rec.Reason)
	}
	if !strings.Contains(rec.Reason, binaryName) {
		t.Errorf("reason = %q, want it to name the failing binary %q", rec.Reason, binaryName)
	}
	if last, ok := svc.LastLaunchDiagnostic(); !ok || last.LaunchID != trace.ID {
		t.Errorf("LastLaunchDiagnostic = %+v, want the record for %s", last, trace.ID)
	}
}

// TestLaunchDiagnosticsIdentifiesInstance asserts a summary can be traced back
// to the instance it belongs to (version and game directory).
func TestLaunchDiagnosticsIdentifiesInstance(t *testing.T) {
	eachFakeJava(t, fakeJavaSpec{exitCode: 3}, func(t *testing.T, kind, javaPath string) {
		svc, feed := newDiagLauncher(t)
		gameDir := diagInstance(t, "1.99-diag")
		trace := svc.StartLaunch("1.99-diag", "fabric 0.14.21", gameDir)
		startTracedLaunch(t, svc, trace, javaPath, gameDir, "1.99-diag")

		rec := feed.waitFor(t, trace.ID, LaunchStageExited)
		if rec.Version != "1.99-diag" {
			t.Errorf("version = %q, want 1.99-diag", rec.Version)
		}
		if want := filepath.Base(gameDir); rec.Instance != want {
			t.Errorf("instance = %q, want the game dir base name %q", rec.Instance, want)
		}
		if rec.Loader != "fabric 0.14.21" {
			t.Errorf("loader = %q, want fabric 0.14.21", rec.Loader)
		}
		if rec.OS != runtime.GOOS || rec.Arch != runtime.GOARCH {
			t.Errorf("os/arch = %s/%s, want %s/%s", rec.OS, rec.Arch, runtime.GOOS, runtime.GOARCH)
		}
		if rec.ExitCode == nil || *rec.ExitCode != 3 {
			t.Errorf("exit code = %v, want 3", rec.ExitCode)
		}
		// A full local path must never reach the record that the clipboard uses.
		if strings.Contains(mustJSON(t, rec), gameDir) {
			t.Errorf("diagnostic record leaked the game dir: %s", mustJSON(t, rec))
		}
		if summary := LaunchSummaryText(rec); strings.Contains(summary, gameDir) {
			t.Errorf("summary leaked the game dir: %s", summary)
		}
	})
}

// TestLaunchDiagnosticsConcurrentLaunchesAreKeyedByID runs two short-lived
// processes at once with different exit codes: every event must belong to the
// launch id it names, with no cross-talk.
func TestLaunchDiagnosticsConcurrentLaunchesAreKeyedByID(t *testing.T) {
	for _, kind := range fakeJavaKinds() {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			svc, feed := newDiagLauncher(t)

			type attempt struct {
				version string
				gameDir string
				java    string
				code    int
			}
			attempts := []attempt{
				{version: "1.99-a", gameDir: diagInstance(t, "1.99-a"), code: 0},
				{version: "1.99-b", gameDir: diagInstance(t, "1.99-b"), code: 5},
			}
			// t.Fatalf is illegal inside a goroutine, so the fixtures are built
			// before the launches start.
			for i := range attempts {
				attempts[i].java = newFakeJava(t, kind, fakeJavaSpec{exitCode: attempts[i].code})
			}

			var wg sync.WaitGroup
			traces := make([]LaunchTrace, len(attempts))
			for i, at := range attempts {
				wg.Add(1)
				go func(i int, at attempt) {
					defer wg.Done()
					trace := svc.StartLaunch(at.version, "", at.gameDir)
					traces[i] = trace
					startTracedLaunch(t, svc, trace, at.java, at.gameDir, at.version)
				}(i, at)
			}
			wg.Wait()

			for i, at := range attempts {
				rec := feed.waitFor(t, traces[i].ID, LaunchStageExited)
				if rec.ExitCode == nil || *rec.ExitCode != at.code {
					t.Errorf("launch %s (%s): exit code = %v, want %d — events crossed",
						traces[i].ID, at.version, rec.ExitCode, at.code)
				}
				if rec.Version != at.version {
					t.Errorf("launch %s: version = %q, want %q", traces[i].ID, rec.Version, at.version)
				}
				if want := filepath.Base(at.gameDir); rec.Instance != want {
					t.Errorf("launch %s: instance = %q, want %q", traces[i].ID, rec.Instance, want)
				}
				// Every update under one id describes one instance only.
				for _, seen := range feed.forID(traces[i].ID) {
					if seen.Version != at.version || seen.Instance != filepath.Base(at.gameDir) {
						t.Errorf("launch %s produced a foreign record: %+v", traces[i].ID, seen)
					}
				}
			}
			if len(feed.snapshot()) < 4 {
				t.Errorf("expected preparing+exited for both launches, got %+v", feed.snapshot())
			}
		})
	}
}

// TestLaunchDiagnosticsOutOfOrderEventsAreKeyedByID starts two launches whose
// events land in the opposite order: the attempt started second terminates
// first. Correlation is by launch id, so an out-of-order stream must never move
// an exit onto the wrong instance.
func TestLaunchDiagnosticsOutOfOrderEventsAreKeyedByID(t *testing.T) {
	for _, kind := range fakeJavaKinds() {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			svc, feed := newDiagLauncher(t)

			slowDir := diagInstance(t, "1.99-slow")
			fastDir := diagInstance(t, "1.99-fast")
			slowJava := newFakeJava(t, kind, fakeJavaSpec{exitCode: 3, delay: 1200 * time.Millisecond})
			fastJava := newFakeJava(t, kind, fakeJavaSpec{exitCode: 5})

			traceA := svc.StartLaunch("1.99-slow", "", slowDir)
			startTracedLaunch(t, svc, traceA, slowJava, slowDir, "1.99-slow")
			traceB := svc.StartLaunch("1.99-fast", "", fastDir)
			startTracedLaunch(t, svc, traceB, fastJava, fastDir, "1.99-fast")

			// The out-of-order arrival itself: B reports an exit while A has not.
			recB := feed.waitFor(t, traceB.ID, LaunchStageExited)
			if feed.exited(traceA.ID) {
				t.Fatalf("expected %s to still be running when %s exited, got %+v", traceA.ID, traceB.ID, feed.forID(traceA.ID))
			}
			recA := feed.waitFor(t, traceA.ID, LaunchStageExited)

			if recA.Version != "1.99-slow" || recA.ExitCode == nil || *recA.ExitCode != 3 {
				t.Errorf("launch %s (started first) got the other attempt's exit: %+v", traceA.ID, recA)
			}
			if recB.Version != "1.99-fast" || recB.ExitCode == nil || *recB.ExitCode != 5 {
				t.Errorf("launch %s (exited first) got the other attempt's exit: %+v", traceB.ID, recB)
			}
			if want := filepath.Base(slowDir); recA.Instance != want {
				t.Errorf("launch %s: instance = %q, want %q", traceA.ID, recA.Instance, want)
			}
			if want := filepath.Base(fastDir); recB.Instance != want {
				t.Errorf("launch %s: instance = %q, want %q", traceB.ID, recB.Instance, want)
			}
			for _, owned := range []struct {
				id, version string
			}{{traceA.ID, "1.99-slow"}, {traceB.ID, "1.99-fast"}} {
				for _, seen := range feed.forID(owned.id) {
					if seen.Version != owned.version {
						t.Errorf("launch %s produced a foreign record: %+v", owned.id, seen)
					}
				}
			}
			// The default summary is one coherent attempt. B started last, so it
			// stays the newest entry even though A reported after it.
			last, ok := svc.LastLaunchDiagnostic()
			if !ok || last.LaunchID != traceB.ID || last.ExitCode == nil || *last.ExitCode != 5 {
				t.Errorf("LastLaunchDiagnostic = %+v (ok=%v), want the %s record with code 5", last, ok, traceB.ID)
			}
		})
	}
}

// TestLaunchDiagnosticsRedactsCredentials is the slice F candidate gate: the
// synthetic token must reach the game, and must be absent from the on-disk log
// and from the clipboard summary.
func TestLaunchDiagnosticsRedactsCredentials(t *testing.T) {
	const token = "SYNTHETIC-SESSION-TOKEN-4f9a1c"
	for _, kind := range fakeJavaKinds() {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			svc, feed := newDiagLauncher(t)
			// The fake java records what it was actually handed.
			argvDump := filepath.Join(t.TempDir(), "argv.bin")
			javaPath := newFakeJava(t, kind, fakeJavaSpec{argvDump: argvDump})
			gameDir := diagInstance(t, "1.99")

			trace := svc.StartLaunch("1.99", "", gameDir)
			resp := svc.LaunchGameTraced(trace, models.LauncherConfig{JavaPath: javaPath, GameDir: gameDir},
				&models.MinecraftVersion{VersionID: "1.99", VersionType: "release"}, diagAccount(token), nil)
			if !resp.Success {
				t.Fatalf("LaunchGame: %s", resp.Error)
			}
			data := resp.Data.(map[string]interface{})
			if _, leaked := data["args"]; leaked {
				t.Errorf("launch response exposed the argv: %#v", data["args"])
			}
			rec := feed.waitFor(t, trace.ID, LaunchStageExited)
			logPath, _ := data["log_path"].(string)

			// 1. The game received the credential.
			raw, err := os.ReadFile(argvDump)
			if err != nil {
				t.Fatalf("read argv dump: %v", err)
			}
			if !strings.Contains(string(raw), token) || !strings.Contains(string(raw), "--accessToken") {
				t.Errorf("fake java did not receive the credential; argv: %q", raw)
			}

			// 2. The disk log does not contain it.
			logBytes, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("read launch log: %v", err)
			}
			for _, forbidden := range []string{token, "--accessToken", "--userType", "diag-client-token"} {
				if strings.Contains(string(logBytes), forbidden) {
					t.Errorf("launch log contains %q\n%s", forbidden, logBytes)
				}
			}
			// The log is still useful: it names the instance it belongs to.
			for _, want := range []string{"# launch_id: " + trace.ID, "# version: 1.99", "# game_dir: " + gameDir} {
				if !strings.Contains(string(logBytes), want) {
					t.Errorf("launch log missing %q\n%s", want, logBytes)
				}
			}

			// 3. Neither the record, its serialized form, nor the clipboard summary
			//    carries it.
			if strings.Contains(mustJSON(t, rec), token) {
				t.Errorf("diagnostic record carries the token: %s", mustJSON(t, rec))
			}
			if strings.Contains(mustJSON(t, svc.RecentLaunchDiagnostics()), token) {
				t.Error("diagnostic diary carries the token")
			}
			if summary := LaunchSummaryText(rec); strings.Contains(summary, token) {
				t.Errorf("clipboard summary carries the token: %s", summary)
			}
			// 4. Even a credential that sneaks into an error string is scrubbed.
			if got := redactDiagnostic("join failed: --accessToken "+token+" rejected", gameDir); strings.Contains(got, token) {
				t.Errorf("redactDiagnostic kept the token: %q", got)
			}
		})
	}
}

// TestLaunchDiaryKeepsOnlySessionRecent proves there is no history: the diary
// holds only the latest attempts.
func TestLaunchDiaryKeepsOnlySessionRecent(t *testing.T) {
	svc, feed := newDiagLauncher(t)
	ids := make([]string, 0, launchDiaryKeep+4)
	for i := 0; i < launchDiaryKeep+4; i++ {
		ids = append(ids, svc.StartLaunch("1.99", "", t.TempDir()).ID)
	}
	recent := svc.RecentLaunchDiagnostics()
	if len(recent) != launchDiaryKeep {
		t.Fatalf("diary size = %d, want %d", len(recent), launchDiaryKeep)
	}
	if recent[0].LaunchID != ids[len(ids)-1] {
		t.Errorf("newest diary entry = %q, want %q", recent[0].LaunchID, ids[len(ids)-1])
	}
	for _, rec := range recent {
		if rec.LaunchID == ids[0] {
			t.Error("the oldest launch survived in the diary")
		}
	}
	if len(feed.snapshot()) != launchDiaryKeep+4 {
		t.Errorf("sink saw %d events, want one per stage update", len(feed.snapshot()))
	}
}

// TestClassifyExit pins the exit interpretation. The process-state cases use the
// compiled helper so they run on Windows too; only the POSIX fixture can send a
// process its own signal.
func TestClassifyExit(t *testing.T) {
	if got := classifyExit(nil); got.kind != ExitKindCode || got.code == nil || *got.code != 0 {
		t.Errorf("classifyExit(nil) = %+v, want code 0", got)
	}
	if got := classifyExit(os.ErrPermission); got.kind != ExitKindUnknown || got.code != nil {
		t.Errorf("classifyExit(non-exit error) = %+v, want unknown without a code", got)
	}

	// A real wait against a fake java gives the process's own status.
	t.Run("exit_code", func(t *testing.T) {
		eachFakeJava(t, fakeJavaSpec{exitCode: 42}, func(t *testing.T, kind, javaPath string) {
			got := classifyExit(exec.Command(javaPath).Run())
			if got.kind != ExitKindCode || got.code == nil || *got.code != 42 {
				t.Errorf("classifyExit(%s fixture, exit 42) = %+v, want code 42", kind, got)
			}
		})
	})

	t.Run("signal", func(t *testing.T) {
		eachFakeJava(t, fakeJavaSpec{scriptBody: "kill -TERM $$\nexit 99\n"}, func(t *testing.T, kind, javaPath string) {
			got := classifyExit(exec.Command(javaPath).Run())
			if got.kind != ExitKindSignal || got.code != nil {
				t.Errorf("classifyExit(signal) = %+v, want a signal without a code", got)
			}
			if !strings.Contains(got.text, "signal") {
				t.Errorf("classifyExit(signal).text = %q, want it to name the signal", got.text)
			}
		})
	})
}

// TestRedactDiagnosticWindowsPaths uses the onWindows seam so the Windows-shaped
// paths a Windows build would put in an error are covered on Linux. The compiled
// helper fixture (fakejava_fixture_test.go) covers the real Windows process run.
func TestRedactDiagnosticWindowsPaths(t *testing.T) {
	restore := useWindowsSemantics(t)
	defer restore()

	gameDir := `C:\Users\player\AppData\Roaming\.minecraft\instances\factory`
	got := redactDiagnostic(`start game: fork/exec `+gameDir+`\runtime\bin\java.exe: permission denied`, gameDir)
	if strings.Contains(strings.ToLower(got), strings.ToLower(gameDir)) {
		t.Errorf("reason kept the full game dir: %q", got)
	}
	if !strings.Contains(got, "java.exe") {
		t.Errorf("reason lost the useful file name: %q", got)
	}
	if label := dirLabel(gameDir); label != "factory" {
		t.Errorf("dirLabel = %q, want factory", label)
	}
	if osName := diagnosticOS(); osName != "windows" {
		t.Errorf("diagnosticOS = %q, want windows under the seam", osName)
	}
}

func TestDirLabelAndLoaderFields(t *testing.T) {
	if got := dirLabel("/home/lnb/.minecraft/instances/factory"); got != "factory" {
		t.Errorf("dirLabel = %q", got)
	}
	if got := dirLabel(""); got != "unknown" {
		t.Errorf("dirLabel(empty) = %q", got)
	}
	if got := normalizeLoader(""); got != "vanilla" {
		t.Errorf("normalizeLoader(empty) = %q", got)
	}
	if got := loaderLabelOf(&models.MinecraftVersion{LoaderType: "fabric", LoaderVersion: "0.14"}); got != "fabric 0.14" {
		t.Errorf("loaderLabelOf = %q", got)
	}
	if got := loaderLabelOf(&models.MinecraftVersion{LoaderType: "none"}); got != "" {
		t.Errorf("loaderLabelOf(none) = %q, want empty for vanilla", got)
	}
	if got := versionIDOf(nil); got != "unknown" {
		t.Errorf("versionIDOf(nil) = %q", got)
	}
}

func intPtr(n int) *int { return &n }

func mustJSON(t *testing.T, v interface{}) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}
