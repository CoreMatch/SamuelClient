import { beforeEach, describe, expect, it, vi } from 'vitest';
import { GetJavaInstallations, GetLauncherConfig, LaunchGame } from '../wailsjs/go/main/App';
import {
  DEFAULT_LAUNCH_SETTINGS,
  JAVA_STORAGE_KEY,
  buildLaunchRequest,
  detectLoader,
  launchInstance,
  loadLaunchContext,
  pickJavaInstallation,
  sessionGap,
  type JavaInstallation,
} from './launch';
import { diskRowFromVersion, versionKey, type DiskVersion, type InstalledVersion } from './types';
import { t } from './i18n';
import type { StoredAccount } from './accountStorage';

vi.mock('../wailsjs/go/main/App', () => ({
  LaunchGame: vi.fn(async () => ({ success: true, data: { pid: 4242, launch_id: 'a1b2c3d4e5f60718' } })),
  GetJavaInstallations: vi.fn(),
  GetLauncherConfig: vi.fn(),
}));

const account: StoredAccount = {
  id: 'acct-1',
  username: 'Player',
  uuid: '0b9f1c2e-0000-0000-0000-000000000000',
  authType: 'desktop', owner: 'subject',
  accessToken: 'token',
  clientToken: 'client',
};

function row(id: string, gameDir?: string, extra: Partial<InstalledVersion> = {}): InstalledVersion {
  return { id, type: 'release', installed: true, gameDir, ...extra };
}

describe('buildLaunchRequest (A1)', () => {
  it('sends the game root of the row that was clicked', () => {
    const a = buildLaunchRequest(row('1.20.4', '/games/root-a'), account, '/jdk/bin/java', DEFAULT_LAUNCH_SETTINGS);
    const b = buildLaunchRequest(row('1.20.4', '/games/root-b'), account, '/jdk/bin/java', DEFAULT_LAUNCH_SETTINGS);

    expect(a.game_dir).toBe('/games/root-a');
    expect(b.game_dir).toBe('/games/root-b');
    expect(a.version_id).toBe(b.version_id);
  });

  it('sends an empty game root for a legacy row so the backend default applies', () => {
    const request = buildLaunchRequest(row('1.19.4'), account, '', DEFAULT_LAUNCH_SETTINGS);
    expect(request.game_dir).toBe('');
  });

  it('carries loader hints parsed from the profile id', () => {
    expect(detectLoader('fabric-loader-0.15.3-1.20.4')).toEqual({ type: 'fabric', version: '0.15.3' });
    expect(detectLoader('1.20.4-forge-49.0.14')).toEqual({ type: 'forge', version: '49.0.14' });
    expect(detectLoader('1.20.4')).toBeNull();

    const request = buildLaunchRequest(
      row('fabric-loader-0.15.3-1.20.4', '/games/root-a', { loaderType: 'fabric', loaderVersion: '0.15.3' }),
      account, '', DEFAULT_LAUNCH_SETTINGS,
    );
    expect(request.loader_type).toBe('fabric');
    expect(request.loader_version).toBe('0.15.3');

    // A vanilla profile sends no loader hint at all.
    const vanilla = buildLaunchRequest(row('1.20.4', '/games/root-a'), account, '', DEFAULT_LAUNCH_SETTINGS);
    expect(vanilla.loader_type).toBe('');
    expect(vanilla.loader_version).toBe('');
  });
});

describe('launchInstance (A1)', () => {
  beforeEach(() => vi.mocked(LaunchGame).mockClear());

  it('reports the pid of a started game', async () => {
    const outcome = await launchInstance(row('1.20.4', '/games/root-a'), account, { javaPath: '/jdk/bin/java' });
    // The launch id is what ties this request to its launcher:diagnostics
    // records, so the shared path has to carry it out of the binding (F).
    expect(outcome).toEqual({ status: 'launched', pid: 4242, launchId: 'a1b2c3d4e5f60718' });
    expect(vi.mocked(LaunchGame)).toHaveBeenCalledWith(expect.objectContaining({ game_dir: '/games/root-a' }));
  });

  it('reports a readable error instead of throwing when the backend fails', async () => {
    vi.mocked(LaunchGame).mockResolvedValue({ success: false, error: 'jar missing', data: undefined });
    const outcome = await launchInstance(row('1.20.4', '/games/root-a'), account, { javaPath: '' });
    expect(outcome).toEqual({ status: 'failed', error: 'jar missing' });
  });

  it('reports a failure when the binding rejects', async () => {
    // Queued once so the rejected promise is exactly the one the call awaits.
    vi.mocked(LaunchGame).mockRejectedValueOnce(new Error('binding unavailable'));
    const outcome = await launchInstance(row('1.20.4', '/games/root-a'), account, { javaPath: '' });
    expect(outcome).toEqual({ status: 'failed', error: t('play.launchFailed') });
  });
});

describe('session and java selection (A4)', () => {
  it('classifies a missing or incomplete account reference', () => {
    expect(sessionGap(null)).toBe('missing');
    expect(sessionGap({ ...account, owner: undefined })).toBe('expired');
    expect(sessionGap({ ...account, authType: 'microsoft', id: '' })).toBe('expired');
    expect(sessionGap(account)).toBeNull();
  });

  it('restores the stored java choice, then the default, then the first entry', () => {
    localStorage.clear();
    // Fixtures mirror the backend JavaInstallation JSON shape (bindings.go).
    const installations: JavaInstallation[] = [
      { id: 1, path: '/jdk/17/bin/java', friendly_name: 'Java 17', version: '17', is_default: false },
      { id: 2, path: '/jdk/21/bin/java', friendly_name: 'Java 21', version: '21', is_default: true },
    ];
    expect(pickJavaInstallation(installations, '1')?.id).toBe(1);
    expect(pickJavaInstallation(installations, '9')?.id).toBe(2);
    expect(pickJavaInstallation(installations)?.id).toBe(2);
    expect(pickJavaInstallation([{ ...installations[0], is_default: false }])?.id).toBe(1);
    expect(pickJavaInstallation([])).toBeNull();
    localStorage.clear();
  });
});

describe('loadLaunchContext', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetJavaInstallations).mockResolvedValue({
      success: true,
      error: '',
      data: [
        { id: 1, path: '/jdk/17/bin/java', friendly_name: 'Java 17', version: '17', is_default: false },
        { id: 2, path: '/jdk/21/bin/java', friendly_name: 'Java 21', version: '21', is_default: true },
      ],
    } as never);
    vi.mocked(GetLauncherConfig).mockResolvedValue({
      success: true,
      error: '',
      data: {
        max_memory: 8192, min_memory: 2048, java_args: '-XX:+UseG1GC',
        game_width: 1280, game_height: 720, game_dir: '/games/root-a',
      },
    } as never);
  });

  it('prefers the stored java choice over the default install', async () => {
    localStorage.setItem(JAVA_STORAGE_KEY, '1');
    const context = await loadLaunchContext();
    expect(context.javaPath).toBe('/jdk/17/bin/java');
    localStorage.clear();
  });

  it('falls back to the default java install', async () => {
    const context = await loadLaunchContext();
    expect(context.javaPath).toBe('/jdk/21/bin/java');
    localStorage.clear();
  });

  it('reads the persisted global settings', async () => {
    const { settings } = await loadLaunchContext();
    expect(settings).toEqual({
      maxMemory: 8192,
      minMemory: 2048,
      javaArgs: '-XX:+UseG1GC',
      gameWidth: 1280,
      gameHeight: 720,
    });
    localStorage.clear();
  });

  it('degrades to defaults when the settings binding fails so a row still launches', async () => {
    vi.mocked(GetLauncherConfig).mockImplementation(() => Promise.reject(new Error('binding unavailable')));
    vi.mocked(GetJavaInstallations).mockImplementation(() => Promise.reject(new Error('binding unavailable')));
    const context = await loadLaunchContext();
    expect(context).toEqual({ javaPath: '', settings: DEFAULT_LAUNCH_SETTINGS });
    localStorage.clear();
  });

  it('keys a Play-page selection by its game root', () => {
    const selected: InstalledVersion = { id: '1.20.4', type: 'release', installed: true, gameDir: '/games/root-a' };
    const diskRow: DiskVersion = { id: '1.20.4', type: 'release', has_json: true, has_jar: true, game_dir: '/games/root-a' };
    expect(versionKey(selected)).toBe(versionKey(diskRowFromVersion(diskRow)));
    expect(versionKey(selected)).not.toBe(versionKey({ id: '1.20.4', type: 'release', installed: true, gameDir: '/games/root-b' }));
  });
});
