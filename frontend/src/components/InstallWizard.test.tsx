import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react';
import {
  GetVersions,
  GetFabricVersions,
  GetForgeVersions,
  CreateInstance,
  CancelInstall,
} from '../../wailsjs/go/main/App';
import InstallWizard from './InstallWizard';
import { EventsOn } from '../../wailsjs/runtime/runtime';

// All Wails bindings are test doubles; the wizard must never reach a real
// backend. The runtime event bus is stubbed out too.
vi.mock('../../wailsjs/go/main/App', () => ({
  GetVersions: vi.fn(),
  GetFabricVersions: vi.fn(),
  GetForgeVersions: vi.fn(),
  CreateInstance: vi.fn(),
  CancelInstall: vi.fn(),
}));
vi.mock('../../wailsjs/runtime/runtime', () => ({
  // Wails' EventsOn returns a per-callback unsubscribe function.
  EventsOn: vi.fn(() => vi.fn()),
  EventsOff: vi.fn(),
}));

const mockGetVersions = vi.mocked(GetVersions);
const mockGetFabricVersions = vi.mocked(GetFabricVersions);
const mockGetForgeVersions = vi.mocked(GetForgeVersions);
const mockCreateInstance = vi.mocked(CreateInstance);
const mockCancelInstall = vi.mocked(CancelInstall);
const mockEventsOn = vi.mocked(EventsOn);

function mockManifest() {
  mockGetVersions.mockResolvedValue({
    success: true,
    data: { versions: [
      { id: '26w01a', type: 'snapshot' },
      { id: '1.99', type: 'release' },
      { id: '1.98', type: 'release' },
    ] },
    error: '',
  });
}

async function selectVersionAndNext() {
  const row = await screen.findByText('1.99');
  fireEvent.click(row);
  fireEvent.click(screen.getByText('Next'));
}

// B1 step 3: name the instance and press Install.
async function nameAndInstall(name: string) {
  fireEvent.change(screen.getByRole('textbox', { name: 'Instance name' }), {
    target: { value: name },
  });
  fireEvent.click(screen.getByText('Install'));
}

// The task id the wizard passed to the current CreateInstance call; progress
// events are keyed by it, which is also what CancelInstall must target.
function currentTaskID(): string {
  const call = mockCreateInstance.mock.calls.slice(-1)[0];
  expect(call).toBeDefined();
  return String(call[0]);
}

// The download:progress subscriber the wizard registered.
function progressEmitter(): (event: Record<string, unknown>) => void {
  const emit = mockEventsOn.mock.calls.find(c => c[0] === 'download:progress')?.[1] as
    | ((event: Record<string, unknown>) => void)
    | undefined;
  expect(emit).toBeDefined();
  return emit!;
}

describe('InstallWizard', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    mockManifest();
    mockGetFabricVersions.mockResolvedValue({ success: true, data: [{ loader: { version: '0.15.0' } }], error: '' });
    mockGetForgeVersions.mockResolvedValue({ success: true, data: [{ version: '47.2.0' }], error: '' });
    mockCreateInstance.mockResolvedValue({ success: true, data: null, error: '' });
  });

  it('shows only release versions by default', async () => {
    render(<InstallWizard onInstalled={vi.fn()} />);

    expect(await screen.findByText('1.99')).toBeTruthy();
    expect(screen.getByText('1.98')).toBeTruthy();
    expect(screen.queryByText('26w01a')).toBeNull();
  });

  // B1: every loader goes through the single CreateInstance binding, so the
  // default download target is never addressed from the wizard at all.
  it('creates a vanilla instance through CreateInstance and reports its own root', async () => {
    const onInstalled = vi.fn();
    mockCreateInstance.mockResolvedValue({
      success: true,
      data: {
        name: 'Main world', version_id: '1.99', game_dir: '/data/instances/instance-1-99-main-world-abc1234567',
      },
      error: '',
    });
    render(<InstallWizard onInstalled={onInstalled} />);

    await selectVersionAndNext();
    expect(screen.getByText('Vanilla')).toBeTruthy();
    fireEvent.click(screen.getAllByText('Next')[0]);

    expect(screen.getByText('Minecraft 1.99 (vanilla).')).toBeTruthy();
    await nameAndInstall('  Main world  ');

    await waitFor(() => expect(mockCreateInstance).toHaveBeenCalledTimes(1));
    expect(currentTaskID()).toMatch(/^instance-/);
    expect(mockCreateInstance.mock.calls[0].slice(1)).toEqual(
      ['Main world', '1.99', 'vanilla', ''],
    );
    await waitFor(() => expect(screen.getByText('Created instance Main world.')).toBeTruthy());
    expect(screen.getByText('/data/instances/instance-1-99-main-world-abc1234567')).toBeTruthy();
    expect(onInstalled).toHaveBeenCalled();
  });

  it('creates a fabric instance with its loader version', async () => {
    mockCreateInstance.mockResolvedValue({
      success: true,
      data: {
        name: 'Fabric profile', version_id: 'fabric-loader-0.15.0-1.99',
        game_dir: '/data/instances/instance-1-99-fabric-1234567890',
      },
      error: '',
    });
    render(<InstallWizard onInstalled={vi.fn()} />);
    await selectVersionAndNext();

    // Loader versions were fetched for the selected Minecraft version.
    await waitFor(() => expect(mockGetFabricVersions).toHaveBeenCalledWith('1.99'));
    fireEvent.click(screen.getByText('Fabric'));
    fireEvent.click(screen.getAllByText('Next')[0]);

    expect(screen.getByText(/Minecraft 1\.99 with Fabric 0\.15\.0/)).toBeTruthy();
    await nameAndInstall('Fabric profile');

    await waitFor(() => expect(mockCreateInstance).toHaveBeenCalledTimes(1));
    expect(mockCreateInstance.mock.calls[0].slice(1)).toEqual(
      ['Fabric profile', '1.99', 'fabric', '0.15.0'],
    );
    await waitFor(() =>
      expect(screen.getByText('Created instance Fabric profile.')).toBeTruthy(),
    );
  });

  it('creates a forge instance with its loader version', async () => {
    mockCreateInstance.mockResolvedValue({
      success: true,
      data: { name: 'Forge profile', version_id: '1.99-forge-47.2.0' },
      error: '',
    });
    render(<InstallWizard onInstalled={vi.fn()} />);
    await selectVersionAndNext();
    // Wait for the forge build list so selecting the card preselects a version.
    await waitFor(() => expect(mockGetForgeVersions).toHaveBeenCalledWith('1.99'));
    fireEvent.click(screen.getByText('Forge'));
    fireEvent.click(screen.getAllByText('Next')[0]);

    await nameAndInstall('Forge profile');

    await waitFor(() => expect(mockCreateInstance).toHaveBeenCalledTimes(1));
    expect(mockCreateInstance.mock.calls[0].slice(1)).toEqual(
      ['Forge profile', '1.99', 'forge', '47.2.0'],
    );
  });

  // B1: the instance name is what the derived folder is built from, so an empty
  // name must never reach the backend.
  it('requires an instance name before creating anything', async () => {
    render(<InstallWizard onInstalled={vi.fn()} />);
    await selectVersionAndNext();
    fireEvent.click(screen.getAllByText('Next')[0]);

    fireEvent.click(screen.getByText('Install'));
    await waitFor(() =>
      expect(screen.getByText('Enter an instance name before installing.')).toBeTruthy(),
    );
    expect(mockCreateInstance).not.toHaveBeenCalled();

    // A whitespace-only name is equally unusable. Validation stays next to the
    // field, so the install button is still the one being pressed.
    fireEvent.change(screen.getByRole('textbox', { name: 'Instance name' }), {
      target: { value: '   ' },
    });
    fireEvent.click(screen.getByText('Install'));
    await waitFor(() => expect(mockCreateInstance).not.toHaveBeenCalled());
  });

  it('shows a readable failure with retry when the create fails', async () => {
    mockCreateInstance.mockResolvedValue({ success: false, data: null, error: 'mirror down' });
    render(<InstallWizard onInstalled={vi.fn()} />);
    await selectVersionAndNext();
    fireEvent.click(screen.getAllByText('Next')[0]);
    await nameAndInstall('Retryable');

    await waitFor(() => expect(screen.getByText(/Installation failed: mirror down/)).toBeTruthy());
    fireEvent.click(screen.getByText('Retry'));
    await waitFor(() => expect(mockCreateInstance).toHaveBeenCalledTimes(2));
    // Retrying keeps the name the user already typed.
    expect(mockCreateInstance.mock.calls[1].slice(1)).toEqual(['Retryable', '1.99', 'vanilla', '']);
  });

  it('cancels an in-flight instance and finalizes cleanly', async () => {
    // Hold the create open so the wizard stays in the installing phase.
    let resolveCreate!: (v: unknown) => void;
    const pending = new Promise(resolve => {
      resolveCreate = resolve;
    });
    mockCreateInstance.mockReturnValue(pending as ReturnType<typeof CreateInstance>);
    mockCancelInstall.mockResolvedValue({ success: true, data: { cancelled: true }, error: '' });

    render(<InstallWizard onInstalled={vi.fn()} />);
    await selectVersionAndNext();
    fireEvent.click(screen.getAllByText('Next')[0]);
    await nameAndInstall('Cancel me');

    // Installing: a cancel control is offered.
    fireEvent.click(await screen.findByText('Cancel'));
    await waitFor(() => expect(mockCancelInstall).toHaveBeenCalledWith(currentTaskID()));

    // The backend settles the cancelled run with a failure; the wizard must
    // finalize to the cancelled state rather than a scary error.
    resolveCreate({ success: false, data: null, error: 'install cancelled' });
    await waitFor(() => expect(screen.getByText(/Installation cancelled/)).toBeTruthy());
    expect(screen.queryByText(/Installation failed/)).toBeNull();
  });

  it('advances cumulative progress and finalizes instead of pinning at 100%', async () => {
    // Hold the create open so progress events can be streamed mid-install.
    let resolveCreate!: (v: unknown) => void;
    const pending = new Promise(resolve => {
      resolveCreate = resolve;
    });
    mockCreateInstance.mockReturnValue(pending as ReturnType<typeof CreateInstance>);

    render(<InstallWizard onInstalled={vi.fn()} />);
    await selectVersionAndNext();
    fireEvent.click(screen.getAllByText('Next')[0]);
    await nameAndInstall('Progress me');
    const taskID = currentTaskID();
    await waitFor(() => expect(screen.getByText('Cancel')).toBeTruthy());

    // Drive the shared download:progress subscription with the cumulative byte
    // counts the backend emits for this run's task id.
    const emit = progressEmitter();
    act(() => emit({ version_id: taskID, stage: 'library', downloaded: 30, total: 100 }));
    expect(screen.getByText('30%')).toBeTruthy();
    act(() => emit({ version_id: taskID, stage: 'copy', downloaded: 75, total: 100 }));
    expect(screen.getByText('75%')).toBeTruthy();
    expect(screen.getByText('Instance content')).toBeTruthy();
    // Events for another run must not leak into this one.
    act(() => emit({ version_id: 'instance-other', stage: 'library', downloaded: 1, total: 100 }));
    expect(screen.getByText('75%')).toBeTruthy();

    // Success resolves the binding promise; the progress row unmounts entirely
    // rather than freezing at a residual percentage.
    resolveCreate({ success: true, data: { name: 'Progress me', version_id: '1.99' }, error: '' });
    await waitFor(() => expect(screen.getByText('Created instance Progress me.')).toBeTruthy());
    expect(screen.queryByText('75%')).toBeNull();
    expect(screen.queryByText('100%')).toBeNull();
  });

  it('shows the unified error state when the manifest fails', async () => {
    mockGetVersions.mockResolvedValue({ success: false, data: null, error: 'down' });
    render(<InstallWizard onInstalled={vi.fn()} />);
    await waitFor(() =>
      expect(screen.getByText("Couldn't load the version list.")).toBeTruthy(),
    );
    // The async act lets the retried fetch settle inside act (no console
    // noise after the test body ends).
    await act(async () => {
      fireEvent.click(screen.getByText('Retry'));
    });
    expect(mockGetVersions).toHaveBeenCalledTimes(2);
  });
});
