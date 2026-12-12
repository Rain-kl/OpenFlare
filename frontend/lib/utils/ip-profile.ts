import { z } from 'zod';
import { requestMicros } from './request-time';

const ipv4 = z.ipv4();
// Preserve the address spelling used by storage. The server still validates
// ranges and IPv4 mappings; a bad filter must never become a global search.
export function addressBits(raw: string) {
  if (ipv4.safeParse(raw).success) return 32;
  if (!raw.includes(':') || !/^[0-9a-fA-F:.]+$/.test(raw)) return 0;
  try {
    new URL('http://[' + raw + ']/');
    return 128;
  } catch {
    return 0;
  }
}

export function isAddressOrCIDR(raw: string) {
  const [ip, mask, ...rest] = raw.split('/');
  const bits = addressBits(ip);
  return (
    !!bits &&
    rest.length === 0 &&
    (mask === undefined ||
      (/^(0|[1-9]\d{0,2})$/.test(mask) && Number(mask) <= bits))
  );
}

// Anchor a historical observation at the last included microsecond, so an
// older incident does not open a rolling 24-hour view with unrelated data.
export function ipProfileHref(ip: string, observedAt: string) {
  if (!addressBits(ip)) return null;
  const stamp = requestMicros(observedAt) + 1;
  if (!Number.isSafeInteger(stamp) || stamp <= 0) return null;
  const until =
    new Date(Math.floor(stamp / 1000)).toISOString().slice(0, -1) +
    String(stamp % 1000).padStart(3, '0') +
    'Z';
  return (
    '/ip-profiles?' + new URLSearchParams({ remote_addr: ip, until }).toString()
  );
}
