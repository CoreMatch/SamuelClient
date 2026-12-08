import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ComponentProps } from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import InstanceLibrary from './InstanceLibrary';
import {
  CancelInstall,
  CopyInstance,
  GetInstalledVersions,
  GetLastLaunchTimes,
  OpenGameDir,
} from '../../wailsjs/go/main/App';
import { versionKey } from '../types';
import type { DiskVersion, InstalledVersion } from '../types';

vi.mock('../../wailsjs/go/main/App', () => ({
  GetInstalledVersions: vi.fn(),
  GetLastLaunchTimes: vi.fn(async () => ({ success: true, data: { times: {} } })),
  OpenGameDir: vi.fn(),
  // The copy flow (spec 0012 §6.2) is driven entirely by these two bindings.
  CopyInstance: vi.fn(),
  CancelInstall: vi.fn(),
}));
// The copy dialog subscribes to download:progress, so the event bus is stubbed.
vi.mock('../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn(() => vi.fn()),
  EventsOff: vi.fn(),
}));

const ROOT_A = '/games/root-a';
const ROOT_B = '/games/root-b';

function disk(id: string, gameDir: string, extra: Partial<DiskVersion> = {}): DiskVersion {
  return { id, type: 'release', has_json: true, has_jar: true, game_dir: gameDir, ...extra };
}

function launchLabel(name: string, dir: string): string {
  return `Launch: ${name} (${dir})`;
}

function renderLibrary(overrides: Partial<ComponentProps<typeof InstanceLibrary>> = {}) {
  const props = {
    selectedVersion: null,
    onLaunchRow: vi.fn(async () => false),
    onSelectVersion: vi.fn(),
    launchingKey: null,
    focusKey: '',
    onFocusHandled: vi.fn(),
    onCreateInstance: vi.fn(),
    onAddGameFolder: vi.fn(),
    ...overrides,
  };
  render(<InstanceLibrary {...props} />);
  return props;
}

async function readyRows(...versions: DiskVersion[]) {
  vi.mocked(GetInstalledVersions).mockResolvedValue({ success: true, data: { versions }, error: '' });
}

describe('InstanceLibrary rows (A1)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
    vi.mocked(OpenGameDir).mockResolvedValue({ success: true, data: { path: ROOT_A, opened: true }, error: '' });
  });

  it('shows one row per game root and launches the clicked root', async () => {
    await readyRows(disk('1.20.4', ROOT_A), disk('1.20.4', ROOT_B));
    const props = renderLibrary();

    const clicked = await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_B) });
    expect(screen.getByRole('button', { name: launchLabel('1.20.4', ROOT_A) })).toBeTruthy();

    fireEvent.click(clicked);
    await waitFor(() => expect(props.onLaunchRow).toHaveBeenCalledTimes(1));
    const target = vi.mocked(props.onLaunchRow).mock.calls[0][0];
    // The row object itself carries the root: no state is re-read after setState.
    expect(target.gameDir).toBe(ROOT_B);
    expect(target.key).toBe(versionKey({ id: '1.20.4', gameDir: ROOT_B, type: 'release', installed: true }));
    expect(props.onSelectVersion).toHaveBeenCalledWith(target);
  });

  it('selects the row before launching it so other views stay in sync', async () => {
    await readyRows(disk('1.20.5', ROOT_A));
    const props = renderLibrary();
    fireEvent.click(await screen.findByRole('button', { name: launchLabel('1.20.5', ROOT_A) }));
    await waitFor(() => expect(props.onSelectVersion).toHaveBeenCalled());
    expect(props.onLaunchRow).toHaveBeenCalled();
  });
});

describe('InstanceLibrary badges and repair state (A2)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
  });

  it('labels rows that share a folder and marks a lone root as isolated', async () => {
    await readyRows(disk('1.20.4', ROOT_A), disk('1.20.5', ROOT_A), disk('1.19.4', ROOT_B));
    renderLibrary();
    await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_A) });

    expect(screen.getAllByText('Shared folder')).toHaveLength(2);
    expect(screen.getByText('Isolated instance')).toBeTruthy();
  });

  it('shows the custom name and the folder path for a row', async () => {
    localStorage.setItem('version_nicknames', JSON.stringify({ [versionKey({ id: '1.20.4', gameDir: ROOT_A, type: 'release', installed: true })]: 'Speedrun' }));
    await readyRows(disk('1.20.4', ROOT_A, { modpack_name: 'Sky' }));
    renderLibrary();

    expect(await screen.findByText('Speedrun')).toBeTruthy();
    expect(screen.getByText(ROOT_A)).toBeTruthy();
    expect(screen.getByText('Managed pack')).toBeTruthy();
    expect(screen.getByText('Vanilla')).toBeTruthy();
  });

  it('keeps a nickname saved under the legacy key readable', async () => {
    localStorage.setItem('version_nicknames', JSON.stringify({ [JSON.stringify(['1.20.4', ''])]: 'Old name' }));
    await readyRows(disk('1.20.4', ROOT_A));
    renderLibrary();
    expect(await screen.findByText('Old name')).toBeTruthy();
  });

  it('marks an incomplete row as needing repair with a reason and a disabled button', async () => {
    await readyRows(
      disk('1.20.4', ROOT_A, { has_jar: false }),
      disk('1.19.4', ROOT_B, { has_json: false, has_jar: false }),
    );
    const props = renderLibrary();
    await screen.findByRole('button', { name: launchLabel('1.19.4', ROOT_B) });

    expect(screen.getAllByText('Needs repair')).toHaveLength(2);
    expect(screen.getByText('The game jar is missing, so it cannot launch.')).toBeTruthy();
    expect(screen.getByText('The version configuration (json) is missing, so it cannot launch.')).toBeTruthy();

    const repairs = screen.getAllByRole('button', { name: 'Repair' });
    expect(repairs).toHaveLength(2);
    expect(repairs.every(button => (button as HTMLButtonElement).disabled)).toBe(true);

    // Incomplete rows cannot be launched from the library.
    fireEvent.click(screen.getByRole('button', { name: launchLabel('1.20.4', ROOT_A) }));
    expect(props.onLaunchRow).not.toHaveBeenCalled();
  });
});

describe('InstanceLibrary ordering (A3)', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  function rowOrder(): string[] {
    return screen.getAllByRole('button', { name: /^Launch: / }).map(b => b.getAttribute('aria-label') ?? '');
  }

  it('does not promote a row whose launch failed', async () => {
    await readyRows(disk('1.20.4', ROOT_A), disk('1.20.5', ROOT_B));
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
    const props = renderLibrary({ onLaunchRow: vi.fn(async () => false) });

    await screen.findByRole('button', { name: launchLabel('1.20.5', ROOT_B) });
    const before = rowOrder();
    const timeReads = vi.mocked(GetLastLaunchTimes).mock.calls.length;
    fireEvent.click(screen.getByRole('button', { name: launchLabel('1.20.5', ROOT_B) }));
    await waitFor(() => expect(props.onLaunchRow).toHaveBeenCalled());
    // A failed launch refreshes nothing and reorders nothing (spec 0012 §5.2).
    expect(vi.mocked(GetLastLaunchTimes).mock.calls.length).toBe(timeReads);
    expect(rowOrder()).toEqual(before);
  });

  it('promotes the row after a successful launch and keeps it after a reload', async () => {
    const launchedRow: InstalledVersion = { id: '1.20.5', type: 'release', installed: true, gameDir: ROOT_B };
    const times: Record<string, number> = { [versionKey(launchedRow)]: 1_700_000_000_000 };
    await readyRows(disk('1.20.4', ROOT_A), disk('1.20.5', ROOT_B));
    vi.mocked(GetLastLaunchTimes)
      .mockResolvedValueOnce({ success: true, data: { times: {} }, error: '' })
      .mockResolvedValue({ success: true, data: { times }, error: '' });

    renderLibrary({ onLaunchRow: vi.fn(async () => true) });
    await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_A) });
    expect(rowOrder()[0]).toBe(launchLabel('1.20.4', ROOT_A));

    const readsBefore = vi.mocked(GetLastLaunchTimes).mock.calls.length;
    fireEvent.click(screen.getByRole('button', { name: launchLabel('1.20.5', ROOT_B) }));
    await waitFor(() => expect(rowOrder()[0]).toBe(launchLabel('1.20.5', ROOT_B)));
    // The promotion came from the persisted row, so a reload keeps it.
    expect(vi.mocked(GetLastLaunchTimes).mock.calls.length).toBeGreaterThan(readsBefore);
    expect(rowOrder()[0]).toBe(launchLabel('1.20.5', ROOT_B));
  });

  it('falls back to the stable order when the recency payload is corrupt', async () => {
    await readyRows(disk('1.20.4', ROOT_A), disk('1.20.5', ROOT_B));
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: 'corrupt', error: '' });
    renderLibrary();
    await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_A) });
    expect(rowOrder()).toEqual([launchLabel('1.20.4', ROOT_A), launchLabel('1.20.5', ROOT_B)]);
  });

  it('does not start the same row twice while a launch is in flight', async () => {
    let release: (value: boolean) => void = () => {};
    const onLaunchRow = vi.fn(() => new Promise<boolean>(resolve => { release = resolve; }));
    await readyRows(disk('1.20.4', ROOT_A));
    renderLibrary({ onLaunchRow });

    const button = await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_A) });
    fireEvent.click(button);
    fireEvent.click(button);
    expect(onLaunchRow).toHaveBeenCalledTimes(1);
    release(true);
    await waitFor(() => expect(onLaunchRow).toHaveBeenCalledTimes(1));
  });
});

describe('InstanceLibrary empty and failed loads (A2/A5)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
  });

  it('offers the create and add-folder entries when nothing is installed', async () => {
    await readyRows();
    const props = renderLibrary();
    expect(await screen.findByText('No instances yet')).toBeTruthy();
    expect(screen.queryByText("Couldn't load your instances.")).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Create instance' }));
    fireEvent.click(screen.getByRole('button', { name: 'Add game folder' }));
    expect(props.onCreateInstance).toHaveBeenCalledTimes(1);
    expect(props.onAddGameFolder).toHaveBeenCalledTimes(1);
  });

  it('shows a retryable error instead of pretending the library is empty', async () => {
    vi.mocked(GetInstalledVersions).mockResolvedValue({ success: false, data: undefined, error: 'disk unreadable' });
    renderLibrary();

    expect(await screen.findByText("Couldn't load your instances.")).toBeTruthy();
    expect(screen.getByText('disk unreadable')).toBeTruthy();
    expect(screen.queryByText('No instances yet')).toBeNull();

    await readyRows(disk('1.20.4', ROOT_A));
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_A) })).toBeTruthy();
  });
});

describe('InstanceLibrary open folder (A5)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
  });

  it('asks the backend to open only the row folder and reports a copyable path on failure', async () => {
    await readyRows(disk('1.20.4', ROOT_A));
    renderLibrary();
    fireEvent.click(await screen.findByRole('button', { name: `More actions: 1.20.4 (${ROOT_A})` }));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Open folder' }));

    await waitFor(() => expect(OpenGameDir).toHaveBeenCalledWith(ROOT_A));

    vi.mocked(OpenGameDir).mockResolvedValue({
      success: false,
      data: { path: ROOT_A, opened: false },
      error: 'xdg-open is not installed',
    });
    fireEvent.click(screen.getByRole('button', { name: `More actions: 1.20.4 (${ROOT_A})` }));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Open folder' }));
    expect(await screen.findByText(`Couldn't open ${ROOT_A}: xdg-open is not installed`)).toBeTruthy();
  });
});

describe('InstanceLibrary focus after login (A4)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
  });

  it('focuses the remembered row without launching it', async () => {
    await readyRows(disk('1.20.4', ROOT_A), disk('1.20.5', ROOT_B));
    const props = renderLibrary({ focusKey: versionKey({ id: '1.20.5', gameDir: ROOT_B, type: 'release', installed: true }) });
    const button = await screen.findByRole('button', { name: launchLabel('1.20.5', ROOT_B) });
    await waitFor(() => expect(props.onFocusHandled).toHaveBeenCalled());
    expect(document.activeElement).toBe(button);
    expect(props.onLaunchRow).not.toHaveBeenCalled();
  });

  it('ignores a focus key whose row is gone and launches nothing', async () => {
    await readyRows(disk('1.20.4', ROOT_A));
    const props = renderLibrary({ focusKey: versionKey({ id: '9.9.9', gameDir: '/games/removed', type: 'release', installed: true }) });
    await screen.findByRole('button', { name: launchLabel('1.20.4', ROOT_A) });
    await waitFor(() => expect(props.onFocusHandled).toHaveBeenCalled());
    expect(props.onLaunchRow).not.toHaveBeenCalled();
    // Nothing steals focus when the remembered row is gone.
    expect(document.activeElement).toBe(document.body);
  });
});

describe('InstanceLibrary copy instance (B2)', () => {
  const COPY_DIR = '/games/instances/instance-1.20.4-sky-abc1234567';

  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
    vi.mocked(CopyInstance).mockResolvedValue({ success: true, data: null, error: '' });
    vi.mocked(CancelInstall).mockResolvedValue({ success: true, data: { cancelled: true }, error: '' });
  });

  async function openCopyDialog(dir = ROOT_A): Promise<void> {
    fireEvent.click(await screen.findByRole('button', { name: `More actions: 1.20.4 (${dir})` }));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy instance' }));
    await screen.findByText('Copy 1.20.4');
  }

  it('offers a copy entry whose switches default to configs plus mods', async () => {
    const checked = (name: string): boolean =>
      (screen.getByRole('checkbox', { name }) as HTMLInputElement).checked;
    await readyRows(disk('1.20.4', ROOT_A));
    renderLibrary();
    await openCopyDialog();

    expect(checked('Configs')).toBe(true);
    expect(checked('Mods')).toBe(true);
    expect(checked('Resource packs')).toBe(false);
    expect(checked('Shaders')).toBe(false);
    expect(checked('Saves')).toBe(false);
    // The copy never reuses the source folder: the hint says a separate root.
    expect(screen.getByText(/gets its own folder/)).toBeTruthy();
  });

  it('copies the row root with the chosen switches, then selects and rescans', async () => {
    await readyRows(disk('1.20.4', ROOT_A));
    const props = renderLibrary();
    await openCopyDialog();

    vi.mocked(GetInstalledVersions).mockResolvedValue({
      success: true,
      data: { versions: [disk('1.20.4', ROOT_A), disk('1.20.4', COPY_DIR, { name: 'Sky copy' })] },
      error: '',
    });
    vi.mocked(CopyInstance).mockResolvedValue({
      success: true,
      data: { name: 'Sky copy', version_id: '1.20.4', game_dir: COPY_DIR, loader: 'vanilla' },
      error: '',
    });

    fireEvent.change(screen.getByRole('textbox', { name: 'New instance name' }), {
      target: { value: 'Sky copy' },
    });
    fireEvent.click(screen.getByRole('checkbox', { name: 'Saves' }));
    fireEvent.click(screen.getByRole('button', { name: 'Create copy' }));

    await waitFor(() => expect(CopyInstance).toHaveBeenCalledTimes(1));
    const [taskID, request] = vi.mocked(CopyInstance).mock.calls[0];
    expect(taskID).toMatch(/^copy-/);
    expect(request.source_dir).toBe(ROOT_A);
    expect(request.version_id).toBe('1.20.4');
    expect(request.name).toBe('Sky copy');
    expect(request.options).toEqual({
      configs: true, mods: true, resource_packs: false, shader_packs: false, saves: true,
    });

    await waitFor(() => expect(props.onSelectVersion).toHaveBeenCalledWith(
      expect.objectContaining({ id: '1.20.4', gameDir: COPY_DIR, name: 'Sky copy' }),
    ));
    // The library rescans so the new root is visible, and the copy's own name
    // is what the row shows.
    await waitFor(() => expect(GetInstalledVersions).toHaveBeenCalledTimes(2));
    expect(await screen.findByRole('button', { name: launchLabel('Sky copy', COPY_DIR) })).toBeTruthy();
  });

  it('refuses to start a copy without a name', async () => {
    await readyRows(disk('1.20.4', ROOT_A));
    renderLibrary();
    await openCopyDialog();

    fireEvent.change(screen.getByRole('textbox', { name: 'New instance name' }), { target: { value: '  ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create copy' }));

    expect(await screen.findByText('Enter a name for the copy.')).toBeTruthy();
    expect(CopyInstance).not.toHaveBeenCalled();
  });

  it('cancels an in-flight copy with the same task id and publishes nothing', async () => {
    await readyRows(disk('1.20.4', ROOT_A));
    const props = renderLibrary();
    await openCopyDialog();

    let resolveCopy!: (value: unknown) => void;
    const pending = new Promise(resolve => { resolveCopy = resolve; });
    vi.mocked(CopyInstance).mockReturnValue(pending as ReturnType<typeof CopyInstance>);
    fireEvent.click(screen.getByRole('button', { name: 'Create copy' }));
    await waitFor(() => expect(CopyInstance).toHaveBeenCalledTimes(1));
    const taskID = vi.mocked(CopyInstance).mock.calls[0][0];

    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(CancelInstall).toHaveBeenCalledWith(taskID));

    // The backend settles the cancelled run as a failure; no row is selected.
    resolveCopy({ success: false, data: null, error: 'install cancelled' });
    expect(await screen.findByText(/No partial instance was created/)).toBeTruthy();
    expect(props.onSelectVersion).not.toHaveBeenCalled();
    expect(GetInstalledVersions).toHaveBeenCalledTimes(1);
  });

  it('reports a failed copy inside the dialog and keeps the source row', async () => {
    await readyRows(disk('1.20.4', ROOT_A));
    const props = renderLibrary();
    await openCopyDialog();

    vi.mocked(CopyInstance).mockResolvedValue({
      success: false, data: null, error: '实例目录已存在',
    });
    fireEvent.click(screen.getByRole('button', { name: 'Create copy' }));

    expect(await screen.findByText(/Copy failed/)).toBeTruthy();
    expect(screen.getByText(/实例目录已存在/)).toBeTruthy();
    expect(props.onSelectVersion).not.toHaveBeenCalled();
    expect(GetInstalledVersions).toHaveBeenCalledTimes(1);
  });
});

describe('InstanceLibrary isolated instance names (B1)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(GetLastLaunchTimes).mockResolvedValue({ success: true, data: { times: {} }, error: '' });
  });

  it('titles a created or copied root with the name recorded by the backend', async () => {
    const root = '/games/instances/instance-1.20.4-abc1234567';
    await readyRows(disk('1.20.4', root, { name: '十年之约' }));
    renderLibrary();

    expect(await screen.findByText('十年之约')).toBeTruthy();
    // The launch request is built from this row, so it points at its own root.
    const button = screen.getByRole('button', { name: launchLabel('十年之约', root) });
    fireEvent.click(button);
    await waitFor(() => expect(GetInstalledVersions).toHaveBeenCalled());
  });
});
