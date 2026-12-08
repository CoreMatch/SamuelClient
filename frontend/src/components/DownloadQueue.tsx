import { Download, RotateCcw, X } from 'lucide-react';
import { Badge } from '../ui/badge';
import { Button, IconButton } from '../ui/button';
import { Progress } from '../ui/progress';
import { t, translateError } from '../i18n';
import { activeDownloadCount, cancelRequested, summarizeReceipts } from '../downloadQueue';
import type { DownloadTask } from '../downloadQueue';
import type { I18nKey } from '../i18n';

interface DownloadQueueProps {
  tasks: DownloadTask[];
  onCancel: (taskId: string) => void;
  onRetry: (taskId: string) => void;
  onDismiss: (taskId: string) => void;
}

// The kind names the operation that is running, so a copy and a version install
// of the same version are readable as different rows.
const kindLabels: Record<string, I18nKey> = {
  version: 'queue.kind.version',
  loader: 'queue.kind.loader',
  java: 'queue.kind.java',
  modpack: 'queue.kind.modpack',
  'modpack-repair': 'queue.kind.modpackRepair',
  'instance-create': 'queue.kind.instanceCreate',
  'instance-copy': 'queue.kind.instanceCopy',
  repair: 'queue.kind.repair',
};

// taskTitle is the operation, falling back to the thing being installed. Events
// from the older call sites carry no kind, so the version stays the name.
function taskTitle(task: DownloadTask): string {
  const label = kindLabels[task.kind];
  if (label) return t(label);
  return task.versionId.startsWith('modpack-') ? t('packs.tab') : task.versionId;
}

function taskStageLabel(stage: string): I18nKey {
  switch (stage) {
    case 'started':
      return 'queue.stage.started';
    case 'jar':
      return 'install.step.jar';
    case 'library':
      return 'install.step.library';
    case 'native':
      return 'install.step.native';
    case 'asset':
      return 'install.step.asset';
    case 'loader':
      return 'install.step.loader';
    case 'java-download':
      return 'queue.stage.javaDownload';
    case 'java-extract':
      return 'queue.stage.javaExtract';
    case 'pack-archive':
      return 'packs.stage.archive';
    case 'pack-files':
      return 'packs.stage.files';
    case 'pack-overrides':
      return 'packs.stage.overrides';
    case 'pack-repair':
      return 'packs.stage.repair';
    default:
      return 'queue.stage.working';
  }
}

function taskStatusLabel(task: DownloadTask): I18nKey {
  if (cancelRequested(task)) return 'queue.cancelling';
  switch (task.status) {
    case 'completed':
      return 'queue.completed';
    case 'failed':
      return 'queue.failed';
    case 'cancelled':
      return 'queue.cancelled';
    default:
      return 'queue.active';
  }
}

// receiptSummary turns the per-file decisions into the counts a finished stage
// owes the user: a bare "success" does not say whether anything was fetched.
function receiptSummary(task: DownloadTask): string {
  const counts = summarizeReceipts(task.receipts);
  const parts: string[] = [];
  if (counts.downloaded) parts.push(t('queue.receipt.downloaded', { count: counts.downloaded }));
  if (counts.cached) parts.push(t('queue.receipt.cached', { count: counts.cached }));
  if (counts.replaced) parts.push(t('queue.receipt.replaced', { count: counts.replaced }));
  if (counts.unverifiable) parts.push(t('queue.receipt.unverifiable', { count: counts.unverifiable }));
  return parts.join(' · ');
}

export default function DownloadQueue({ tasks, onCancel, onRetry, onDismiss }: DownloadQueueProps) {
  if (tasks.length === 0) return null;

  const activeCount = activeDownloadCount(tasks);

  return (
    <section
      aria-label={t('queue.title')}
      className="mx-4 mt-5 flex min-h-0 flex-1 flex-col border-t border-edge px-1 pt-4"
    >
      <header className="flex items-center gap-2 px-1">
        <Download className="size-4 shrink-0 text-accent" aria-hidden />
        <h2 className="min-w-0 flex-1 truncate text-sm font-semibold text-ink">{t('queue.title')}</h2>
        <Badge tone={activeCount > 0 ? 'info' : 'neutral'} className="shrink-0 px-2 py-0.5 text-xs">
          {activeCount}
        </Badge>
      </header>

      <div className="mt-3 min-h-0 flex-1 space-y-2 overflow-y-auto pb-2">
        {tasks.map(task => {
          const title = taskTitle(task);
          const summary = receiptSummary(task);
          return (
            <article
              key={task.taskId || task.versionId}
              aria-label={`${title}: ${t(taskStatusLabel(task))}`}
              className="rounded-md border border-edge bg-raised px-2.5 py-2"
            >
              <div className="flex items-start gap-1">
                <span className="min-w-0 flex-1 truncate text-xs font-medium text-ink" title={task.versionId}>
                  {title}
                </span>
                {task.status === 'active' ? (
                  <IconButton
                    label={t('queue.cancelTask', { task: title })}
                    className="size-6 shrink-0"
                    onClick={() => onCancel(task.taskId || task.versionId)}
                  >
                    <X className="size-3.5" aria-hidden />
                  </IconButton>
                ) : (
                  <IconButton
                    label={t('queue.dismissTask', { task: title })}
                    className="size-6 shrink-0"
                    onClick={() => onDismiss(task.taskId || task.versionId)}
                  >
                    <X className="size-3.5" aria-hidden />
                  </IconButton>
                )}
              </div>
              {(task.name && task.name !== task.versionId && task.name !== task.taskId) && (
                <p className="mt-0.5 truncate text-[10px] text-ink-faint" title={task.name}>{task.name}</p>
              )}
              <p className={`mt-1 truncate text-[10px] ${
                task.status === 'failed' ? 'text-danger' : 'text-ink-muted'
              }`}>
                {task.status === 'active'
                  ? (cancelRequested(task) ? t('queue.cancelling') : t(taskStageLabel(task.stage)))
                  : task.status === 'failed' && task.error
                    ? translateError(task.error)
                    : t(taskStatusLabel(task))}
                {task.attempt > 1 && ` · ${t('queue.attempt', { attempt: task.attempt })}`}
              </p>
              {task.status === 'active' && (
                <div className="mt-2" aria-label={t('queue.progressFor', { task: title })}>
                  <Progress value={task.percent} />
                </div>
              )}
              {task.status === 'active' && task.percent != null && (
                <p className="mt-1 text-right font-mono text-[10px] text-ink-faint">{task.percent}%</p>
              )}
              {summary && (
                <p className="mt-1 truncate text-[10px] text-ink-faint" title={summary}>{summary}</p>
              )}
              {task.status === 'failed' && (
                task.retryable ? (
                  <Button
                    size="sm"
                    variant="secondary"
                    className="mt-2"
                    aria-label={t('queue.retryTask', { task: title })}
                    onClick={() => onRetry(task.taskId || task.versionId)}
                  >
                    <RotateCcw className="size-3.5" aria-hidden />
                    {t('queue.retry')}
                  </Button>
                ) : (
                  <p className="mt-2 text-[10px] text-ink-faint">{t('queue.retryFromEntry')}</p>
                )
              )}
            </article>
          );
        })}
      </div>
    </section>
  );
}
