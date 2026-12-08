package services

// Last-launch bookkeeping for the instance library (spec 0012 §5.2).
//
// The instance library orders rows by the most recent *successful* launch, so
// the launcher needs a per-row timestamp that survives restarts. It lives in
// the existing settings key/value table under "launcher.last_launch" as a JSON
// map of row key → unix milliseconds; no SQLite schema change is involved.
//
// The row key is the same identifier the frontend derives in
// frontend/src/types.ts (versionKey): a JSON array of [version_id, game_dir].
// Two installs of the same version id in different roots therefore get
// independent entries. Corrupt or missing data degrades to an empty map so the
// caller falls back to the stable name/id/dir ordering.

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"HRPMLW/internal/repository"
)

const settingKeyLastLaunch = "launcher.last_launch"

var lastLaunchMu sync.Mutex

// InstanceRowKey builds the stable row identifier shared with the frontend
// (see frontend/src/types.ts versionKey). Encoding mirrors JSON.stringify for a
// two-element array of strings, including the empty game dir.
func InstanceRowKey(versionID, gameDir string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode([]string{versionID, gameDir}); err != nil {
		return versionID
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// LastLaunchTimes returns the persisted last-launch timestamps per row key.
// Missing, unreadable, or malformed settings yield an empty map rather than an
// error: ordering is a convenience, never a hard dependency.
func (l *LauncherService) LastLaunchTimes() map[string]int64 {
	settings, _ := loadLauncherSettings()
	return parseLastLaunchTimes(settings[settingKeyLastLaunch])
}

func parseLastLaunchTimes(raw string) map[string]int64 {
	out := map[string]int64{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return map[string]int64{}
	}
	return out
}

// RecordLastLaunch stores the launch time for one instance row. Failures are
// returned to the caller but never affect the launch itself.
func (l *LauncherService) RecordLastLaunch(versionID, gameDir string, at time.Time) error {
	if versionID == "" {
		return nil
	}
	lastLaunchMu.Lock()
	defer lastLaunchMu.Unlock()

	settings, _ := loadLauncherSettings()
	times := parseLastLaunchTimes(settings[settingKeyLastLaunch])
	times[InstanceRowKey(versionID, gameDir)] = at.UnixMilli()
	raw, err := json.Marshal(times)
	if err != nil {
		return err
	}
	return repository.NewSettingRepository().
		Set(settingKeyLastLaunch, string(raw), "json", "Last successful launch time per instance row")
}
