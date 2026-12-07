import { describe, expect, it } from 'vitest';

import { resolveCacheOutcome } from '@/app/(main)/access-logs/components/access-log-utils';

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
