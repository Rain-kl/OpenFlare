import { NextRequest } from 'next/server';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

import type { AppLocale } from '@/i18n/config';
import { getRuntimeTranslator } from '@/i18n/runtime-translators';

let proxy: typeof import('../proxy').proxy;
beforeAll(async () => {
  vi.stubEnv('WAVELET_RATE_LIMIT_ENABLED', 'true');
  ({ proxy } = await import('../proxy'));
});
afterAll(() => {
  vi.unstubAllEnvs();
});

describe('localized proxy rate limits', () => {
  it.each<[string, string, AppLocale]>([
    ['ru', 'en', 'ru'],
    ['en', 'ru', 'en'],
    ['', 'de,ru-RU;q=0.9,en;q=0.8', 'ru'],
  ])(
    'prefers cookie %s over Accept-Language %s',
    async (cookie, language, expectedLocale) => {
      const request = new NextRequest('http://localhost/api/v1/oauth/login', {
        headers: {
          cookie: `NEXT_LOCALE=${cookie}`,
          'accept-language': language,
          'x-real-ip': `review-${cookie}-${language}`,
        },
      });
      expect(proxy(request).status).toBe(200);
      const limited = proxy(request);
      expect(limited.status).toBe(429);
      expect(limited.headers.get('retry-after')).toBe('5');
      expect(await limited.json()).toEqual({
        error_code: 'RATE_LIMITED',
        error_msg: getRuntimeTranslator(expectedLocale)(
          'too_many_requests_retry_in_value0_seconds_ab5e78f1',
          { value0: 5 },
        ),
      });
    },
  );
});
