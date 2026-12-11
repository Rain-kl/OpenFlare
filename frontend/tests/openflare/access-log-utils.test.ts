import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  formatOverviewTrendLabel,
  resolveCacheOutcome,
} from '@/app/(main)/access-logs/components/access-log-utils';

describe('resolveCacheOutcome', () => {
  it('classifies local and distributed cache hits across proxy and Pages statuses', () => {
    for (const status of [
      'HIT',
      'HIT_MESH',
      'PAGES_HIT',
      'PAGES_MESH',
      'STALE',
      'REVALIDATED',
      'UPDATING',
      ' hit_mesh ',
    ]) {
      expect(resolveCacheOutcome(status)).toBe('hit');
    }
  });

  it('classifies proxy and Pages origin misses as origin', () => {
    for (const status of ['MISS', 'PAGES_MISS', 'EXPIRED', 'pages_miss']) {
      expect(resolveCacheOutcome(status)).toBe('origin');
    }
  });

  it('falls back to uncached for bypass, dash, and empty statuses', () => {
    for (const status of ['BYPASS', '-', '', null, undefined]) {
      expect(resolveCacheOutcome(status)).toBe('uncached');
    }
  });
});

describe('formatOverviewTrendLabel', () => {
  afterEach(() => vi.unstubAllEnvs());

  it.each([
    ['UTC', '23:00', '12/31 23:00'],
    ['Asia/Kolkata', '04:30', '01/01 04:30'],
    ['Asia/Kathmandu', '04:45', '01/01 04:45'],
  ])('labels the same UTC bucket in %s', (timeZone, short, long) => {
    vi.stubEnv('TZ', timeZone);
    const bucket = '2026-12-31T23:00:00Z';
    expect(formatOverviewTrendLabel(bucket, 24)).toBe(short);
    expect(formatOverviewTrendLabel(bucket, 168)).toBe(long);
  });

  it('uses the offset at the bucket instant across a half-hour DST jump', () => {
    vi.stubEnv('TZ', 'Australia/Lord_Howe');
    expect(formatOverviewTrendLabel('2026-10-03T15:00:00Z', 24)).toBe('01:30');
    expect(formatOverviewTrendLabel('2026-10-03T16:00:00Z', 24)).toBe('03:00');
  });
});
