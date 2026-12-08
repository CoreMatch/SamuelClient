import { describe, expect, it } from 'vitest';
import { errorKeyFor, I18N_KEYS, getLocale, initLocale, resolveLocale, setLocale, t, translateError, translateIn } from './i18n';

describe('i18n', () => {
  it('resolves English catalog entries', () => {
    expect(t('handoff.title')).toBe('Match found');
  });

  it('substitutes placeholders', () => {
    expect(t('handoff.server', { host: 'h.local', port: 25565 })).toBe('Server: h.local:25565');
  });

  it('falls back to English for unknown locales', () => {
    setLocale('xx');
    expect(t('handoff.joinNow')).toBe('Join now');
    setLocale('en');
  });

  it('translates every key into Chinese', () => {
    for (const key of I18N_KEYS) {
      expect(translateIn('zh-CN', key), `missing zh-CN translation for ${key}`).toBeTruthy();
    }
  });

  it('substitutes placeholders in Chinese too', () => {
    setLocale('zh-CN');
    expect(t('handoff.server', { host: 'h.local', port: 25565 })).toBe('服务器：h.local:25565');
    expect(t('instances.launch')).toBe('启动');
    setLocale('en');
    expect(t('instances.launch')).toBe('Launch');
  });

  it('keeps the new instance-library strings translatable', () => {
    setLocale('zh-CN');
    expect(t('nav.instances')).toBe('实例库');
    expect(t('instances.badgeShared')).toBe('共享目录');
    expect(t('instances.badgeNeedsRepair')).toBe('需修复');
    setLocale('en');
  });

  it('selects Chinese for Chinese browsers and English otherwise', () => {
    expect(resolveLocale(['zh-CN', 'en'])).toBe('zh-CN');
    expect(resolveLocale(['zh-TW'])).toBe('zh-CN');
    expect(resolveLocale(['en-US', 'fr'])).toBe('en');
    expect(resolveLocale([])).toBe('en');

    expect(initLocale(['zh-CN'])).toBe('zh-CN');
    expect(getLocale()).toBe('zh-CN');
    expect(t('nav.play')).toBe('开始游戏');

    expect(initLocale(['de-DE'])).toBe('en');
    expect(t('nav.play')).toBe('Play');
  });
});

// Backend sentences are not player-facing text: a refusal from the task registry
// must read in the active locale (spec 0012 §7).
describe('backend error mapping', () => {
  const busy = 'a download for this target is already running';

  it('maps the busy refusal by prefix and leaves anything else alone', () => {
    expect(I18N_KEYS).toContain('error.taskBusy');
    expect(errorKeyFor(busy)).toBe('error.taskBusy');
    // The registry decorates the sentence with the target, so a prefix matches.
    expect(errorKeyFor(`A Download For This Target Is Already Running: ${busy}`)).toBe('error.taskBusy');
    expect(errorKeyFor('unexpected EOF while reading')).toBe('');
    expect(errorKeyFor('')).toBe('');
    expect(errorKeyFor(undefined)).toBe('');
  });

  it('renders the mapped error in both catalogs', () => {
    setLocale('en');
    expect(translateError(busy))
      .toBe('Another download is already running for this target. Wait for it or cancel it first.');
    // An unmapped failure stays visible: a real network error is more useful raw.
    expect(translateError('unexpected EOF while reading')).toBe('unexpected EOF while reading');

    setLocale('zh-CN');
    expect(translateError(busy)).toBe('该目标已有下载任务在进行中，请等它结束或先取消。');
    expect(t('instances.completeFiles')).toBe('补全文件');
    expect(t('repair.noop')).toContain('无需修复');
    expect(t('repair.title', { name: 'Speedrun' })).toBe('补全文件：Speedrun');
    setLocale('en');
  });

  it('never renders an empty backend message as a blank line', () => {
    setLocale('en');
    expect(translateError('')).toBe('');
    expect(translateError(undefined, 'common.unknownError')).toBe('Unknown error');
    setLocale('zh-CN');
    expect(translateError('', 'common.unknownError')).toBe('未知错误');
    setLocale('en');
  });
});
