import { describe, expect, it } from 'vitest';

import {
  MAX_CACHE_PATH_BYTES,
  validateCachePathRule,
} from '@/app/(main)/proxy-routes/components/helpers';

const translate = (key: string, values?: Record<string, string | number>) =>
  values ? `${key}:${JSON.stringify(values)}` : key;

describe('cache path validation', () => {
  it('limits paths by UTF-8 bytes to match the backend validation', () => {
    const atLimit = `/${'a'.repeat(MAX_CACHE_PATH_BYTES - 1)}`;
    expect(validateCachePathRule(atLimit, translate)).toBeNull();
    expect(validateCachePathRule(`${atLimit}a`, translate)).toBe(
      `validation.cachePathTooLong:${JSON.stringify({
        max: MAX_CACHE_PATH_BYTES,
      })}`,
    );
    expect(validateCachePathRule(`/${'中'.repeat(700)}`, translate)).toBe(
      `validation.cachePathTooLong:${JSON.stringify({
        max: MAX_CACHE_PATH_BYTES,
      })}`,
    );
  });
});
