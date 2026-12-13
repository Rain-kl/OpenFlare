import { describe, expect, it } from 'vitest';
import {
  certDate,
  certificateInfo,
  keyLabel,
  matchesState,
  matchesSearch,
} from '@/app/(main)/certificates/certificate-model';
import type { TlsCertificateListItem } from '@/lib/services/openflare';
const now = Date.parse('2026-12-13T12:00:00Z'),
  day = 86_400_000;
const row = (
  after: number | null,
  patch: Partial<TlsCertificateListItem> = {},
): TlsCertificateListItem => ({
  id: 1,
  name: 'Public documentation',
  provider: 'acme',
  acme_account_id: 1,
  dns_account_id: 2,
  key_algorithm: 'EC256',
  auto_renew: true,
  primary_domain: 'docs.example.test',
  other_domains: '',
  dns_names: ['docs.example.test', '*.static.example.test'],
  disable_cname: false,
  skip_dns: false,
  dns1: '',
  dns2: '',
  apply_status: 'ready',
  apply_message: '',
  not_before: new Date(now - 60 * day).toISOString(),
  not_after:
    after == null
      ? '0001-01-01T00:00:00Z'
      : new Date(now + after).toISOString(),
  remark: 'public assets',
  created_at: '',
  updated_at: '',
  ...patch,
});
describe('certificate inventory', () => {
  it('separates expiration instants and the thirty-day warning from renewal policy', () => {
    expect(certificateInfo(row(30 * day), now).state).toBe('expiring');
    expect(certificateInfo(row(30 * day + 1), now).state).toBe('valid');
    expect(certificateInfo(row(-1), now).state).toBe('expired');
    expect(certificateInfo(row(0), now).state).toBe('expired');
    expect(
      certificateInfo(
        row(15 * day, { not_before: new Date(now + day).toISOString() }),
        now,
      ).state,
    ).toBe('scheduled');
    expect(certificateInfo(row(null), now).state).toBe('unknown');
    expect(certDate('invalid')).toBeUndefined();
  });
  it('distinguishes issuance, renewal, conversion, and failure from the currently held certificate', () => {
    expect(
      certificateInfo(row(null, { apply_status: 'applying' }), now).state,
    ).toBe('applying');
    expect(
      certificateInfo(row(6 * day, { apply_status: 'applying' }), now).state,
    ).toBe('renewing');
    expect(
      certificateInfo(
        row(6 * day, { apply_status: 'applying', provider: 'upload' }),
        now,
      ).state,
    ).toBe('converting');
    const failure = certificateInfo(
      row(30 * day, { apply_status: 'error' }),
      now,
    );
    expect(failure.state).toBe('failed');
    expect(matchesState(failure, 'expiring')).toBe(true);
    expect(matchesState(certificateInfo(row(31 * day), now), 'expiring')).toBe(
      false,
    );
    expect(failure.days).toBe(30);
    expect(failure.progress).toBeCloseTo(100 / 3);
  });
  it('searches actual SAN, requested names, notes and certificate name, and prefers the issued algorithm', () => {
    const cert = row(day);
    for (const q of ['DOCS.', 'static.example', 'ASSETS', 'documentation'])
      expect(matchesSearch(cert, q)).toBe(true);
    expect(matchesSearch(cert, 'not-listed.example')).toBe(false);
    expect(
      keyLabel({ ...cert, provider: 'upload', key_algorithm: 'EC256' }),
    ).toBe('');
    expect(keyLabel({ ...cert, leaf_key_algorithm: 'RSA 3072' })).toBe(
      'RSA 3072',
    );
  });
});
