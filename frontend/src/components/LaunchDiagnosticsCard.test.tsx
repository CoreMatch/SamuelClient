import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { Mock } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import LaunchDiagnosticsCard from './LaunchDiagnosticsCard';
import { CopyLaunchSummary } from '../../wailsjs/go/main/App';
import { initLocale } from '../i18n';
import type { LaunchDiagnostic } from '../launchDiagnostics';

// The summary text is produced in Go; the card only asks for it and hands it to
// the clipboard, so the binding is the seam under test here.
vi.mock('../../wailsjs/go/main/App', () => ({
  CopyLaunchSummary: vi.fn(),
}));

const TOKEN = 'synthetic-session-token-4f9a1c';

function diagnostic(overrides: Partial<LaunchDiagnostic> = {}): LaunchDiagnostic {
  return {
    launch_id: 'a1b2c3d4e5f60718',
    stage: 'exited',
    os: 'linux',
    arch: 'amd64',
    version: '1.20.4',
    loader: 'fabric 0.14.21',
    instance: 'root-a',
    exit_kind: 'code',
    exit_code: 1,
    exit: 'code 1',
    reason: 'authlib-injector: extract failed',
    at: '2026-12-09T10:00:00Z',
    ...overrides,
  };
}

type WriteText = (text: string) => Promise<void>;

let writeText: Mock<WriteText>;
let clipboard: { writeText: WriteText };

beforeEach(() => {
  initLocale();
  writeText = vi.fn<WriteText>(async () => {});
  clipboard = { writeText };
  Object.defineProperty(navigator, 'clipboard', { value: clipboard, configurable: true });
});

describe('LaunchDiagnosticsCard', () => {
  it('stays out of the way until there is a launch to report', () => {
    const { container } = render(<LaunchDiagnosticsCard diagnostic={null} />);
    expect(container.innerHTML).toBe('');
    expect(screen.queryByRole('button', { name: /Copy summary/ })).toBeNull();
  });

  it('shows stage, exit code, instance identity and the launch id', () => {
    render(<LaunchDiagnosticsCard diagnostic={diagnostic()} />);
    expect(screen.getByRole('region', { name: 'Launch diagnostic' })).toBeTruthy();
    expect(screen.getByText('Process exited')).toBeTruthy();
    expect(screen.getByText('Exit code 1')).toBeTruthy();
    expect(screen.getByText('1.20.4')).toBeTruthy();
    expect(screen.getByText('fabric 0.14.21')).toBeTruthy();
    expect(screen.getByText('root-a')).toBeTruthy();
    expect(screen.getByText(/a1b2c3d4e5f60718/)).toBeTruthy();
    expect(screen.getByText(/authlib-injector: extract failed/)).toBeTruthy();
  });

  it('says there is no exit code when the process never started', () => {
    render(<LaunchDiagnosticsCard diagnostic={diagnostic({
      stage: 'preparing', exit_kind: 'none', exit_code: null, exit: 'not started',
    })} />);
    expect(screen.getByText('No exit code: the game process never started')).toBeTruthy();
    expect(screen.queryByText(/Exit code/)).toBeNull();
  });

  it('writes the clipboard only when the copy button is clicked', async () => {
    vi.mocked(CopyLaunchSummary).mockResolvedValue({
      success: true,
      data: 'Samuel Client launch diagnostic\nlaunch_id: a1b2c3d4e5f60718\nexit: code 1',
      error: '',
    } as never);
    render(<LaunchDiagnosticsCard diagnostic={diagnostic()} />);

    // Mounting the card must never touch the clipboard.
    expect(writeText).not.toHaveBeenCalled();
    expect(CopyLaunchSummary).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: /Copy summary/ }));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    expect(CopyLaunchSummary).toHaveBeenCalledWith('a1b2c3d4e5f60718');
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('launch_id: a1b2c3d4e5f60718'));
    expect(screen.getByText('Summary copied')).toBeTruthy();
  });

  it('copies exactly the launcher summary and never shows a token', async () => {
    const summary = [
      'Samuel Client launch diagnostic',
      'launch_id: a1b2c3d4e5f60718',
      'stage: exited',
      'version: 1.20.4',
      'loader: fabric 0.14.21',
      'exit: code 1',
    ].join('\n');
    vi.mocked(CopyLaunchSummary).mockResolvedValue({ success: true, data: summary, error: '' } as never);
    // The reason reaches the card already redacted by the launcher, which owns
    // the sanitization rules (spec 0012 §8).
    render(<LaunchDiagnosticsCard diagnostic={diagnostic({ reason: 'login rejected for [redacted]' })} />);
    fireEvent.click(screen.getByRole('button', { name: /Copy summary/ }));

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    // No client-side assembly: what Go produced is what lands on the clipboard.
    expect(writeText).toHaveBeenCalledWith(summary);
    expect(writeText.mock.calls[0][0] as string).not.toContain(TOKEN);
    expect(document.body.textContent).not.toContain(TOKEN);
    expect(document.body.textContent).toContain('[redacted]');
  });

  it('reports a failed copy without touching the clipboard', async () => {
    vi.mocked(CopyLaunchSummary).mockResolvedValue({ success: false, data: null, error: 'no diagnostic for that launch' } as never);
    render(<LaunchDiagnosticsCard diagnostic={diagnostic()} />);
    fireEvent.click(screen.getByRole('button', { name: /Copy summary/ }));

    expect(await screen.findByText(/Could not copy the summary/)).toBeTruthy();
    expect(screen.getByText(/no diagnostic for that launch/)).toBeTruthy();
    expect(writeText).not.toHaveBeenCalled();
  });

  it('survives a clipboard that refuses the write', async () => {
    writeText = vi.fn<WriteText>(async () => { throw new Error('permission denied'); });
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    vi.mocked(CopyLaunchSummary).mockResolvedValue({ success: true, data: 'summary', error: '' } as never);
    render(<LaunchDiagnosticsCard diagnostic={diagnostic()} />);
    fireEvent.click(screen.getByRole('button', { name: /Copy summary/ }));
    expect(await screen.findByText(/Could not copy the summary/)).toBeTruthy();
  });
});
