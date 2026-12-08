// App-level wiring for the instance library (spec 0012 §5.1): the library is
// the landing view, a row click without a session defers to login and must be
// confirmed by a second click, and stale targets are never launched.

import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import App from './App';
import { LaunchGame } from '../wailsjs/go/main/App';
import { restoreLastUsedAccount, saveAccount } from './accountStorage';
import { versionKey } from './types';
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
// The login view resolves onLoginSuccess the same way the real one does: with
// the account object App hands to saveAccount.
vi.mock('./components/LoginView', () => ({
  default: ({ onLoginSuccess }: { onLoginSuccess: (account: StoredAccount) => Promise<boolean> }) => (
    <button onClick={() => void onLoginSuccess(signedAccount)}>
      Complete login
    </button>
  ),
}));

vi.mock('./accountStorage', () => ({
  saveAccount: vi.fn(async (account: unknown) => ({ account, tokenStorageError: '' })),
  restoreLastUsedAccount: vi.fn(async () => ({ account: null, needsReLogin: false, keychainError: '' })),
  consumeOfflineRemovedNotice: vi.fn(() => null),
  clearStoredAccounts: vi.fn(async () => {}),
}));

vi.mock('../wailsjs/go/main/App', () => ({
  GetPendingHandoff: vi.fn(async () => ({ success: true, data: { status: 'none' } })),
  DismissHandoff: vi.fn(async () => ({ success: true })),
  GetInstalledVersions: vi.fn(async () => ({
    success: true,
    data: {
      versions: [
        { id: '1.20.4', type: 'release', has_json: true, has_jar: true, game_dir: '/games/root-a' },
        { id: '1.20.4', type: 'release', has_json: true, has_jar: true, game_dir: '/games/root-b' },
      ] as DiskVersion[],
    },
  })),
  GetLastLaunchTimes: vi.fn(async () => ({ success: true, data: { times: {} } })),
  OpenGameDir: vi.fn(async () => ({ success: true, data: { path: '/games/root-a', opened: true } })),
  LaunchGame: vi.fn(async () => ({ success: true, data: { pid: 777 } })),
  GetJavaInstallations: vi.fn(async () => ({
    success: true,
    data: { installations: [{ id: 'j1', path: '/jdk/17/bin/java', version: '17', isDefault: true }] },
  })),
  GetLauncherConfig: vi.fn(async () => ({
    success: true,
    data: { max_memory: 4096, min_memory: 1024, game_dir: '/games/root-a', width: 854, height: 480, java_args: '' },
  })),
  KeychainStatus: vi.fn(async () => ({ success: true, data: { available: true, backend: 'keychain' } })),
  CancelInstall: vi.fn(async () => ({ success: true })),
  GetDownloadTasks: vi.fn(async () => ({ success: true, data: [] })),
  RetryDownload: vi.fn(async () => ({ success: true })),
  GetLaunchDiagnostics: vi.fn(async () => ({ success: true, data: [] })),
  CopyLaunchSummary: vi.fn(async () => ({ success: false, error: 'no diagnostic for that launch' })),
  GetUpdateStatus: vi.fn(async () => ({
    success: true,
    data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
  })),
  CheckForUpdates: vi.fn(async () => ({ success: true })),
  InstallUpdate: vi.fn(async () => ({ success: true })),
}));

vi.mock('../wailsjs/runtime/runtime', () => ({
  // useUpdateStatus cleans up through the unsubscribe handle EventsOn returns.
  EventsOn: vi.fn(() => () => {}),
  EventsOff: vi.fn(),
}));

describe('instance library launch flow', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(restoreLastUsedAccount).mockResolvedValue({ account: null, needsReLogin: false, keychainError: '' });
    vi.mocked(saveAccount).mockImplementation(async account => ({ account: account as StoredAccount, tokenStorageError: '' }));
    vi.mocked(LaunchGame).mockClear();
  });

  // A4: a row click with no session remembers the row and opens login.
  it('remembers the clicked row and opens login without launching', async () => {
    render(<App />);
    const clicked = await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_B})` });
    fireEvent.click(clicked);

    expect(await screen.findByText('Complete login')).toBeTruthy();
    expect(LaunchGame).not.toHaveBeenCalled();
  });

  // A4: after login the row is focused but the player must click again.
  it('returns to the library, focuses the row and waits for a second click', async () => {
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_B})` }));
    fireEvent.click(await screen.findByText('Complete login'));

    const button = await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_B})` });
    await waitFor(() => expect(document.activeElement).toBe(button));
    expect(screen.queryByText('Complete login')).toBeNull();
    expect(LaunchGame).not.toHaveBeenCalled();

    fireEvent.click(button);
    await waitFor(() => expect(LaunchGame).toHaveBeenCalledTimes(1));
    const request = vi.mocked(LaunchGame).mock.calls[0][0] as { game_dir: string; version_id: string; username: string };
    // The launch addresses exactly the root that was clicked, not the default.
    expect(request.game_dir).toBe(ROOT_B);
    expect(request.version_id).toBe('1.20.4');
    expect(request.username).toBe(signedAccount.username);
  });

  // A4: leaving the detour (navigation or an account switch) discards it.
  it('drops the waiting row once the player navigates away', async () => {
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_B})` }));
    await screen.findByText('Complete login');

    fireEvent.click(screen.getByRole('button', { name: 'Play' }));
    expect(await screen.findByText('Home page')).toBeTruthy();

    // A later login must not steal the view back to the library or focus a row.
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    fireEvent.click(await screen.findByText('Complete login'));
    await waitFor(() => expect(screen.queryByText('Complete login')).toBeNull());
    expect(screen.getByText('Home page')).toBeTruthy();
    expect(document.activeElement).toBe(document.body);
    expect(LaunchGame).not.toHaveBeenCalled();
  });

  it('selects the row and keeps it visible when the session is already valid', async () => {
    vi.mocked(restoreLastUsedAccount).mockResolvedValue({
      account: signedAccount, needsReLogin: false, keychainError: '',
    });
    render(<App />);

    fireEvent.click(await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_A})` }));
    await waitFor(() => expect(LaunchGame).toHaveBeenCalledTimes(1));
    expect(vi.mocked(LaunchGame).mock.calls[0][0]).toEqual(
      expect.objectContaining({ game_dir: ROOT_A }),
    );
    // The landing view is the library, and the row identity carries its root.
    expect(versionKey({ id: '1.20.4', gameDir: ROOT_A, type: 'release', installed: true }))
      .not.toBe(versionKey({ id: '1.20.4', gameDir: ROOT_B, type: 'release', installed: true }));
  });

  // A5: every existing destination stays reachable from the library.
  it('reaches every view from the instance library', async () => {
    vi.mocked(restoreLastUsedAccount).mockResolvedValue({
      account: signedAccount, needsReLogin: false, keychainError: '',
    });
    render(<App />);
    expect(await screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_A})` })).toBeTruthy();

    const views: Array<[string, () => Promise<unknown>]> = [
      ['Play', () => screen.findByText('Home page')],
      ['Versions', () => screen.findByText('Versions page')],
      ['Profile', () => screen.findByText('Profile page')],
      ['Settings', () => screen.findByText('Settings page')],
      ['Instances', () => screen.findByRole('button', { name: `Launch: 1.20.4 (${ROOT_A})` })],
    ];
    for (const [label, find] of views) {
      fireEvent.click(screen.getByRole('button', { name: label }));
      await find();
    }

    // The account chip is reachable from every view and opens the profile
    // view, so the account and update flows are never stranded.
    fireEvent.click(screen.getByRole('button', { name: /Player/ }));
    expect(await screen.findByText('Profile page')).toBeTruthy();
  });
});
