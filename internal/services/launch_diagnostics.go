package services

// launch_diagnostics.go implements the launch diagnostic record of spec 0012
// §8 (slice F): a small, session-scoped, sanitized description of the launch
// attempts made since the app started, keyed by a launch id so a process, the
// launch request that spawned it and the instance it belongs to stay associated
// even when two launches interleave.
//
// NO-LOG-CREDENTIALS is the contract that shapes every type in this file: the
// fixed fields below are the whole record. Nothing here ever carries the launch
// argv, an access/client token, a full local path or raw game output. Free text
// (the readable error of a failed stage) runs through redactDiagnostic first.
// There is no history database — the diary holds only the most recent attempts
// in memory and a restart clears it.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"HRPMLW/internal/models"
)

// Launch stages (spec 0012 §8). A diagnostic always names the stage the attempt
// really reached; the launcher never guesses a root cause.
const (
	// LaunchStagePreparing is the check/prepare phase: version metadata, the
	// authlib-injector agent, the log file, a repair pass or the join target.
	LaunchStagePreparing = "preparing"
	// LaunchStageStartFailed means the game binary could not be exec'd.
	LaunchStageStartFailed = "start_failed"
	// LaunchStageExited means a started process terminated; the record then
	// carries the honest exit facts.
	LaunchStageExited = "exited"
)

// Exit kinds. `none` is what a launch that never started reports: there is no
// exit code to show, so ExitCode stays nil instead of a fabricated number.
const (
	ExitKindNone    = "none"
	ExitKindCode    = "code"
	ExitKindSignal  = "signal"
	ExitKindUnknown = "unknown"
)

// launchDiaryKeep bounds the in-session diary. Spec 0012 §8 asks for the most
// recent diagnostic only; a handful of slots keeps concurrent launches correctly
// attributable without pretending to be a history store.
const launchDiaryKeep = 8

// LaunchTrace carries the identity of one launch attempt through the pipeline.
// The binding creates it as soon as a request is accepted, hands it to the
// service, and every later stage update (including the one from cmd.Wait) refers
// to the same attempt by ID.
type LaunchTrace struct {
	ID        string
	VersionID string
	Loader    string
	GameDir   string
	StartedAt time.Time
	// Secrets are the values that must never surface in a diagnostic. They are
	// held only to scrub them out of an error string; the record itself never
	// includes them and the trace is never persisted or returned to the
	// frontend.
	Secrets []string
}

// LaunchDiagnostics is the sanitized summary of one attempt. Field set is fixed
// on purpose: the clipboard summary is generated from exactly these values.
type LaunchDiagnostics struct {
	LaunchID string `json:"launch_id"`
	Stage    string `json:"stage"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	Loader   string `json:"loader"`
	// Instance is the base name of the game root, never the full path, so a row
	// can be recognized without publishing the player's filesystem layout.
	Instance string `json:"instance"`
	ExitKind string `json:"exit_kind"`
	// ExitCode is nil whenever no real code exists: the process never started,
	// it died from a signal, or the platform did not report one.
	ExitCode *int   `json:"exit_code"`
	Exit     string `json:"exit"`
	Reason   string `json:"reason,omitempty"`
	At       string `json:"at"`
}

// SetDiagnosticsSink installs the observer the app shell uses to forward every
// diagnostic update as a Wails event. Passing nil removes it. The sink runs on
// the goroutine that recorded the update and outside the diary lock.
func (l *LauncherService) SetDiagnosticsSink(sink func(LaunchDiagnostics)) {
	l.diagMu.Lock()
	l.diagSink = sink
	l.diagMu.Unlock()
}

// StartLaunch opens a diagnostic record for a launch request at the preparing
// stage and returns the trace that identifies it from here on.
func (l *LauncherService) StartLaunch(versionID, loader, gameDir string) LaunchTrace {
	trace := LaunchTrace{
		ID:        newLaunchID(),
		VersionID: versionID,
		Loader:    normalizeLoader(loader),
		GameDir:   gameDir,
		StartedAt: time.Now(),
	}
	l.recordLaunch(trace, LaunchStagePreparing, "", nil)
	return trace
}

// FailLaunch marks an attempt that never ran: stage is preparing or
// start_failed and the record deliberately has no exit code.
func (l *LauncherService) FailLaunch(trace LaunchTrace, stage, reason string) {
	if stage == LaunchStageExited {
		stage = LaunchStagePreparing
	}
	l.recordLaunch(trace, stage, reason, nil)
}

// FinishLaunch records the termination of a started process from the error the
// original cmd.Wait() returned. It is called exactly once per attempt, on the
// same goroutine that waited.
func (l *LauncherService) FinishLaunch(trace LaunchTrace, waitErr error) {
	l.recordLaunch(trace, LaunchStageExited, waitErrText(waitErr), classifyExit(waitErr))
}

// RecentLaunchDiagnostics returns the in-session diary, most recent first.
func (l *LauncherService) RecentLaunchDiagnostics() []LaunchDiagnostics {
	l.diagMu.Lock()
	defer l.diagMu.Unlock()
	out := make([]LaunchDiagnostics, 0, len(l.diagOrder))
	for i := len(l.diagOrder) - 1; i >= 0; i-- {
		if rec, ok := l.diagRecords[l.diagOrder[i]]; ok {
			out = append(out, rec)
		}
	}
	return out
}

// LastLaunchDiagnostic is the summary the UI shows by default: the update that
// arrived last for the most recently started attempt.
func (l *LauncherService) LastLaunchDiagnostic() (LaunchDiagnostics, bool) {
	recent := l.RecentLaunchDiagnostics()
	if len(recent) == 0 {
		return LaunchDiagnostics{}, false
	}
	return recent[0], true
}

// recordLaunch writes one stage update and notifies the sink.
func (l *LauncherService) recordLaunch(trace LaunchTrace, stage, reason string, exit *launchExit) {
	if trace.ID == "" {
		return
	}
	rec := LaunchDiagnostics{
		LaunchID: trace.ID,
		Stage:    stage,
		OS:       diagnosticOS(),
		Arch:     runtime.GOARCH,
		Version:  trace.VersionID,
		Loader:   normalizeLoader(trace.Loader),
		Instance: dirLabel(trace.GameDir),
		At:       time.Now().Format(time.RFC3339),
	}
	if exit == nil {
		rec.ExitKind = ExitKindNone
		rec.Exit = "not started"
	} else {
		rec.ExitKind = exit.kind
		rec.ExitCode = exit.code
		rec.Exit = exit.text
	}
	if reason != "" {
		rec.Reason = redactDiagnostic(reason, trace.GameDir, trace.Secrets...)
	}
	if rec.Version == "" {
		rec.Version = "unknown"
	}

	l.diagMu.Lock()
	if l.diagRecords == nil {
		l.diagRecords = map[string]LaunchDiagnostics{}
	}
	if _, seen := l.diagRecords[rec.LaunchID]; !seen {
		l.diagOrder = append(l.diagOrder, rec.LaunchID)
	}
	l.diagRecords[rec.LaunchID] = rec
	for len(l.diagOrder) > launchDiaryKeep {
		delete(l.diagRecords, l.diagOrder[0])
		l.diagOrder = l.diagOrder[1:]
	}
	sink := l.diagSink
	l.diagMu.Unlock()

	if sink != nil {
		sink(rec)
	}
}

// launchExit is the honest result of waiting for a process.
type launchExit struct {
	kind string
	code *int
	text string
}

// classifyExit turns the error returned by the one cmd.Wait() call in the
// output-pump goroutine into exit facts. A nil error is code 0, a real exit
// status keeps its code, a signal is reported as a signal with no code, and
// anything else is reported as unknown rather than guessed.
func classifyExit(waitErr error) *launchExit {
	if waitErr == nil {
		zero := 0
		return &launchExit{kind: ExitKindCode, code: &zero, text: "code 0"}
	}
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		return &launchExit{kind: ExitKindUnknown, text: "unknown"}
	}
	if code := exitErr.ExitCode(); code >= 0 {
		kept := code
		return &launchExit{kind: ExitKindCode, code: &kept, text: fmt.Sprintf("code %d", code)}
	}
	// ExitCode() is -1 when the process was terminated by a signal (POSIX) or
	// when no status is available at all. Wait reports signals as
	// "signal: ..."; go with that rather than inventing a number.
	if text := strings.TrimSpace(exitErr.Error()); strings.HasPrefix(text, "signal") {
		return &launchExit{kind: ExitKindSignal, text: text}
	}
	return &launchExit{kind: ExitKindUnknown, text: "unknown"}
}

// waitErrText renders a wait error without leaking argv (the process command
// line is never part of exec.ExitError's message).
func waitErrText(waitErr error) string {
	if waitErr == nil {
		return ""
	}
	return waitErr.Error()
}

// diagnosticOS reports the operating system for the summary. It follows the
// onWindows seam so the Windows-shaped records (paths, argv fixtures) can be
// exercised by the Linux unit tests.
func diagnosticOS() string {
	if onWindows() {
		return "windows"
	}
	return runtime.GOOS
}

// newLaunchID mints the opaque id that correlates a process, its launch request
// and its instance.
func newLaunchID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("l%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// LaunchSummaryText renders the fixed-field, clipboard-ready summary of one
// attempt (spec 0012 §8). It reads only the sanitized record, so the summary
// cannot gain a credential, a full local path or a raw log line.
func LaunchSummaryText(rec LaunchDiagnostics) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Samuel Client launch diagnostic\n")
	fmt.Fprintf(&out, "launch_id: %s\n", rec.LaunchID)
	fmt.Fprintf(&out, "stage: %s\n", rec.Stage)
	fmt.Fprintf(&out, "os: %s/%s\n", rec.OS, rec.Arch)
	fmt.Fprintf(&out, "version: %s\n", rec.Version)
	fmt.Fprintf(&out, "loader: %s\n", rec.Loader)
	fmt.Fprintf(&out, "instance: %s\n", rec.Instance)
	fmt.Fprintf(&out, "exit: %s\n", rec.Exit)
	if rec.Reason != "" {
		fmt.Fprintf(&out, "reason: %s\n", rec.Reason)
	}
	fmt.Fprintf(&out, "time: %s", rec.At)
	return out.String()
}

// versionIDOf names the installed profile for the summary; a missing record is
// reported as unknown rather than guessed.
func versionIDOf(version *models.MinecraftVersion) string {
	if version == nil || strings.TrimSpace(version.VersionID) == "" {
		return "unknown"
	}
	return strings.TrimSpace(version.VersionID)
}

// loaderLabelOf renders the mod loader field ("fabric", "forge 47.1.0", …) and
// leaves it empty for vanilla so normalizeLoader can fill the explicit word.
func loaderLabelOf(version *models.MinecraftVersion) string {
	if version == nil {
		return ""
	}
	loader := strings.TrimSpace(version.LoaderType)
	if loader == "" || strings.EqualFold(loader, "none") {
		return ""
	}
	if build := strings.TrimSpace(version.LoaderVersion); build != "" {
		return loader + " " + build
	}
	return loader
}

// normalizeLoader turns an empty loader into an explicit word so the summary
// never shows a blank field.
func normalizeLoader(loader string) string {
	if strings.TrimSpace(loader) == "" {
		return "vanilla"
	}
	return strings.TrimSpace(loader)
}

// dirLabel is the instance field of the summary: the base name of the game root
// only. Windows and POSIX separators are both handled because a record can be
// produced for either platform.
func dirLabel(gameDir string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(gameDir), `/\`)
	if trimmed == "" {
		return "unknown"
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		trimmed = trimmed[idx+1:]
	}
	if trimmed == "" {
		return "unknown"
	}
	return trimmed
}

// Absolute paths appear in Go error strings (fork/exec, mkdir, open). A
// diagnostic may name the failing file but must not publish where the player
// keeps it, so every multi-segment path collapses to its base name.
var (
	posixPathRe   = regexp.MustCompile(`(?:/[A-Za-z0-9._@+-]+){2,}/?`)
	windowsPathRe = regexp.MustCompile(`[A-Za-z]:[\\/](?:[^"'|<>\r\n\t ]+[\\/]?)+`)
)

// redactDiagnostic produces the single free-text field of the summary: one
// bounded line, without a credential, the game root, other absolute paths, or
// any other argv value the launch command carried.
func redactDiagnostic(reason, gameDir string, secrets ...string) string {
	text := strings.Join(strings.Fields(reason), " ")
	text = redactCredentialValues(text, secrets...)
	text = argvCredentialRe.ReplaceAllString(text, "$1 [redacted]")
	if trimmed := strings.TrimSpace(gameDir); trimmed != "" {
		if onWindows() {
			text = replaceFold(text, trimmed, "[dir]")
		} else {
			text = strings.ReplaceAll(text, trimmed, "[dir]")
		}
	}
	text = windowsPathRe.ReplaceAllStringFunc(text, baseOfPath)
	text = posixPathRe.ReplaceAllStringFunc(text, baseOfPath)
	if runes := []rune(text); len(runes) > 240 {
		text = string(runes[:240]) + "…"
	}
	return text
}

// argvCredentialRe catches the credential-bearing launch flags by name. The
// flag spellings are exact argv tokens, so ordinary error prose is untouched.
var argvCredentialRe = regexp.MustCompile(`(?i)(--?(?:accessToken|access_token|xauth|user_properties|userType))[\s=]+[^\s]+`)

// redactCredentialValues replaces every occurrence of a known secret value,
// longest first so a token that contains another still disappears entirely.
func redactCredentialValues(text string, secrets ...string) string {
	known := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if len(strings.TrimSpace(secret)) >= 6 {
			known = append(known, strings.TrimSpace(secret))
		}
	}
	sort.SliceStable(known, func(i, j int) bool { return len(known[i]) > len(known[j]) })
	for _, secret := range known {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}

// baseOfPath keeps the last component of a path-like fragment.
func baseOfPath(match string) string {
	trimmed := strings.TrimRight(match, `/\`)
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
}

// replaceFold is strings.ReplaceAll under case-insensitive comparison, the
// Windows path-matching semantics the rest of the launcher already uses.
func replaceFold(text, old, replacement string) string {
	if old == "" {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		if i+len(old) <= len(text) && strings.EqualFold(text[i:i+len(old)], old) {
			out.WriteString(replacement)
			i += len(old)
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}
