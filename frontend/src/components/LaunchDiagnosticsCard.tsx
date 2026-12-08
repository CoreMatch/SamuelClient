// LaunchDiagnosticsCard shows the most recent launch attempt of this session
// (spec 0012 §8): stage, exit code and the fields a support conversation needs,
// plus an explicit "copy summary" action. The card never assembles the summary
// itself — the Go side owns the single sanitized text, so a copied block cannot
// drift from what the launcher recorded. The clipboard is written only from the
// click handler below.

import { useState } from 'react';
import { Copy, Check } from 'lucide-react';
import { Badge } from '../ui/badge';
import { Button } from '../ui/button';
import { t, translateError } from '../i18n';
import {
  diagnosticSystem,
  diagnosticTone,
  exitKey,
  stageKey,
  type LaunchDiagnostic,
} from '../launchDiagnostics';
import { CopyLaunchSummary } from '../../wailsjs/go/main/App';

export interface LaunchDiagnosticsCardProps {
  diagnostic: LaunchDiagnostic | null;
}

export default function LaunchDiagnosticsCard({ diagnostic }: LaunchDiagnosticsCardProps) {
  const [phase, setPhase] = useState<'idle' | 'busy' | 'copied' | 'failed'>('idle');
  const [error, setError] = useState('');

  if (!diagnostic) return null;
  const rec = diagnostic;
  // A payload whose stage the launcher does not know is still worth showing: the
  // raw stage string would leak wording, so an unknown stage reads as unknown.
  const known = rec.stage !== '';
  const exitCode = rec.exit_code;

  const copy = async () => {
    setPhase('busy');
    setError('');
    try {
      const result = await CopyLaunchSummary(rec.launch_id);
      const summary = result.success && typeof result.data === 'string' ? result.data : '';
      if (!summary) throw new Error(result.error || t('common.unknownError'));
      await navigator.clipboard.writeText(summary);
      setPhase('copied');
    } catch (err) {
      setError(translateError(err instanceof Error ? err.message : String(err), 'common.unknownError'));
      setPhase('failed');
    }
  };

  const rows: [string, string][] = [];
  if (rec.version) rows.push([t('diag.version'), rec.version]);
  if (rec.loader) rows.push([t('diag.loader'), rec.loader]);
  if (rec.instance) rows.push([t('diag.instance'), rec.instance]);
  if (rec.os) rows.push([t('diag.system'), diagnosticSystem(rec)]);

  return (
    <section
      aria-label={t('diag.title')}
      className="rounded-lg border border-edge bg-panel px-5 py-4"
    >
      <div className="flex flex-wrap items-center gap-2.5">
        <span className="text-base font-medium text-ink">{t('diag.title')}</span>
        <Badge tone={diagnosticTone(rec)}>{t(stageKey(rec.stage))}</Badge>
        <span className="text-sm text-ink-muted">
          {exitCode === null ? t(exitKey(rec)) : t(exitKey(rec), { code: exitCode })}
        </span>
        <div className="ml-auto flex items-center gap-2">
          {phase === 'copied' && <span className="text-sm text-ok">{t('diag.copied')}</span>}
          <Button variant="secondary" size="sm" loading={phase === 'busy'} onClick={() => void copy()}>
            {phase === 'copied' ? <Check size={15} aria-hidden /> : <Copy size={15} aria-hidden />}
            {t('diag.copy')}
          </Button>
        </div>
      </div>
      {rows.length > 0 && (
        <dl className="mt-3 flex flex-wrap gap-x-6 gap-y-1.5 text-sm">
          {rows.map(([label, value]) => (
            <div key={label} className="flex min-w-0 items-baseline gap-2">
              <dt className="text-ink-faint">{label}</dt>
              <dd className="wrap-anywhere text-ink">{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {rec.reason && (
        <p className="mt-2 wrap-anywhere text-sm text-ink-muted">{t('diag.reason')}: {rec.reason}</p>
      )}
      {!known && <p className="mt-2 text-sm text-ink-muted">{t('diag.stageUnknownHint')}</p>}
      {phase === 'failed' && <p className="mt-2 text-sm text-danger">{t('diag.copyFailed', { error })}</p>}
      <p className="mt-2 wrap-anywhere text-xs text-ink-faint">
        {t('diag.launchId')}: {rec.launch_id}
        {rec.at ? ` · ${rec.at}` : ''}
      </p>
    </section>
  );
}
