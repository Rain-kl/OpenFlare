import { describe, expect, it } from 'vitest';

import {
  isNavGroupActive,
  isOpenFlareConsoleRoute,
  matchesNavPath,
  openflareComputeNavGroup,
  openflareNodeNavGroup,
  openflareWebsiteNavGroup,
  parseMenuDisplayConfig,
} from '@/lib/navigation/openflare-nav';

describe('openflare-nav', () => {
  it('matches exact, nested, and childUrls paths correctly', () => {
    expect(matchesNavPath('/', '/')).toBe(true);
    expect(matchesNavPath('/nodes', '/')).toBe(false);
    expect(matchesNavPath('/nodes', '/nodes', ['/nodes/detail'], true)).toBe(
      true,
    );
    expect(
      matchesNavPath('/nodes/ping', '/nodes', ['/nodes/detail'], true),
    ).toBe(false);
    expect(
      matchesNavPath('/nodes/detail/12', '/nodes', ['/nodes/detail'], true),
    ).toBe(true);
  });

  it('identifies active nav groups and OpenFlare console routes', () => {
    expect(isNavGroupActive('/certificates', openflareWebsiteNavGroup)).toBe(
      true,
    );
    expect(isNavGroupActive('/tunnels', openflareWebsiteNavGroup)).toBe(false);

    expect(isOpenFlareConsoleRoute('/')).toBe(true);
    expect(isOpenFlareConsoleRoute('/websites/detail')).toBe(true);
    expect(isOpenFlareConsoleRoute('/admin/users')).toBe(false);
    expect(isOpenFlareConsoleRoute('/settings/profile')).toBe(false);
  });

  it('parses menu display config safely and ignores malformed or non-boolean entries', () => {
    expect(parseMenuDisplayConfig(undefined)).toEqual({});
    expect(parseMenuDisplayConfig('not-json')).toEqual({});
    expect(parseMenuDisplayConfig('["/nodes"]')).toEqual({});
    expect(
      parseMenuDisplayConfig(
        JSON.stringify({ '/nodes': false, '/waf': true, invalid: 'no' }),
      ),
    ).toEqual({
      '/nodes': false,
      '/waf': true,
    });
  });

  it('highlights the compute group for instance and application details', () => {
    const instance = '/nodes/compute/detail';
    expect(isNavGroupActive(instance, openflareComputeNavGroup)).toBe(true);
    expect(isNavGroupActive(instance, openflareNodeNavGroup)).toBe(false);
    expect(isNavGroupActive('/compute/detail', openflareComputeNavGroup)).toBe(
      true,
    );
    expect(isOpenFlareConsoleRoute(instance)).toBe(true);
  });
});
