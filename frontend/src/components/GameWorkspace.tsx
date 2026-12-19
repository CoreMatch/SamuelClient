import type { ReactNode } from 'react';
import type { GameId } from '../gameShell';

interface GameWorkspaceProps {
  gameId: GameId;
  installedSummary: ReactNode;
  profileControl: ReactNode;
  primaryAction: ReactNode;
  recovery?: ReactNode;
  artwork?: ReactNode;
  tools?: ReactNode;
  children?: ReactNode;
}

// GameWorkspace gives Minecraft and Rusted Warfare the same installation
// summary, profile selector, primary action position and recovery area.
export default function GameWorkspace({
  gameId,
  installedSummary,
  profileControl,
  primaryAction,
  recovery,
  artwork,
  tools,
  children,
}: GameWorkspaceProps) {
  return (
    <div className="space-y-6" data-game-workspace={gameId}>
      <section className="overflow-hidden rounded-lg bg-panel">
        {artwork && <div className="relative overflow-hidden border-b border-edge">{artwork}</div>}
        <div className="space-y-5 p-6">
          <div className="text-sm text-ink-muted" data-testid="installation-summary">
            {installedSummary}
          </div>
          <div data-testid="profile-selector">{profileControl}</div>
          <div className="flex flex-wrap items-center gap-3 border-t border-edge pt-5" data-testid="primary-action">
            {primaryAction}
          </div>
          {recovery && (
            <div className="space-y-3" data-testid="recovery-area">
              {recovery}
            </div>
          )}
        </div>
      </section>
      {tools}
      {children}
    </div>
  );
}
