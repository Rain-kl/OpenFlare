import defaultWAFBlockPageHTML from './waf-block-page.generated.json';

/** Max HTML size in bytes (aligned with backend 256 KiB). */
export const WAF_BLOCK_PAGE_HTML_MAX_BYTES = 256 * 1024;

export { defaultWAFBlockPageHTML };

function escapeHTML(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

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
  const values: Record<string, string> = {
    status: sample.status ?? '403',
    host: sample.host ?? 'example.com',
    request_id: sample.requestId ?? '9f8e7d6c5b4a32109f8e7d6c5b4a3210',
    client_ip: sample.clientIp ?? '203.0.113.10',
    reason: sample.reason ?? 'attack_protection',
  };
  return effectiveWAFBlockPageHTML(html).replace(
    /\{\{([a-z_]+)\}\}/g,
    (match, key: string) =>
      Object.hasOwn(values, key) ? escapeHTML(values[key]) : match,
  );
}
