import { describe, expect, it } from 'vitest';
import {
  activeDownloadCount,
  cancelRequested,
  mergeServerTasks,
  summarizeReceipts,
  updateDownloadQueue,
  type DownloadTask,
  type ServerDownloadTask,
} from './downloadQueue';

const serverRow: ServerDownloadTask = {
  task_id: 'modpack-repair-0123456789abcdef',
  kind: 'modpack-repair',
  version_id: '1.20.1',
  name: 'Fabulously Optimized',
  stage: 'pack-repair',
  status: 'running',
  attempt: 2,
  downloaded: 40,
  total: 100,
  receipts: [{ path: '/x/mod.jar', name: 'mod.jar', size: 10, hash: 'a'.repeat(40), action: 'replaced' }],
  retryable: false,
  updated_at: 90,
};

describe('updateDownloadQueue', () => {
  it('tracks concurrent downloads and their byte progress', () => {
    const tasks = updateDownloadQueue([], {
      version_id: '1.21.4',
      stage: 'asset',
      name: 'assets',
      downloaded: 25,
      total: 100,
    }, 1);
    const concurrent = updateDownloadQueue(tasks, {
      version_id: 'java-25',
      stage: 'java-download',
      name: 'Temurin Java 25',
      downloaded: 50,
      total: 100,
    }, 2);

    expect(concurrent).toHaveLength(2);
    expect(concurrent[0]).toMatchObject({ versionId: 'java-25', status: 'active', percent: 50 });
    expect(concurrent[1]).toMatchObject({ versionId: '1.21.4', status: 'active', percent: 25 });
  });

  it('retains a completed task and removes its active progress state', () => {
    const active = updateDownloadQueue([], {
      version_id: '1.21.4',
      stage: 'jar',
      downloaded: 20,
      total: 100,
    }, 1);
    const completed = updateDownloadQueue(active, {
      version_id: '1.21.4',
      stage: 'completed',
    }, 2);

    expect(completed).toHaveLength(1);
    expect(completed[0]).toMatchObject({ status: 'completed', percent: 100 });
  });

  it('retains failure details and cancelled tasks for the queue', () => {
    const failed = updateDownloadQueue([], {
      version_id: 'java-21',
      stage: 'failed',
      error: 'checksum mismatch',
    }, 1);
    const cancelled = updateDownloadQueue(failed, {
      version_id: '1.20.1',
      stage: 'cancelled',
    }, 2);

    expect(cancelled.map(task => task.status)).toEqual(['cancelled', 'failed']);
    expect(cancelled[1].error).toBe('checksum mismatch');
  });

  it('keeps all active tasks while limiting retained history', () => {
    let tasks: DownloadTask[] = [];
    for (let i = 0; i < 8; i++) {
      tasks = updateDownloadQueue(tasks, {
        version_id: `done-${i}`,
        stage: 'completed',
      }, i);
    }
    for (let i = 0; i < 7; i++) {
      tasks = updateDownloadQueue(tasks, {
        version_id: `active-${i}`,
        stage: 'asset',
      }, 20 + i);
    }

    expect(tasks.filter(task => task.status === 'active')).toHaveLength(7);
    expect(tasks.filter(task => task.status !== 'active')).toHaveLength(5);
  });

  it('keys an entry by task_id so a non-version download has one identity', () => {
    const tasks = updateDownloadQueue([], {
      task_id: 'copy-7df7d111c2d24a87',
      version_id: '1.20.1',
      kind: 'instance-copy',
      attempt: 1,
      retryable: true,
      stage: 'started',
      name: 'Beta Instance',
    }, 1);

    expect(tasks).toHaveLength(1);
    expect(tasks[0]).toMatchObject({
      taskId: 'copy-7df7d111c2d24a87',
      versionId: '1.20.1',
      kind: 'instance-copy',
      attempt: 1,
      retryable: true,
      status: 'active',
    });
  });

  it('reopens the same entry on a new attempt instead of adding a second one', () => {
    const failed = updateDownloadQueue([], {
      task_id: '1.20.1', version_id: '1.20.1', attempt: 1, stage: 'failed', error: 'checksum mismatch',
    }, 1);
    const retried = updateDownloadQueue(failed, {
      task_id: '1.20.1', version_id: '1.20.1', attempt: 2, stage: 'started',
    }, 2);

    expect(retried).toHaveLength(1);
    expect(retried[0]).toMatchObject({ attempt: 2, status: 'active', error: '' });
  });

  it('ignores late events from an attempt that already finished', () => {
    const running = updateDownloadQueue([], {
      task_id: '1.20.1', version_id: '1.20.1', attempt: 2, stage: 'asset', downloaded: 80, total: 100,
    }, 1);
    const late = updateDownloadQueue(running, {
      task_id: '1.20.1', version_id: '1.20.1', attempt: 1, stage: 'asset', downloaded: 5, total: 100,
    }, 2);

    expect(late).toEqual(running);
  });

  it('marks a cancel request without pretending the task already stopped', () => {
    const active = updateDownloadQueue([], { task_id: '1.20.1', version_id: '1.20.1', stage: 'jar', downloaded: 10, total: 100 }, 1);
    const cancelling = updateDownloadQueue(active, { task_id: '1.20.1', version_id: '1.20.1', stage: 'cancelling', downloaded: 12, total: 100 }, 2);

    expect(cancelRequested(cancelling[0])).toBe(true);
    expect(activeDownloadCount(cancelling)).toBe(1);
    expect(cancelling[0].status).toBe('active');
    expect(cancelling[0].percent).toBe(12);

    const cancelled = updateDownloadQueue(cancelling, { task_id: '1.20.1', version_id: '1.20.1', stage: 'cancelled' }, 3);
    expect(cancelled[0].status).toBe('cancelled');
    expect(cancelRequested(cancelled[0])).toBe(false);
    expect(activeDownloadCount(cancelled)).toBe(0);
  });

  it('restores receipts and counters from the session list', () => {
    const tasks = mergeServerTasks([], [serverRow], 100);

    expect(tasks).toHaveLength(1);
    expect(tasks[0]).toMatchObject({
      taskId: 'modpack-repair-0123456789abcdef',
      kind: 'modpack-repair',
      status: 'active',
      attempt: 2,
      retryable: false,
      percent: 40,
    });
    expect(summarizeReceipts(tasks[0].receipts)).toMatchObject({ replaced: 1 });
  });

  it('never lets a stale refresh rewind a row the events already finished', () => {
    const finished = updateDownloadQueue([], {
      task_id: '1.20.1', version_id: '1.20.1', attempt: 1, stage: 'completed', downloaded: 100, total: 100,
    }, 120);
    const refreshed = mergeServerTasks(finished, [{
      ...serverRow,
      task_id: '1.20.1',
      version_id: '1.20.1',
      status: 'running',
      stage: 'asset',
      updated_at: 100,
      receipts: [],
    }], 130);

    expect(refreshed[0]).toMatchObject({ status: 'completed', attempt: 1, stage: 'completed' });
  });

  it('adopts receipts the snapshot collected while keeping the newer state', () => {
    const running = updateDownloadQueue([], {
      task_id: '1.20.1', version_id: '1.20.1', attempt: 2, stage: 'asset', downloaded: 60, total: 100,
    }, 200);
    const merged = mergeServerTasks(running, [{
      ...serverRow, task_id: '1.20.1', version_id: '1.20.1', attempt: 2, updated_at: 100,
    }], 210);

    expect(merged[0]).toMatchObject({ downloaded: 60, stage: 'asset' });
    expect(merged[0].receipts).toHaveLength(1);
  });

  it('drops history the session no longer keeps and retains running rows', () => {
    const ghost = updateDownloadQueue([], { task_id: 'evicted', version_id: 'evicted', stage: 'completed' }, 5);
    const withRunning = updateDownloadQueue(ghost, { task_id: 'still-running', version_id: 'still-running', stage: 'jar' }, 6);
    const merged = mergeServerTasks(withRunning, [], 7);

    expect(merged.map(task => task.taskId)).toEqual(['still-running']);
  });
});
