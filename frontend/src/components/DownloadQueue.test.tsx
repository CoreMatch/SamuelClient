import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import DownloadQueue from './DownloadQueue';
import type { DownloadTask } from '../downloadQueue';

const activeTask: DownloadTask = {
  taskId: '1.21.4',
  versionId: '1.21.4',
  kind: '',
  name: 'client.jar',
  stage: 'jar',
  status: 'active',
  attempt: 1,
  retryable: true,
  downloaded: 50,
  total: 100,
  percent: 50,
  error: '',
  receipts: [],
  updatedAt: 1,
};

describe('DownloadQueue', () => {
  it('hides the queue when there are no tasks', () => {
    const { container } = render(
      <DownloadQueue tasks={[]} onCancel={vi.fn()} onRetry={vi.fn()} onDismiss={vi.fn()} />,
    );

    expect(container.firstChild).toBeNull();
  });

  it('shows progress and allows cancelling an active download', () => {
    const onCancel = vi.fn();
    render(<DownloadQueue tasks={[activeTask]} onCancel={onCancel} onRetry={vi.fn()} onDismiss={vi.fn()} />);

    expect(screen.getByLabelText('1.21.4: In progress')).toBeTruthy();
    expect(screen.getByText('Game file')).toBeTruthy();
    expect(screen.getByText('50%')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel download 1.21.4' }));

    expect(onCancel).toHaveBeenCalledWith('1.21.4');
  });

  it('allows dismissing a completed download', () => {
    const onDismiss = vi.fn();
    render(
      <DownloadQueue
        tasks={[{ ...activeTask, status: 'completed', stage: 'completed', percent: 100 }]}
        onCancel={vi.fn()}
        onRetry={vi.fn()}
        onDismiss={onDismiss}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss 1.21.4' }));
    expect(onDismiss).toHaveBeenCalledWith('1.21.4');
  });

  it('names the operation and reports what happened to each file', () => {
    render(
      <DownloadQueue
        tasks={[{
          ...activeTask,
          taskId: 'copy-7df7',
          versionId: '1.20.1',
          kind: 'instance-copy',
          name: 'Beta Instance',
          status: 'completed',
          stage: 'completed',
          percent: 100,
          receipts: [
            { path: '/a/one.jar', name: 'one.jar', size: 10, hash: 'a'.repeat(40), action: 'downloaded' },
            { path: '/a/two.jar', name: 'two.jar', size: 10, hash: 'b'.repeat(40), action: 'cached' },
            { path: '/a/three.jar', name: 'three.jar', size: 10, hash: '', action: 'unverifiable' },
          ],
        }]}
        onCancel={vi.fn()}
        onRetry={vi.fn()}
        onDismiss={vi.fn()}
      />,
    );

    expect(screen.getByLabelText('Copy instance: Completed')).toBeTruthy();
    expect(screen.getByText('1 fetched · 1 reused · 1 unchecked')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Retry Copy instance' })).toBeNull();
  });

  it('shows a busy refusal in the player language instead of the Go sentence', () => {
    render(
      <DownloadQueue
        tasks={[{
          ...activeTask,
          taskId: 'repair-1',
          kind: 'repair',
          name: 'Complete files: 1.20.4',
          status: 'failed',
          stage: 'failed',
          percent: null,
          error: 'a download for this target is already running',
        }]}
        onCancel={vi.fn()}
        onRetry={vi.fn()}
        onDismiss={vi.fn()}
      />,
    );

    expect(screen.getByLabelText('Complete files: Failed')).toBeTruthy();
    expect(screen.getByText(/Another download is already running for this target/)).toBeTruthy();
    // The Go sentence itself never reaches the player.
    expect(screen.queryByText(/a download for this target is already running/)).toBeNull();
  });

  it('offers a retry only once the attempt is over and known retryable', () => {
    const onRetry = vi.fn();
    const first = render(
      <DownloadQueue
        tasks={[{
          ...activeTask,
          stage: 'failed',
          status: 'failed',
          percent: null,
          error: 'checksum mismatch',
          attempt: 2,
        }]}
        onCancel={vi.fn()}
        onRetry={onRetry}
        onDismiss={vi.fn()}
      />,
    );

    expect(screen.getByText('checksum mismatch · Attempt 2')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Retry 1.21.4' }));
    expect(onRetry).toHaveBeenCalledWith('1.21.4');
    first.unmount();

    render(
      <DownloadQueue
        tasks={[{ ...activeTask, kind: 'modpack-repair', stage: 'failed', status: 'failed', retryable: false }]}
        onCancel={vi.fn()}
        onRetry={vi.fn()}
        onDismiss={vi.fn()}
      />,
    );
    expect(screen.getByText('Modpack repair')).toBeTruthy();
    expect(screen.getByText('Open the entry again to start this over.')).toBeTruthy();
  });

  it('shows a cancel request as still running rather than cancelled', () => {
    render(
      <DownloadQueue
        tasks={[{ ...activeTask, stage: 'cancelling', percent: null }]}
        onCancel={vi.fn()}
        onRetry={vi.fn()}
        onDismiss={vi.fn()}
      />,
    );

    expect(screen.getByLabelText('1.21.4: Cancelling')).toBeTruthy();
    expect(screen.getByText('Cancelling')).toBeTruthy();
    expect(screen.queryByText('Game file')).toBeNull();
  });
});
