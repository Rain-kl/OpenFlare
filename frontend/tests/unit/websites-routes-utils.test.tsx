import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import {
  findMatchingCertificate,
  getCertificateMatch,
  getCertificateStatus,
} from '@/app/(main)/websites/components/website-utils';
import { WebsiteStatusBadge } from '@/app/(main)/websites/components/status-badge';
import {
  getProxyRouteConfigSection,
  getRouteDomainsLabel,
  getUpstreamSummary,
} from '@/app/(main)/proxy-routes/components/helpers';
import type {
  ProxyRouteItem,
  TlsCertificateItem,
  TlsCertificateListItem,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

describe('F13 websites, proxy routes, and certificate utilities', () => {
  it('resolves unknown errors safely with fallback', () => {
    expect(getErrorMessage(new Error('network timeout'), 'fallback')).toBe(
      'network timeout',
    );
    expect(getErrorMessage(new Error(''), 'fallback')).toBe('fallback');
    expect(getErrorMessage({ code: 500 }, 'fallback')).toBe('fallback');
  });

  it('renders WebsiteStatusBadge through semantic StatusBadge variants', () => {
    const { container } = render(
      <div>
        <WebsiteStatusBadge label='Valid' tone='success' />
        <WebsiteStatusBadge label='Expired' tone='danger' />
      </div>,
    );
    expect(screen.getByText('Valid')).toBeInTheDocument();
    expect(screen.getByText('Expired')).toBeInTheDocument();
    expect(container.innerHTML).not.toContain('emerald-');
    expect(container.innerHTML).toContain('text-destructive');
  });

  it('evaluates certificate expiry status and prioritizes exact over wildcard SAN matches', () => {
    const t = (key: string, values?: Record<string, string | number>) =>
      `${key}:${values?.days ?? ''}`;

    const future = new Date(
      Date.now() + 90 * 24 * 60 * 60 * 1000,
    ).toISOString();
    const soon = new Date(Date.now() + 5 * 24 * 60 * 60 * 1000).toISOString();
    const expired = new Date(
      Date.now() - 2 * 24 * 60 * 60 * 1000,
    ).toISOString();
    const pastStart = new Date(
      Date.now() - 10 * 24 * 60 * 60 * 1000,
    ).toISOString();

    expect(
      getCertificateStatus({ not_after: future } as TlsCertificateItem, t).tone,
    ).toBe('success');
    expect(
      getCertificateStatus({ not_after: soon } as TlsCertificateItem, t).tone,
    ).toBe('warning');
    expect(
      getCertificateStatus({ not_after: expired } as TlsCertificateItem, t)
        .tone,
    ).toBe('danger');

    const wildcardCert = {
      id: 1,
      dns_names: ['*.example.com'],
      not_before: pastStart,
      not_after: future,
    } as TlsCertificateListItem;
    const exactCert = {
      id: 2,
      dns_names: ['api.example.com'],
      not_before: pastStart,
      not_after: soon,
    } as TlsCertificateListItem;

    expect(getCertificateMatch(wildcardCert, 'api.example.com')).toBe(
      'wildcard',
    );
    expect(
      findMatchingCertificate([wildcardCert, exactCert], 'api.example.com')?.id,
    ).toBe(2);
  });

  it('normalizes proxy route sections and summarizes domains and upstreams', () => {
    const t = (key: string, values?: Record<string, string | number>) =>
      values?.id ? `${key}:${values.id}` : key;

    expect(getProxyRouteConfigSection('waf')).toBe('waf');
    expect(getProxyRouteConfigSection('invalid')).toBe('domains');

    const route = {
      upstream_type: 'tunnel',
      tunnel_target_protocol: 'https',
      tunnel_target_addr: '127.0.0.1:8443',
      zone_domains: [
        { id: 1, zone_id: 1, domain: 'a.example.com', cert_id: null },
        { id: 2, zone_id: 1, domain: 'b.example.com', cert_id: null },
      ],
    } as unknown as ProxyRouteItem;

    expect(getRouteDomainsLabel(route, t)).toBe('a.example.com, b.example.com');
    expect(getUpstreamSummary(route, t)).toBe(
      'Tunnel → https://127.0.0.1:8443',
    );
  });
});
