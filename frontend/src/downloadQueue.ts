export type DownloadTaskStatus = 'active' | 'completed' | 'failed' | 'cancelled';

// What the download path decided about one file (spec 0012 §7 E1.2). A stage that
// "succeeded" hides whether bytes were fetched, were already good on disk, or were
// accepted because the recipe carried nothing to check them against.
export type ArtifactAction = 'downloaded' | 'cached' | 'replaced' | 'unverifiable';

export interface ArtifactReceipt {
  path: string;
  name: string;
  size: number;
  hash: string;
  action: ArtifactAction;
}

export interface DownloadTask {
  taskId: string;
  versionId: string;
  kind: string;
  name: string;
  stage: string;
  status: DownloadTaskStatus;
  attempt: number;
  retryable: boolean;
  downloaded: number;
  total: number;
  percent: number | null;
  error: string;
  receipts: ArtifactReceipt[];
  updatedAt: number;
}

export interface DownloadProgressEvent {
  task_id?: string;
  version_id?: string;
  attempt?: number;
  kind?: string;
  retryable?: boolean;
  stage?: string;
  name?: string;
  downloaded?: number;
  total?: number;
  error?: string;
}

// ServerDownloadTask mirrors the main.taskView binding payload. It arrives with
// snake_case keys, so it stays separate from the rendered model.
export interface ServerDownloadTask {
  task_id?: string;
  kind?: string;
  version_id?: string;
  name?: string;
  stage?: string;
  status?: string;
  attempt?: number;
  downloaded?: number;
  total?: number;
  error?: string;
  receipts?: ArtifactReceipt[];
  retryable?: boolean;
  updated_at?: number;
}

const MAX_FINISHED_TASKS = 5;
const TERMINAL_STAGES: Record<string, DownloadTaskStatus> = {
  completed: 'completed',
  failed: 'failed',
  cancelled: 'cancelled',
};

// An event names the task it belongs to, so a task that is not a Minecraft
// version (an instance copy, a launch-time repair) still has one stable identity.
function eventKey(event: DownloadProgressEvent): string {
  return event.task_id || event.version_id || '';
}

function percentFor(status: DownloadTaskStatus, downloaded: number, total: number, previous?: DownloadTask): number | null {
  if (status === 'completed') return 100;
  if (status === 'active') {
    return total > 0 ? Math.min(100, Math.floor((downloaded / total) * 100)) : null;
  }
  return previous?.percent ?? null;
}

// organize keeps running work on top and bounds the finished history, so the
// entry order does not shuffle while the user is reading it.
function organize(tasks: DownloadTask[]): DownloadTask[] {
  const active = tasks.filter(task => task.status === 'active');
  const finished = tasks
    .filter(task => task.status !== 'active')
    .sort((a, b) => b.updatedAt - a.updatedAt)
    .slice(0, MAX_FINISHED_TASKS);
  return [...active, ...finished].sort((a, b) => {
    if (a.status === 'active' && b.status !== 'active') return -1;
    if (a.status !== 'active' && b.status === 'active') return 1;
    return b.updatedAt - a.updatedAt;
  });
}

export function updateDownloadQueue(
  tasks: DownloadTask[],
  event: DownloadProgressEvent,
  now = Date.now(),
): DownloadTask[] {
  const taskId = eventKey(event);
  if (!taskId || !event.stage) return tasks;

  const previous = tasks.find(task => task.taskId === taskId || task.versionId === taskId);
  const attempt = typeof event.attempt === 'number' && event.attempt > 0 ? event.attempt : previous?.attempt ?? 1;
  // A retry reuses the task id and only raises the attempt, so an in-flight byte
  // event from the attempt that already ended must not resurrect or rewind it.
  if (previous && attempt < previous.attempt) return tasks;

  const status: DownloadTaskStatus = TERMINAL_STAGES[event.stage] ?? 'active';
  const downloaded = typeof event.downloaded === 'number' ? event.downloaded : previous?.downloaded ?? 0;
  const total = typeof event.total === 'number' ? event.total : previous?.total ?? 0;
  const nextTask: DownloadTask = {
    taskId,
    versionId: event.version_id || previous?.versionId || taskId,
    kind: event.kind || previous?.kind || '',
    name: event.name || previous?.name || taskId,
    stage: event.stage,
    status,
    attempt,
    retryable: typeof event.retryable === 'boolean' ? event.retryable : previous?.retryable ?? false,
    downloaded,
    total,
    percent: percentFor(status, downloaded, total, previous),
    error: event.error || '',
    // Receipts arrive with the list, not with each progress event; carry the ones
    // this attempt already collected so a refresh never loses them.
    receipts: previous && attempt === previous.attempt ? previous.receipts : [],
    updatedAt: now,
  };
  return organize([...tasks.filter(task => task !== previous), nextTask]);
}

function fromServer(row: ServerDownloadTask, now: number): DownloadTask {
  const taskId = row.task_id || row.version_id || '';
  const status: DownloadTaskStatus = TERMINAL_STAGES[row.status || ''] ?? 'active';
  const downloaded = typeof row.downloaded === 'number' ? row.downloaded : 0;
  const total = typeof row.total === 'number' ? row.total : 0;
  return {
    taskId,
    versionId: row.version_id || taskId,
    kind: row.kind || '',
    name: row.name || taskId,
    stage: row.stage || (row.status === 'cancelling' ? 'cancelling' : ''),
    status,
    attempt: typeof row.attempt === 'number' && row.attempt > 0 ? row.attempt : 1,
    retryable: row.retryable === true,
    downloaded,
    total,
    percent: percentFor(status, downloaded, total),
    error: row.error || '',
    receipts: Array.isArray(row.receipts) ? row.receipts : [],
    updatedAt: typeof row.updated_at === 'number' && row.updated_at > 0 ? row.updated_at : now,
  };
}

// mergeServerTasks folds a GetDownloadTasks snapshot into what the live events
// already produced. The list is the only source for per-file receipts, but an
// event that landed after the snapshot was taken is newer than it and wins on
// everything except the receipts, so a refresh cannot turn a finished row back
// into a running one. Rows the session no longer knows about (evicted history)
// are dropped; a row that is still running cannot have been evicted, so it stays.
export function mergeServerTasks(tasks: DownloadTask[], snapshot: ServerDownloadTask[], now = Date.now()): DownloadTask[] {
  const rows = snapshot
    .map(row => fromServer(row, now))
    .filter(row => row.taskId !== '');
  const byId = new Map(rows.map(row => [row.taskId, row]));
  const merged: DownloadTask[] = [];
  for (const local of tasks) {
    const key = local.taskId || local.versionId;
    const row = byId.get(key);
    if (!row) {
      if (local.status === 'active') merged.push(local);
      continue;
    }
    byId.delete(key);
    if (local.updatedAt > row.updatedAt) {
      merged.push({ ...row, ...local, receipts: local.receipts.length > 0 ? local.receipts : row.receipts });
    } else {
      merged.push(row);
    }
  }
  return organize([...merged, ...byId.values()]);
}

// summarizeReceipts turns the per-file decisions into the counts the completion
// summary shows.
export function summarizeReceipts(receipts: ArtifactReceipt[]): Record<ArtifactAction, number> {
  const counts: Record<ArtifactAction, number> = { downloaded: 0, cached: 0, replaced: 0, unverifiable: 0 };
  for (const receipt of receipts) {
    if (receipt.action in counts) counts[receipt.action] += 1;
  }
  return counts;
}

export function activeDownloadCount(tasks: DownloadTask[]): number {
  return tasks.filter(task => task.status === 'active').length;
}

// cancelRequested reports the window between the user pressing cancel and the
// running stage actually observing the interrupt.
export function cancelRequested(task: DownloadTask): boolean {
  return task.status === 'active' && task.stage === 'cancelling';
}
