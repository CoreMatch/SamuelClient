// launchDiagnostics.ts is the pure model behind the launch-diagnostic card
// (spec 0012 §8): one record per launch id, so an adjacent or out-of-order
// stage notification still resolves to the attempt it belongs to. Nothing here
// renders or calls Wails, which keeps the attribution rules testable.

import type { I18nKey } from './i18n';
import type { BadgeTone } from './ui/badge';

// The backend keeps only the most recent attempts of this session in memory;
// the same bound keeps the frontend list from growing without end.
export const MAX_LAUNCH_DIAGNOSTICS = 8;

export const LAUNCH_STAGES = ['preparing', 'start_failed', 'exited'] as const;
export type LaunchStage = (typeof LAUNCH_STAGES)[number];

export const LAUNCH_EXIT_KINDS = ['none', 'code', 'signal', 'unknown'] as const;
export type LaunchExitKind = (typeof LAUNCH_EXIT_KINDS)[number];

// LaunchDiagnostic mirrors services.LaunchDiagnostics field for field. The text
// is already sanitized in Go: no argv, no token, no full path, no log lines.
export interface LaunchDiagnostic {
  launch_id: string;
  stage: string;
  os: string;
  arch: string;
  version: string;
  loader: string;
  instance: string;
  exit_kind: string;
  exit_code: number | null;
  exit: string;
  reason: string;
  at: string;
}

const STAGES: Record<string, LaunchStage> = {
  preparing: 'preparing',
  start_failed: 'start_failed',
  exited: 'exited',
};

function text(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

// parseLaunchDiagnostic accepts one launcher:diagnostics payload. A payload
// without a launch id cannot be attributed, so it is dropped rather than
// guessed at.
export function parseLaunchDiagnostic(value: unknown): LaunchDiagnostic | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const raw = value as Record<string, unknown>;
  const launchId = text(raw.launch_id);
  if (!launchId) return null;
  const stage = STAGES[raw.stage as string] ?? '';
  const code = typeof raw.exit_code === 'number' && Number.isFinite(raw.exit_code) ? raw.exit_code : null;
  return {
    launch_id: launchId,
    stage,
    os: text(raw.os),
    arch: text(raw.arch),
    version: text(raw.version),
    loader: text(raw.loader),
    instance: text(raw.instance),
    exit_kind: (LAUNCH_EXIT_KINDS as readonly string[]).includes(text(raw.exit_kind)) ? text(raw.exit_kind) : 'unknown',
    // An absent or null exit code stays null: "not started" must never render 0.
    exit_code: stage === 'exited' ? code : null,
    exit: text(raw.exit),
    reason: text(raw.reason),
    at: text(raw.at),
  };
}

// parseLaunchDiagnostics accepts the GetLaunchDiagnostics list, newest first.
export function parseLaunchDiagnostics(data: unknown): LaunchDiagnostic[] {
  if (!Array.isArray(data)) return [];
  return data.map(parseLaunchDiagnostic).filter((rec): rec is LaunchDiagnostic => rec !== null);
}

const STAGE_RANK: Record<string, number> = { '': 0, preparing: 1, start_failed: 2, exited: 3 };

// moreAdvanced picks the record that tells the player more about one attempt:
// a later stage wins, then a later timestamp, then a readable reason.
function moreAdvanced(current: LaunchDiagnostic, next: LaunchDiagnostic): LaunchDiagnostic {
  const rank = (STAGE_RANK[current.stage] ?? 0) - (STAGE_RANK[next.stage] ?? 0);
  if (rank !== 0) return rank > 0 ? current : next;
  const at = Date.parse(current.at) - Date.parse(next.at);
  if (Number.isFinite(at) && at !== 0) return at > 0 ? current : next;
  if (!current.reason && next.reason) return next;
  if (current.reason && !next.reason) return current;
  return next;
}

// mergeLaunchDiagnostic folds one notification into the session list, keeping a
// single record per launch id. A first sighting is put on top: the newest
// attempt is what the card shows.
export function mergeLaunchDiagnostic(current: LaunchDiagnostic[], value: unknown): LaunchDiagnostic[] {
  const next = parseLaunchDiagnostic(value);
  if (!next) return current;
  const index = current.findIndex(rec => rec.launch_id === next.launch_id);
  if (index === -1) return [next, ...current].slice(0, MAX_LAUNCH_DIAGNOSTICS);
  const merged = [...current];
  merged[index] = moreAdvanced(merged[index], next);
  return merged;
}

// mergeLaunchDiagnostics folds a hydrated list (newest first) into the live one.
// A record that was already seen live stays where it is — it belongs to a newer
// attempt than the rest of the diary — and an unseen one is appended in the
// order it arrives, which keeps the list newest first. Merging never rewinds a
// record: moreAdvanced decides per launch id.
export function mergeLaunchDiagnostics(current: LaunchDiagnostic[], incoming: LaunchDiagnostic[]): LaunchDiagnostic[] {
  let merged = [...current];
  for (const rec of incoming) {
    const index = merged.findIndex(seen => seen.launch_id === rec.launch_id);
    if (index === -1) merged = [...merged, rec];
    else {
      const next = [...merged];
      next[index] = moreAdvanced(next[index], rec);
      merged = next;
    }
  }
  return merged.slice(0, MAX_LAUNCH_DIAGNOSTICS);
}

// latestLaunchDiagnostic is the most recent attempt of this session.
export function latestLaunchDiagnostic(records: LaunchDiagnostic[]): LaunchDiagnostic | null {
  return records[0] ?? null;
}

// pickLaunchDiagnostic attributes a diagnostic to the launch request the player
// just sent; an unknown id yields null so the caller can fall back to latest.
export function pickLaunchDiagnostic(records: LaunchDiagnostic[], launchId: string): LaunchDiagnostic | null {
  if (!launchId) return null;
  return records.find(rec => rec.launch_id === launchId) ?? null;
}

export function stageKey(stage: string): I18nKey {
  return stage === 'exited'
    ? 'diag.stage.exited'
    : stage === 'start_failed'
      ? 'diag.stage.startFailed'
      : stage === 'preparing'
        ? 'diag.stage.preparing'
        : 'diag.stage.unknown';
}

// exitKey answers the one question the card must not guess: is there an exit
// code at all? A launch that never started reports diag.exitNotStarted, and a
// record that claims a code without carrying one reports diag.exitUnknown
// rather than rendering a placeholder.
export function exitKey(rec: LaunchDiagnostic): I18nKey {
  if (rec.exit_kind === 'signal') return 'diag.exitSignal';
  if (rec.exit_kind === 'code') return rec.exit_code === null ? 'diag.exitUnknown' : 'diag.exitCode';
  if (rec.exit_kind === 'unknown') return 'diag.exitUnknown';
  return 'diag.exitNotStarted';
}

// diagnosticTone keeps the badge honest: a clean exit is not alarming, a failed
// start is.
export function diagnosticTone(rec: LaunchDiagnostic): BadgeTone {
  if (rec.stage === 'start_failed') return 'danger';
  if (rec.stage !== 'exited') return 'info';
  return rec.exit_kind === 'code' && rec.exit_code === 0 ? 'success' : 'warning';
}

// diagnosticSystem is the OS/version pair the summary is asked to carry.
export function diagnosticSystem(rec: LaunchDiagnostic): string {
  return rec.arch ? `${rec.os}/${rec.arch}` : rec.os;
}
