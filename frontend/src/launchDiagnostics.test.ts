import { describe, expect, it } from 'vitest';
import {
  MAX_LAUNCH_DIAGNOSTICS,
  diagnosticSystem,
  diagnosticTone,
  exitKey,
  latestLaunchDiagnostic,
  mergeLaunchDiagnostic,
  mergeLaunchDiagnostics,
  parseLaunchDiagnostic,
  parseLaunchDiagnostics,
  pickLaunchDiagnostic,
  stageKey,
  type LaunchDiagnostic,
} from './launchDiagnostics';
import { initLocale, t } from './i18n';

// Payload shape as emitted by launcher:diagnostics (services.LaunchDiagnostics).
function record(overrides: Partial<LaunchDiagnostic> = {}): LaunchDiagnostic {
  return {
    launch_id: 'aaaaaaaaaaaaaaaa',
    stage: 'exited',
    os: 'linux',
    arch: 'amd64',
    version: '1.20.4',
    loader: 'fabric 0.14.21',
    instance: 'root-a',
    exit_kind: 'code',
    exit_code: 0,
    exit: 'code 0',
    reason: '',
    at: '2026-12-09T10:00:00Z',
    ...overrides,
  };
}

describe('parseLaunchDiagnostic', () => {
  it('accepts the payload the launcher emits', () => {
    expect(parseLaunchDiagnostic(record())).toEqual(record());
  });

  it('drops anything it cannot attribute to a launch', () => {
    expect(parseLaunchDiagnostic(null)).toBeNull();
    expect(parseLaunchDiagnostic('exited')).toBeNull();
    expect(parseLaunchDiagnostic({ stage: 'exited' })).toBeNull();
    expect(parseLaunchDiagnostic([])).toBeNull();
  });

  it('keeps a foreign stage readable instead of inventing one', () => {
    const parsed = parseLaunchDiagnostic(record({ stage: 'crashed' }));
    expect(parsed?.stage).toBe('');
    expect(stageKey(parsed?.stage ?? '')).toBe('diag.stage.unknown');
  });

  it('never turns a launch that did not start into exit code 0', () => {
    const notStarted = parseLaunchDiagnostic(record({ stage: 'preparing', exit_kind: 'none', exit_code: null, exit: 'not started' }));
    expect(notStarted?.exit_code).toBeNull();
    expect(exitKey(notStarted!)).toBe('diag.exitNotStarted');
    expect(t(exitKey(notStarted!))).toBe('No exit code: the game process never started');
  });

  it('reports the code it was given, including a clean zero', () => {
    expect(exitKey(parseLaunchDiagnostic(record())!)).toBe('diag.exitCode');
    expect(t('diag.exitCode', { code: 0 })).toBe('Exit code 0');
    expect(exitKey(parseLaunchDiagnostic(record({ exit_kind: 'signal', exit_code: null }))!)).toBe('diag.exitSignal');
    expect(exitKey(parseLaunchDiagnostic(record({ exit_kind: 'unknown', exit_code: null }))!)).toBe('diag.exitUnknown');
  });

  it('reads the session list newest first and ignores malformed entries', () => {
    const records = parseLaunchDiagnostics([record(), { stage: 'exited' }, 7, record({ launch_id: 'bbbbbbbbbbbbbbbb' })]);
    expect(records.map(r => r.launch_id)).toEqual(['aaaaaaaaaaaaaaaa', 'bbbbbbbbbbbbbbbb']);
    expect(parseLaunchDiagnostics(undefined)).toEqual([]);
  });
});

describe('mergeLaunchDiagnostic (attribution by launch id)', () => {
  it('puts a new attempt on top, so the card shows the most recent one', () => {
    const merged = mergeLaunchDiagnostic([record()], record({ launch_id: 'bbbbbbbbbbbbbbbb' }));
    expect(merged.map(r => r.launch_id)).toEqual(['bbbbbbbbbbbbbbbb', 'aaaaaaaaaaaaaaaa']);
  });

  it('advances a record in place instead of duplicating the attempt', () => {
    const preparing = mergeLaunchDiagnostic([], record({ launch_id: 'bbbbbbbbbbbbbbbb', stage: 'preparing' }));
    const merged = mergeLaunchDiagnostic(preparing, record({ launch_id: 'bbbbbbbbbbbbbbbb', stage: 'exited' }));
    expect(merged).toHaveLength(1);
    expect(merged[0].launch_id).toBe('bbbbbbbbbbbbbbbb');
    expect(merged[0].stage).toBe('exited');
  });

  it('never lets an out-of-order notification rewind a finished attempt', () => {
    const exited = mergeLaunchDiagnostic([], record({ exit_code: 7 }));
    const late = mergeLaunchDiagnostic(exited, record({ stage: 'preparing', exit_kind: 'none', exit_code: null, reason: 'checking files' }));
    expect(late[0].stage).toBe('exited');
    expect(late[0].exit_code).toBe(7);
  });

  it('keeps a failure reason that arrives with the same stage', () => {
    const opened = mergeLaunchDiagnostic([], record({ stage: 'preparing', exit_kind: 'none', exit_code: null }));
    const failed = mergeLaunchDiagnostic(opened, record({
      stage: 'preparing', exit_kind: 'none', exit_code: null, reason: 'version json not found',
    }));
    expect(failed).toHaveLength(1);
    expect(failed[0].reason).toBe('version json not found');
  });

  it('tells two adjacent launches apart instead of cross-talking', () => {
    let state: LaunchDiagnostic[] = [];
    state = mergeLaunchDiagnostic(state, record({ launch_id: 'l1', stage: 'preparing', exit_kind: 'none', exit_code: null }));
    state = mergeLaunchDiagnostic(state, record({ launch_id: 'l2', stage: 'preparing', exit_kind: 'none', exit_code: null, instance: 'root-b' }));
    state = mergeLaunchDiagnostic(state, record({ launch_id: 'l1', exit_code: 0, instance: 'root-a' }));
    state = mergeLaunchDiagnostic(state, record({ launch_id: 'l2', exit_code: 5, instance: 'root-b' }));

    expect(pickLaunchDiagnostic(state, 'l1')).toEqual(expect.objectContaining({ instance: 'root-a', exit_code: 0 }));
    expect(pickLaunchDiagnostic(state, 'l2')).toEqual(expect.objectContaining({ instance: 'root-b', exit_code: 5 }));
    expect(latestLaunchDiagnostic(state)?.launch_id).toBe('l2');
  });

  it('bounds the session list like the launcher diary does', () => {
    let state: LaunchDiagnostic[] = [];
    for (let i = 0; i < MAX_LAUNCH_DIAGNOSTICS + 4; i += 1) {
      state = mergeLaunchDiagnostic(state, record({ launch_id: `id-${i}` }));
    }
    expect(state).toHaveLength(MAX_LAUNCH_DIAGNOSTICS);
    expect(state[0].launch_id).toBe(`id-${MAX_LAUNCH_DIAGNOSTICS + 3}`);
  });

  it('ignores a payload it cannot parse', () => {
    const state = mergeLaunchDiagnostic([], record());
    expect(mergeLaunchDiagnostic(state, null)).toEqual(state);
  });
});

describe('mergeLaunchDiagnostics (hydration after live events)', () => {
  it('folds the newest-first diary in without rewinding a stage', () => {
    const live = mergeLaunchDiagnostic([], record({ launch_id: 'l1', exit_code: 3 }));
    const hydrated = mergeLaunchDiagnostics(live, [
      record({ launch_id: 'l1', stage: 'preparing', exit_kind: 'none', exit_code: null }),
      record({ launch_id: 'l0', stage: 'exited', exit_code: 0 }),
    ]);
    expect(hydrated.map(r => r.launch_id)).toEqual(['l1', 'l0']);
    expect(hydrated[0].exit_code).toBe(3);
  });
});

describe('display helpers', () => {
  initLocale();

  it('names the stages in the current language', () => {
    expect(t(stageKey('preparing'))).toBe('Preparing');
    expect(t(stageKey('start_failed'))).toBe('Process failed to start');
    expect(t(stageKey('exited'))).toBe('Process exited');
  });

  it('colors the badge by what actually happened', () => {
    expect(diagnosticTone(record({ stage: 'exited', exit_code: 0 }))).toBe('success');
    expect(diagnosticTone(record({ stage: 'exited', exit_code: 1 }))).toBe('warning');
    expect(diagnosticTone(record({ stage: 'start_failed', exit_kind: 'none', exit_code: null }))).toBe('danger');
    expect(diagnosticTone(record({ stage: 'preparing', exit_kind: 'none', exit_code: null }))).toBe('info');
  });

  it('joins os and arch only when both are known', () => {
    expect(diagnosticSystem(record())).toBe('linux/amd64');
    expect(diagnosticSystem(record({ arch: '' }))).toBe('linux');
  });

  it('has a copy label in both catalogues', () => {
    const keys = ['diag.title', 'diag.copy', 'diag.copied', 'diag.copyFailed', 'diag.launchId', 'diag.reason'] as const;
    for (const key of keys) expect(t(key).length).toBeGreaterThan(0);
  });
});
