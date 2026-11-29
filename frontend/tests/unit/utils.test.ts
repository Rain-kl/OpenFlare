import { describe, expect, it } from 'vitest';

import { cn, safeRedirectTarget } from '@/lib/utils';

describe('utils', () => {
  it('merges conflicting Tailwind classes via cn', () => {
    expect(cn('px-2 py-1', 'px-4')).toBe('py-1 px-4');
  });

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
