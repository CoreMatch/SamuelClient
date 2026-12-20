import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import App from './App';
import { GetShellSnapshot, GetUpdateStatus, SetActiveGame } from '../wailsjs/go/main/App';
import type { ShellSnapshot } from './gameShell';

const eventListeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('@ha/ui', () => ({ Asset: () => null }));
vi.mock('./components/MinecraftWorkspace', () => ({ default: () => <div>Minecraft workspace</div> }));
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

function shell(overrides: Partial<ShellSnapshot> = {}): ShellSnapshot {
  return {
    active_game: '',
    minecraft_provider: 'armorial',
    microsoft_available: true,
    account: { signed_in: false },
    games: [
      { id: 'minecraft', available: true, installed: true, running: false },
      { id: 'rw', available: true, installed: false, running: false },
    ],
    ...overrides,
  };
}

describe('App shell workspaces', () => {
  beforeEach(() => {
    eventListeners.clear();
    localStorage.clear();
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: {
        state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false,
        downloaded: 0, total: 0, error: '',
      },
    } as never);
    vi.mocked(GetShellSnapshot).mockResolvedValue({ success: true, data: shell() } as never);
  });

  it('opens the sole installed game on first use without persisting a preference', async () => {
    render(<App />);
    expect(await screen.findByText('Minecraft workspace')).toBeTruthy();
    expect(SetActiveGame).not.toHaveBeenCalled();
  });

  it('shows equal game choices when installation state gives no preference', async () => {
    vi.mocked(GetShellSnapshot).mockResolvedValue({
      success: true,
      data: shell({
        games: [
          { id: 'minecraft', available: true, installed: true, running: false },
          { id: 'rw', available: true, installed: true, running: false },
        ],
      }),
    } as never);
    render(<App />);
    expect(await screen.findByText('Choose a game')).toBeTruthy();
    expect(screen.getAllByRole('button', { name: /Minecraft/ }).length).toBeGreaterThanOrEqual(2);
    expect(screen.getAllByRole('button', { name: /Rusted Warfare/ })).toHaveLength(2);

    const rwButtons = screen.getAllByRole('button', { name: /Rusted Warfare/ });
    fireEvent.click(rwButtons[rwButtons.length - 1]);
    expect(await screen.findByText('RW workspace')).toBeTruthy();
    await waitFor(() => expect(SetActiveGame).toHaveBeenCalledWith('rw'));
  });

  it('restores the last deliberately visited workspace even when it needs recovery', async () => {
    vi.mocked(GetShellSnapshot).mockResolvedValue({
      success: true,
      data: shell({
        active_game: 'rw',
        games: [
          { id: 'minecraft', available: true, installed: true, running: false },
          { id: 'rw', available: true, installed: false, running: false },
        ],
      }),
    } as never);
    render(<App />);
    expect(await screen.findByText('RW workspace')).toBeTruthy();
  });

  it('keeps both games visible and keeps the download queue across switches', async () => {
    render(<App />);
    expect(await screen.findByText('Minecraft workspace')).toBeTruthy();
    expect(screen.getByRole('button', { name: /Minecraft/ })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Rusted Warfare/ })).toBeTruthy();

    act(() => {
      eventListeners.get('download:progress')?.({
        version_id: '1.21.4', stage: 'asset', name: 'Minecraft assets', downloaded: 25, total: 100,
      });
    });
    expect(screen.getByLabelText('1.21.4: In progress')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /Rusted Warfare/ }));
    expect(await screen.findByText('RW workspace')).toBeTruthy();
    expect(screen.getByLabelText('1.21.4: In progress')).toBeTruthy();
    expect(screen.getByRole('button', { name: /Minecraft/ })).toBeTruthy();
  });

  it('updates running state from host game:snapshot events', async () => {
    render(<App />);
    expect(await screen.findByText('Minecraft workspace')).toBeTruthy();
    act(() => {
      eventListeners.get('game:snapshot')?.(shell({
        games: [
          { id: 'minecraft', available: true, installed: true, running: true, version: '1.20.4' },
          { id: 'rw', available: true, installed: false, running: true },
        ],
      }));
    });
    expect(await screen.findAllByText('Running')).toHaveLength(2);
  });
});
