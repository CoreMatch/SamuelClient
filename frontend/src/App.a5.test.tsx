import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import App from './App';
import { DismissHandoff, GetPendingHandoff, GetUpdateStatus } from '../wailsjs/go/main/App';
import type { HandoffPayload } from './types';

// eventListeners lets the tests fire the same Wails events the backend emits
// (interop:handoff, launcher:update), so the deep A5 entries are exercised
// through the real App shell instead of stubs.
const eventListeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('@ha/ui', () => ({
  Asset: () => null,
}));

// Deep views are covered by their own suites; here only the library → view
// wiring and the App-level banner/dialog entries stay under test.
vi.mock('./components/HomeView', () => ({ default: () => 'Home page' }));
vi.mock('./components/VersionManager', () => ({ default: () => 'Versions page' }));
vi.mock('./components/ProfileView', () => ({ default: () => 'Profile page' }));
vi.mock('./components/SettingsView', () => ({ default: () => 'Settings page' }));
vi.mock('./components/LoginView', () => ({ default: () => 'Login page' }));
vi.mock('./components/GameView', () => ({ default: () => 'Game page' }));
// The library stub exposes the two empty-state entries (spec 0012 §5.1) so
// the test clicks the real wiring. HandoffBanner and UpdateDialog stay real:
// they ARE the A5 entries under test.
vi.mock('./components/InstanceLibrary', () => ({
  default: ({ onCreateInstance, onAddGameFolder }: {
    onCreateInstance: () => void;
    onAddGameFolder: () => void;
  }) => (
    <div>
      Instance library
      <button onClick={onCreateInstance}>Create instance</button>
      <button onClick={onAddGameFolder}>Add game folder</button>
    </div>
  ),
}));

vi.mock('./accountStorage', () => ({
  saveAccount: vi.fn(),
  restoreLastUsedAccount: vi.fn(async () => ({
    account: null,
    needsReLogin: false,
    keychainError: '',
  })),
  consumeOfflineRemovedNotice: vi.fn(() => null),
}));

vi.mock('../wailsjs/go/main/App', () => ({
  GetPendingHandoff: vi.fn(async () => ({ success: true, data: { status: 'none' } })),
  DismissHandoff: vi.fn(async () => ({ success: true })),
  GetInstalledVersions: vi.fn(async () => ({ success: true, data: { versions: [] } })),
  LaunchGame: vi.fn(async () => ({ success: true })),
  KeychainStatus: vi.fn(async () => ({
    success: true,
    data: { available: true, backend: 'keychain' },
  })),
  CancelInstall: vi.fn(async () => ({ success: true })),
  GetDownloadTasks: vi.fn(async () => ({ success: true, data: [] })),
  RetryDownload: vi.fn(async () => ({ success: true })),
  GetLaunchDiagnostics: vi.fn(async () => ({ success: true, data: [] })),
  CopyLaunchSummary: vi.fn(async () => ({ success: false, error: 'no diagnostic for that launch' })),
  GetUpdateStatus: vi.fn(async () => ({
    success: true,
    data: {
      state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false,
      downloaded: 0, total: 0, error: '',
    },
  })),
  CheckForUpdates: vi.fn(async () => ({ success: true })),
  InstallUpdate: vi.fn(async () => ({ success: true })),
}));

vi.mock('../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((name: string, callback: (payload: unknown) => void) => {
    eventListeners.set(name, callback);
    return () => eventListeners.delete(name);
  }),
  EventsOff: vi.fn((name: string) => eventListeners.delete(name)),
}));

// pendingHandoff is an INTEROP-SPEC v1 result: version 1 never auto-joins, so
// the banner's controls stay the only way through.
function handoffPayload(): HandoffPayload {
  return {
    version: 1,
    handoff_id: 'handoff-a5',
    expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
    match: {
      match_id: 'match-a5',
      mode: 'bedwars',
      join_target: { host: 'mc.example', port: 25565 },
    },
  };
}

describe('App A5 entries (spec 0012 §5.5)', () => {
  beforeEach(() => {
    eventListeners.clear();
    localStorage.clear();
    vi.mocked(GetPendingHandoff).mockResolvedValue({ success: true, data: { status: 'none' } });
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: {
        state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false,
        downloaded: 0, total: 0, error: '',
      },
    });
  });

  it('reaches Versions and Settings from the instance library entries', async () => {
    render(<App />);
    expect(await screen.findByText('Instance library')).toBeTruthy();

    // The create-instance entry lands on the Versions page, where the
    // modpack import tab and the loader settings live.
    fireEvent.click(screen.getByRole('button', { name: 'Create instance' }));
    expect(screen.getByText('Versions page')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Instances' }));
    await screen.findByText('Instance library');
    // The add-folder entry lands on Settings, where mod management lives.
    fireEvent.click(screen.getByRole('button', { name: 'Add game folder' }));
    expect(screen.getByText('Settings page')).toBeTruthy();
  });

  it('surfaces an interop:handoff event as a banner with login and dismiss controls', async () => {
    render(<App />);
    await screen.findByText('Instance library');
    expect(screen.queryByText('Match found')).toBeNull();

    act(() => {
      eventListeners.get('interop:handoff')?.({ status: 'pending', handoff: handoffPayload() });
    });

    expect(await screen.findByText('Match found')).toBeTruthy();
    // Signed out: the join CTA degrades to login instead of dropping the match.
    expect(screen.getByRole('button', { name: 'Log in' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
    await waitFor(() => expect(DismissHandoff).toHaveBeenCalled());
    expect(screen.queryByText('Match found')).toBeNull();
  });

  it('restores a pending handoff after a restart', async () => {
    vi.mocked(GetPendingHandoff).mockResolvedValue({
      success: true,
      data: { status: 'pending', handoff: handoffPayload() },
    });
    render(<App />);
    expect(await screen.findByText('Match found')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Dismiss' })).toBeTruthy();
  });

  it('opens a non-blocking update dialog when launcher:update reports a new version', async () => {
    render(<App />);
    await screen.findByText('Instance library');
    expect(screen.queryByText('Update available')).toBeNull();

    act(() => {
      eventListeners.get('launcher:update')?.({
        state: 'available', version: 'v9.0.0', notes: 'Instance library fixes',
        mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '',
      });
    });

    expect(await screen.findByText('Update available')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Install now' })).toBeTruthy();
    // Non-mandatory updates never hide the library behind the dialog.
    expect(screen.getByText('Instance library')).toBeTruthy();
  });
});
