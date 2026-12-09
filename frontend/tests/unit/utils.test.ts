import { describe, expect, it } from 'vitest';

import { safeRedirectTarget } from '@/lib/utils';

describe('utils', () => {
  it('allows relative paths and rejects open-redirect vectors in safeRedirectTarget', () => {
    expect(safeRedirectTarget('/nodes/detail?id=1#logs')).toBe(
      '/nodes/detail?id=1#logs',
    );
    expect(safeRedirectTarget(undefined, '/home')).toBe('/home');
    expect(safeRedirectTarget('https://evil.example/phish', '/home')).toBe(
      '/home',
    );
    expect(safeRedirectTarget('//evil.example/phish', '/home')).toBe('/home');
    expect(safeRedirectTarget('/\\evil.example', '/home')).toBe('/home');
    expect(safeRedirectTarget('/%2f%2fevil.example', '/home')).toBe('/home');
    expect(safeRedirectTarget('/javascript:alert(1)', '/home')).toBe('/home');
    expect(safeRedirectTarget('/bad\npath', '/home')).toBe('/home');
  });
});
