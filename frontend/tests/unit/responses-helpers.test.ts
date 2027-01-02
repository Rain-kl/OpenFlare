import { describe, expect, it } from 'vitest';

import {
  defaultWAFBlockPageHTML,
  effectiveWAFBlockPageHTML,
  previewWAFBlockPageHTML,
} from '@/lib/openflare/waf-block-page';
import {
  KEY_ENABLED,
  KEY_GET_ONLY,
  KEY_HTML,
  KEY_STATUS_CODES,
  KEY_SW_DOMAINS,
  KEY_SW_ENABLED,
  KEY_SW_HTML,
  KEY_WAF_BLOCK_ENABLED,
  KEY_WAF_BLOCK_HTML,
  mapOptionsToErrorFields,
  mapOptionsToOfflineFields,
  mapOptionsToWafBlockFields,
  optionsToMap,
} from '@/app/(main)/responses/components/shared';

describe('responses shared option mappers', () => {
  it('maps error page option defaults and custom values', () => {
    const defaults = mapOptionsToErrorFields({});
    expect(defaults.enabled).toBe(true);
    expect(defaults.getOnly).toBe(false);
    expect(defaults.statusCodes.length).toBeGreaterThan(0);
    expect(defaults.html).toBe('');

    const mapped = mapOptionsToErrorFields(
      optionsToMap([
        { key: KEY_ENABLED, value: 'false' },
        { key: KEY_GET_ONLY, value: 'true' },
        { key: KEY_STATUS_CODES, value: '["502","504"]' },
        { key: KEY_HTML, value: '<h1>Down</h1>' },
      ]),
    );
    expect(mapped).toEqual({
      enabled: false,
      getOnly: true,
      statusCodes: ['502', '504'],
      html: '<h1>Down</h1>',
    });
  });

  it('maps offline page options and falls back cleanly on invalid JSON domains', () => {
    expect(
      mapOptionsToOfflineFields({
        [KEY_SW_ENABLED]: 'true',
        [KEY_SW_HTML]: '<p>offline</p>',
        [KEY_SW_DOMAINS]: '["a.example.com", 123, "b.example.com"]',
      }),
    ).toEqual({
      enabled: true,
      html: '<p>offline</p>',
      domains: ['a.example.com', 'b.example.com'],
    });

    expect(
      mapOptionsToOfflineFields({
        [KEY_SW_DOMAINS]: '{broken-json',
      }).domains,
    ).toEqual([]);
  });

  it('maps WAF block page defaults and custom options', () => {
    expect(mapOptionsToWafBlockFields({})).toEqual({
      enabled: true,
      html: '',
    });

    expect(
      mapOptionsToWafBlockFields(
        optionsToMap([
          { key: KEY_WAF_BLOCK_ENABLED, value: 'false' },
          { key: KEY_WAF_BLOCK_HTML, value: '<main>{{request_id}}</main>' },
        ]),
      ),
    ).toEqual({
      enabled: false,
      html: '<main>{{request_id}}</main>',
    });
  });

  it('uses english default template without reason and escapes preview placeholders', () => {
    expect(effectiveWAFBlockPageHTML('   ')).toBe(defaultWAFBlockPageHTML);
    expect(defaultWAFBlockPageHTML).toContain('<html lang="en">');
    expect(defaultWAFBlockPageHTML).not.toContain('{{reason}}');
    expect(
      previewWAFBlockPageHTML(
        '{{status}}|{{host}}|{{request_id}}|{{client_ip}}|{{reason}}|{{other}}',
        {
          status: '403',
          host: 'a.example<script>',
          requestId: '{{host}}',
          clientIp: '203.0.113.1',
          reason: 'ip_match',
        },
      ),
    ).toBe(
      '403|a.example&lt;script&gt;|{{host}}|203.0.113.1|ip_match|{{other}}',
    );
  });
});
