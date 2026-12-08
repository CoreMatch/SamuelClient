// App-level wiring for the launch diagnostic (spec 0012 §8): the summary is kept
// in the app shell, is attributed to the launch request that produced it, and
// survives a sidebar switch because the view that renders it unmounts.

import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import App from './App';
import { GetInstalledVersions, GetLaunchDiagnostics, LaunchGame } from '../wailsjs/go/main/App';
import { restoreLastUsedAccount } from './accountStorage';
import type { DiskVersion } from './types';
import type { StoredAccount } from './accountStorage';

const ROOT_A = '/games/root-a';
const ROOT_B = '/games/root-b';

const signedAccount: StoredAccount = {
  id: 'acct-1',
  username: 'Player',
  uuid: '0b9f1c2e-0000-0000-0000-000000000000',
  authType: 'hrpauth',
  accessToken: 'token',
  clientToken: 'client',
};

vi.mock('@ha/ui', () => ({ Asset: () => null }));
vi.mock('./components/HomeView', () => ({ default: () => 'Home page' }));
vi.mock('./components/VersionManager', () => ({ default: () => 'Versions page' }));
vi.mock('./components/ProfileView', () => ({ default: () => 'Profile page' }));
vi.mock('./components/SettingsView', () => ({ default: () => 'Settings page' }));
vi.mock('./components/HandoffBanner', () => ({ default: () => null }));

vi.mock('./accountStorage', () => ({
  saveAccount: vi.fn(async (account: unknown) => ({ account, tokenStorageError: '' })),
  restoreLastUsedAccount: vi.fn(async () => ({ account: null, needsReLogin: false, keychainError: '' })),
  consumeOfflineRemovedNotice: vi.fn(() => null),
  clearStoredAccounts: vi.fn(async () => {}),
}));

vi.mock('../wailsjs/go/main/App', () => ({
  GetPendingHandoff: vi.fn(async () => ({ success: true, data: { status: 'none' } })),
  DismissHandoff: vi.fn(async () => ({ success: true })),
  GetLastLaunch: vi.fn(async () => ({ success: true, data: { version: '' } })),
  SaveLastLaunch: vi.fn(async () => ({ success: true })),
  GetInstalledVersions: vi.fn(async () => ({ success: true, data: { versions: [] } })),
  GetLastLaunchTimes: vi.fn(async () => ({ success: true, data: { times: {} } })),
  GetAccounts: vi.fn(async () => ({ success: true, data: { accounts: [] } })),
  GetLauncherConfig: vi.fn(async () => ({ success: true, data: {} })),
  GetJavaInstallations: vi.fn(async () => ({ success: true, data: { installations: [] } })),
  GetGameDirs: vi.fn(async () => ({ success: true, data: { dirs: [] } })),
  LaunchGame: vi.fn(async () => ({ success: true, data: { pid: 4242, launch_id: 'launch-aaaa' } })),
  OpenGameDir: vi.fn(async () => ({ success: true })),
  KeychainStatus: vi.fn(async () => ({ success: true, data: { available: true, backend: 'test' } })),
  GetAppInfo: vi.fn(async () => ({ success: true, data: { version: '0.0.0' } })),
  CheckForUpdates: vi.fn(async () => ({ success: false, error: 'offline' })),
  CancelInstall: vi.fn(async () => ({ success: true })),
  GetDownloadTasks: vi.fn(async () => ({ success: true, data: [] })),
  RetryDownload: vi.fn(async () => ({ success: true })),
  GetLaunchDiagnostics: vi.fn(async () => ({ success: true, data: [] })),
  // The copy flow itself belongs to LaunchDiagnosticsCard.test.tsx.
  CopyLaunchSummary: vi.fn(async () => ({ success: false, error: 'not used here' })),
  GetUpdateStatus: vi.fn(async () => ({
    success: true,
    data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
  })),
  InstallUpdate: vi.fn(async () => ({ success: true })),
}));

// The app shell subscribes once, so a test can push events the way Wails does.
const eventListeners = new Map<string, (payload: unknown) => void>();
vi.mock('../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((event: string, callback: (payload: unknown) => void) => {
    eventListeners.set(event, callback);
    return () => { eventListeners.delete(event); };
  }),
  EventsOff: vi.fn((event: string) => { eventListeners.delete(event); }),
  BrowserOpenURL: vi.fn(),
}));

function emit(payload: unknown) {
  const listener = eventListeners.get('launcher:diagnostics');
  if (!listener) throw new Error('the app shell did not subscribe to launcher:diagnostics');
  act(() => { listener(payload); });
}

// payload mirrors the launcher:diagnostics contract (services.LaunchDiagnostics).
function payload(overrides: Record<string, unknown> = {}) {
  return {
    launch_id: 'launch-aaaa',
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

function disk(id: string, gameDir: string): DiskVersion {
  return { id, type: 'release', has_json: true, has_jar: true, game_dir: gameDir } as DiskVersion;
}

beforeEach(() => {
  localStorage.clear();
  eventListeners.clear();
  vi.mocked(restoreLastUsedAccount).mockResolvedValue({
    account: signedAccount, needsReLogin: false, keychainError: '',
  });
  vi.mocked(GetInstalledVersions).mockResolvedValue({
    success: true, data: { versions: [disk('1.20.4', ROOT_A), disk('1.20.5', ROOT_B)] }, error: '',
  } as never);
  vi.mocked(LaunchGame).mockResolvedValue({
    success: true, data: { pid: 4242, launch_id: 'launch-aaaa' }, error: '',
  } as never);
  vi.mocked(GetLaunchDiagnostics).mockResolvedValue({ success: true, data: [], error: '' } as never);
});

describe('App-level launch diagnostics (F)', () => {
  it('keeps the last summary while the player switches views', async () => {
    render(<App />);
    await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_A})` });

    emit(payload({ exit_code: 3, exit: 'code 3' }));
    expect(await screen.findByText('Exit code 3')).toBeTruthy();
    expect(screen.getByText(/launch-aaaa/)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Play' }));
    expect(await screen.findByText('Home page')).toBeTruthy();
    expect(screen.queryByText('Exit code 3')).toBeNull();

    // Back on the library the same attempt is still on screen: the records live in
    // the app shell, not in the view that unmounted.
    fireEvent.click(screen.getByRole('button', { name: 'Instances' }));
    expect(await screen.findByText('Exit code 3')).toBeTruthy();
    expect(screen.getByText(/launch-aaaa/)).toBeTruthy();
  });

  it('attributes the card to the launch request the row produced', async () => {
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_A})` }));
    await waitFor(() => expect(LaunchGame).toHaveBeenCalledTimes(1));

    // A second attempt finishes afterwards and must not describe the first row.
    emit(payload({ instance: 'root-a', exit_code: 0 }));
    emit(payload({ launch_id: 'launch-bbbb', instance: 'root-b', version: '1.20.5', exit_code: 5, exit: 'code 5' }));

    expect(await screen.findByText(/launch-aaaa/)).toBeTruthy();
    expect(screen.getByText('Exit code 0')).toBeTruthy();
    expect(screen.getByText('root-a')).toBeTruthy();
    expect(screen.queryByText('Exit code 5')).toBeNull();
    expect(screen.queryByText('launch-bbbb')).toBeNull();
  });

  it('shows a start failure without an exit code', async () => {
    render(<App />);
    await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_A})` });

    emit(payload({
      stage: 'start_failed', exit_kind: 'none', exit_code: null, exit: 'not started',
      reason: 'java executable permission denied',
    }));

    expect(await screen.findByText('Process failed to start')).toBeTruthy();
    expect(screen.getByText('No exit code: the game process never started')).toBeTruthy();
    expect(screen.getByText(/java executable permission denied/)).toBeTruthy();
    expect(screen.queryByText(/Exit code/)).toBeNull();
  });

  it('re-reads the session diary on mount', async () => {
    vi.mocked(GetLaunchDiagnostics).mockResolvedValue({
      success: true,
      data: [payload({ launch_id: 'launch-cccc', stage: 'preparing', exit_kind: 'none', exit_code: null })],
      error: '',
    } as never);
    render(<App />);

    expect(await screen.findByText(/launch-cccc/)).toBeTruthy();
    expect(screen.getByText('Preparing')).toBeTruthy();
    expect(GetLaunchDiagnostics).toHaveBeenCalled();
  });
});
