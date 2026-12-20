import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import App from './App';
import { DismissHandoff, GetPendingHandoff, GetShellSnapshot, GetUpdateStatus } from '../wailsjs/go/main/App';
import type { ShellSnapshot } from './gameShell';
import type { HandoffPayload } from './types';

const eventListeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('@ha/ui', () => ({ Asset: () => null }));
vi.mock('./components/MinecraftWorkspace', () => ({ default: () => <div>Minecraft workspace</div> }));
vi.mock('./components/Warfare', () => ({ default: () => <div>RW workspace</div> }));
vi.mock('./components/ProfileView', () => ({ default: () => <div>Account page</div> }));
vi.mock('./components/SettingsView', () => ({ default: () => <div>Settings page</div> }));
vi.mock('./components/LoginView', () => ({ default: () => <div>Login page</div> }));
vi.mock('./accountStorage', () => ({
  getMigrationOutcome: () => ({ done: true, storageError: '' }),
}));

vi.mock('../wailsjs/go/main/App', () => ({
  GetPendingHandoff: vi.fn(async () => ({ success: true, data: { status: 'none' } })),
  DismissHandoff: vi.fn(async () => ({ success: true })),
  GetInstalledVersions: vi.fn(async () => ({ success: true, data: { versions: [] } })),
  LaunchGame: vi.fn(async () => ({ success: true })),
  CancelInstall: vi.fn(async () => ({ success: true })),
  GetDownloadTasks: vi.fn(async () => ({ success: true, data: [] })),
  RetryDownload: vi.fn(async () => ({ success: true })),
  GetLaunchDiagnostics: vi.fn(async () => ({ success: true, data: [] })),
  GetShellSnapshot: vi.fn(),
  SetActiveGame: vi.fn(async () => ({ success: true })),
  DesktopLogout: vi.fn(async () => undefined),
  MinecraftProfiles: vi.fn(async () => ({ profiles: [], selected: '', persisted: true })),
  GetUpdateStatus: vi.fn(async () => ({
    success: true,
    data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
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

const shell: ShellSnapshot = {
  active_game: 'minecraft',
  minecraft_provider: 'armorial',
  microsoft_available: true,
  account: { signed_in: false },
  games: [
    { id: 'minecraft', available: true, installed: true, running: false },
    { id: 'rw', available: true, installed: false, running: false },
  ],
};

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

describe('App entries', () => {
  beforeEach(() => {
    eventListeners.clear();
    localStorage.clear();
    vi.mocked(GetPendingHandoff).mockResolvedValue({ success: true, data: { status: 'none' } } as never);
    vi.mocked(GetShellSnapshot).mockResolvedValue({ success: true, data: shell } as never);
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
    } as never);
  });

  it('reaches Account and Settings from the shell and returns to the workspace', async () => {
    render(<App />);
    expect(await screen.findByText('Minecraft workspace')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /Settings/ }));
    expect(await screen.findByText('Settings page')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /Account/ }));
    expect(await screen.findByText('Account page')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /Minecraft/ }));
    expect(await screen.findByText('Minecraft workspace')).toBeTruthy();
  });

  it('surfaces an interop:handoff event as a banner with login and dismiss controls', async () => {
    render(<App />);
    await screen.findByText('Minecraft workspace');
    expect(screen.queryByText('Match found')).toBeNull();

    act(() => {
      eventListeners.get('interop:handoff')?.({ status: 'pending', handoff: handoffPayload() });
    });

    expect(await screen.findByText('Match found')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Log in' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
    await waitFor(() => expect(DismissHandoff).toHaveBeenCalled());
    expect(screen.queryByText('Match found')).toBeNull();
  });

  it('restores a pending handoff after a restart', async () => {
    vi.mocked(GetPendingHandoff).mockResolvedValue({
      success: true,
      data: { status: 'pending', handoff: handoffPayload() },
    } as never);
    render(<App />);
    expect(await screen.findByText('Match found')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Dismiss' })).toBeTruthy();
  });

  it('opens a non-blocking update dialog when launcher:update reports a new version', async () => {
    render(<App />);
    await screen.findByText('Minecraft workspace');
    expect(screen.queryByText('Update available')).toBeNull();

    act(() => {
      eventListeners.get('launcher:update')?.({
        state: 'available', version: 'v9.0.0', notes: 'Workspace fixes',
        mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '',
      });
    });

    expect(await screen.findByText('Update available')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Install now' })).toBeTruthy();
    expect(screen.getByText('Minecraft workspace')).toBeTruthy();
  });
});
