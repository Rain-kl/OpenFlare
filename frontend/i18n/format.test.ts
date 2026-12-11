import { afterEach, describe, expect, it } from 'vitest';
import { formatDateTime, formatNumber, getFormattingLocale } from './format';

afterEach(() => {
  document.documentElement.lang = '';
  delete document.documentElement.dataset.timeZone;
});

describe('locale-aware formatting', () => {
  it('uses the rendered language for dates and preserves invalid input', () => {
    document.documentElement.lang = 'en';
    expect(getFormattingLocale()).toBe('en');
    expect(formatDateTime('2026-01-15T00:00:00Z')).toContain('01/15/2026');
    document.documentElement.lang = 'zh-CN';
    expect(formatDateTime('2026-01-15T00:00:00Z')).toContain('2026/01/15');
    document.documentElement.lang = 'ru';
    expect(formatDateTime('2026-01-15T00:00:00Z')).toContain('15.01.2026');
    expect(formatNumber(1234.5)).toBe(
      new Intl.NumberFormat('ru-RU').format(1234.5),
    );
    expect(formatDateTime('自定义文本')).toBe('自定义文本');
  });

  it('formats timestamps in the browser time zone after hydration', () => {
    const instant = '2026-12-11T02:00:00Z';
    expect(formatDateTime(instant, 'en')).toBe('12/11/2026, 02:00');
    document.documentElement.dataset.timeZone = 'America/New_York';
    expect(formatDateTime(instant, 'en')).toBe('12/10/2026, 21:00');
  });
});
