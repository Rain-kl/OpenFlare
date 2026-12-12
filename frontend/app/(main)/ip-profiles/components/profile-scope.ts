import type {
  IPProfileFilters,
  IPProfile,
  IPProfilePage,
} from '@/lib/services/openflare';
import { z } from 'zod';

export type ProfileScope = {
  row: IPProfile;
  hours: number;
  since: string;
  until: string;
  action: IPProfileFilters['waf_action'];
};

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
export function validProfileSearch(raw: string) {
  if (!raw) return true;
  const [ip, mask, ...rest] = raw.split('/');
  const bits = addressBits(ip);
  return (
    !!bits &&
    rest.length === 0 &&
    (mask === undefined ||
      (/^(0|[1-9]\d{0,2})$/.test(mask) && Number(mask) <= bits))
  );
}
export function requestHref(scope: ProfileScope, id?: string) {
  const params = new URLSearchParams({
    remote_addr: scope.row.remote_addr,
    since: scope.since,
    until: scope.until,
  });
  if (scope.action) params.set('waf_action', scope.action);
  if (id) params.set('request_id', id);
  return '/access-logs?' + params.toString();
}
export function exportProfilePage(
  data: IPProfilePage,
  filters: IPProfileFilters,
) {
  const blob = new Blob([JSON.stringify({ filters, ...data }, null, 2)], {
    type: 'application/json',
  });
  const url = URL.createObjectURL(blob);
  const download = document.createElement('a');
  download.href = url;
  download.download = 'ip-profiles-' + (data.page + 1) + '.json';
  download.click();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}
