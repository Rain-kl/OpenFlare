import defaultWAFBlockPageHTML from './waf-block-page.generated.json';

/** Max HTML size in bytes (aligned with backend 256 KiB). */
export const WAF_BLOCK_PAGE_HTML_MAX_BYTES = 256 * 1024;

export { defaultWAFBlockPageHTML };

export function effectiveWAFBlockPageHTML(html: string): string {
  return html.trim() === '' ? defaultWAFBlockPageHTML : html;
}

export function previewWAFBlockPageHTML(
  html: string,
  sample: {
    status?: string;
    host?: string;
    requestId?: string;
    clientIp?: string;
    reason?: string;
  } = {},
): string {
  return effectiveWAFBlockPageHTML(html)
    .replaceAll('{{status}}', sample.status ?? '403')
    .replaceAll('{{host}}', sample.host ?? 'example.com')
    .replaceAll(
      '{{request_id}}',
      sample.requestId ?? '9f8e7d6c5b4a32109f8e7d6c5b4a3210',
    )
    .replaceAll('{{client_ip}}', sample.clientIp ?? '203.0.113.10')
    .replaceAll('{{reason}}', sample.reason ?? 'attack_protection');
}
