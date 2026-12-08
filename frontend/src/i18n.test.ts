import { describe, expect, it } from 'vitest';
import { I18N_KEYS, getLocale, initLocale, resolveLocale, setLocale, t, translateIn } from './i18n';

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
