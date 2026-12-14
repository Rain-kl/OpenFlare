import { describe, expect, it } from 'vitest';

import { formatTrendHour } from '@/app/(main)/components/dashboard/dashboard-utils';
import { escapeChartHtml } from '@/components/data/chart-theme';
import {
  calculateNiceAxisMax,
  formatBytes,
  formatBytesPerSecond,
  formatCompactNumber,
  formatPercent,
} from '@/lib/utils/metrics';

describe('F12 dashboard metrics and chart utilities', () => {
  it('formats compact numbers, percentages, byte units, and throughput', () => {
    expect(formatCompactNumber(null)).toBe('—');
    expect(formatCompactNumber(Number.NaN)).toBe('—');
    expect(formatPercent(undefined)).toBe('—');
    expect(formatPercent(42.5)).toBe('42.5%');

    expect(formatBytes(null)).toBe('—');
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytesPerSecond(2048, 2)).toBe('1 KB/s');
    expect(formatBytesPerSecond(1024, 0)).toBe('—');
  });

  it('calculates clean chart axis bounds, trend hours, and escaped tooltip text', () => {
    expect(calculateNiceAxisMax([])).toBe(1);
    expect(calculateNiceAxisMax([0, -5])).toBe(1);
    expect(calculateNiceAxisMax([18])).toBe(20);
    expect(calculateNiceAxisMax([83])).toBe(100);

    expect(formatTrendHour('invalid-date')).toBe('—');
    expect(formatTrendHour('2026-06-01T08:30:00')).toBe('08:00');
    expect(formatTrendHour('2026-06-01T08:30:00', 72)).toBe('06/01 08:00');
    expect(formatTrendHour('2026-06-01T08:30:00', 168)).toBe('06/01 08:00');

    expect(escapeChartHtml('<script>"alert"</script>')).toBe(
      '&lt;script&gt;&quot;alert&quot;&lt;/script&gt;',
    );
  });
});
