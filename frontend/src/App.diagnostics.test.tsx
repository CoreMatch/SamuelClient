import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import App from './App';
import { GetLaunchDiagnostics, GetShellSnapshot, GetUpdateStatus } from '../wailsjs/go/main/App';
import type { ShellSnapshot } from './gameShell';

const eventListeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('@ha/ui', () => ({ Asset: () => null }));
vi.mock('./components/MinecraftWorkspace', () => ({
  default: ({ diagnostic }: { diagnostic: { exit_code?: number | null; stage?: string } | null }) => (
    <div>
      Minecraft workspace
      {diagnostic && <div>{`diag:${diagnostic.stage}:${diagnostic.exit_code}`}</div>}
    </div>
  ),
}));
vi.mock('./components/Warfare', () => ({ default: () => <div>RW workspace</div> }));
vi.mock('./components/ProfileView', () => ({ default: () => <div>Account page</div> }));
vi.mock('./components/SettingsView', () => ({ default: () => <div>Settings page</div> }));
vi.mock('./components/LoginView', () => ({ default: () => <div>Login page</div> }));
vi.mock('./components/HandoffBanner', () => ({ default: () => null }));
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
  account: { signed_in: true, subject: 'subject' },
  games: [
    { id: 'minecraft', available: true, installed: true, running: false },
    { id: 'rw', available: true, installed: false, running: false },
  ],
};

function payload(overrides: Record<string, unknown> = {}) {
  return {
    launch_id: 'launch-aaaa', stage: 'exited', os: 'linux', arch: 'amd64', version: '1.20.4',
    loader: '', instance: 'root-a', exit_kind: 'code', exit_code: 0, exit: 'code 0',
    reason: '', at: '2026-12-09T10:00:00Z', ...overrides,
  };
}

describe('App-level launch diagnostics', () => {
  beforeEach(() => {
    eventListeners.clear();
    vi.mocked(GetShellSnapshot).mockResolvedValue({ success: true, data: shell } as never);
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
    } as never);
    vi.mocked(GetLaunchDiagnostics).mockResolvedValue({ success: true, data: [] } as never);
  });

  it('keeps the last summary while switching workspaces and pages', async () => {
    render(<App />);
    await screen.findByText('Minecraft workspace');

    act(() => { eventListeners.get('launcher:diagnostics')?.(payload({ exit_code: 3 })); });
    expect(await screen.findByText('diag:exited:3')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /Rusted Warfare/ }));
    expect(await screen.findByText('RW workspace')).toBeTruthy();
    expect(screen.queryByText('diag:exited:3')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: /Minecraft/ }));
    expect(await screen.findByText('diag:exited:3')).toBeTruthy();
  });

  it('re-reads the session diary on mount', async () => {
    vi.mocked(GetLaunchDiagnostics).mockResolvedValue({
      success: true,
      data: [payload({ stage: 'preparing', exit_kind: 'none', exit_code: null })],
    } as never);
    render(<App />);
    expect(await screen.findByText('diag:preparing:null')).toBeTruthy();
    expect(GetLaunchDiagnostics).toHaveBeenCalled();
  });
});
