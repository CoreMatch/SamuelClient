import { useEffect, useState } from 'react';
import type { I18nKey } from './i18n';
import { Asset } from '@ha/ui';
import { EventsOn } from '../wailsjs/runtime/runtime';

// useInstallProgress is the shared subscription for the "download:progress"
// Wails event (ADR-0004). Install progress bars render from it so every
// install path shares one contract interpretation instead of drifting apart.
//
// Semantics (identical for every consumer):
//   - total > 0  -> real byte percentage, floored and clamped to 100.
//     downloaded/total are cumulative within a stage, so the bar advances
//     0->100 and only reads 100% when the stage is actually finished.
//   - total <= 0 -> indeterminate stage (pct stays null; the bar pulses)
//   - terminal stages -> the entry is deleted so a page-local progress bar
//     finalizes; the app-wide task queue retains the terminal result.

export interface InstallProgress {
  stage: string;
  pct: number | null;
}

interface DownloadProgressPayload {
  version_id?: string;
  stage?: string;
  downloaded?: number;
  total?: number;
}

export function useInstallProgress() {
  const [progress, setProgress] = useState<Record<string, InstallProgress>>({});

  useEffect(() => {
    const off = EventsOn('download:progress', (p: DownloadProgressPayload) => {
      if (!p || !p.version_id) return;
      // Terminal results belong in the app-wide queue, not a page-local bar.
      if (p.stage === 'completed' || p.stage === 'failed' || p.stage === 'cancelled') {
        setProgress(prev => {
          const next = { ...prev };
          delete next[p.version_id as string];
          return next;
        });
        return;
      }
      let pct: number | null = null;
      if (p.total && p.total > 0 && typeof p.downloaded === 'number') {
        pct = Math.min(100, Math.floor((p.downloaded / p.total) * 100));
      }
      setProgress(prev => ({ ...prev, [p.version_id as string]: { stage: p.stage || '', pct } }));
    });
    // Unsubscribe only this consumer's callback. A name-based EventsOff would
    // drop every listener for the event, so one view unmounting could silently
    // freeze another view's in-flight progress bar.
    return off;
  }, []);

  const clearProgress = () => setProgress({});

  return { progress, clearProgress };
}

// Maps a "download:progress" stage to its i18n key; unknown stages fall
// back to the generic game-file label instead of rendering a raw key.
export function installStepKey(
  stage: string,
): 'install.step.jar' | 'install.step.library' | 'install.step.native' | 'install.step.asset'
  | 'install.step.loader' | 'install.step.content' {
  switch (stage) {
    case 'library':
      return 'install.step.library';
    case 'native':
      return 'install.step.native';
    case 'asset':
      return 'install.step.asset';
    case 'loader':
      return 'install.step.loader';
    case 'copy':
      return 'install.step.content';
    default:
      return 'install.step.jar';
  }
}

// A repair run reuses the install stage names and adds the pack refill stage, so
// only that one needs a label of its own instead of falling back to "game jar".
export function repairStepKey(stage: string): I18nKey {
  return stage === 'pack-repair' ? 'packs.stage.repair' : installStepKey(stage);
}

// Graphical stage markers for install progress rows (text assists only):
// file-download stages share the download glyph, the loader stage its own.
export function stageIcon(stage: string) {
  if (stage === 'loader') {
    return <Asset id="icon-loader" size={16} />;
  }
  return <Asset id="icon-download" size={16} />;
}
