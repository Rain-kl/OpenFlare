import { requestMicros as micros } from '@/lib/utils/request-time';
import type { RequestFilters } from '@/lib/services/openflare';

export const fields = [
  'host',
  'http_method',
  'path',
  'remote_addr',
  'status_code',
  'status_class',
  'waf_action',
  'rule_id',
  'node_id',
  'detail_state',
  'request_id',
  'event_id',
  'exact_host',
  'site_route_id',
] as const;
export type Field = (typeof fields)[number];
export type Clauses = Partial<Record<Field, string>>;
export const options: Partial<Record<Field, readonly string[]>> = {
  http_method: [
    'GET',
    'POST',
    'HEAD',
    'OPTIONS',
    'PUT',
    'PATCH',
    'DELETE',
    'CONNECT',
    'TRACE',
    'OTHER',
  ],
  status_class: ['1xx', '2xx', '3xx', '4xx', '5xx'],
  waf_action: ['all', 'none', 'observed', 'blocked'],
  detail_state: [
    'available',
    'collected',
    'not_observed',
    'disabled',
    'over_limit',
  ],
};

export function parseSearch(text: string): Clauses | null {
  let rest = text.trim();
  const out: Clauses = {};
  while (rest) {
    const match = /^([a-z_]+):\s*("(?:[^"\\]|\\.)*"|[^"\s]+)/.exec(rest);
    if (!match) return null;
    const key = match[1] as Field;
    if (!fields.includes(key) || out[key] != null) return null;
    let value = match[2];
    if (value.startsWith('"')) {
      try {
        value = JSON.parse(value);
      } catch {
        return null;
      }
    }
    if (!validField(key, value)) return null;
    out[key] = value;
    rest = rest.slice(match[0].length);
    if (rest) {
      const sep = /^\s+AND\s+(?=\S)/i.exec(rest);
      if (!sep) return null;
      rest = rest.slice(sep[0].length);
    }
  }
  return (out.host && out.exact_host) || (out.status_code && out.status_class)
    ? null
    : out;
}

export function validField(key: Field, value: string) {
  if (
    !value ||
    value.trim() !== value ||
    value.length > 1024 ||
    /[\r\n\t]/.test(value)
  )
    return false;
  if (key === 'site_route_id')
    return (
      /^(0|[1-9]\d{0,18})$/.test(value) &&
      (value.length < 19 || value <= '9223372036854775807')
    );
  if (options[key]) return options[key]?.includes(value);
  if (key === 'request_id' || key === 'event_id')
    return /^[0-9a-f]{32}$/.test(value) && !/^0+$/.test(value);
  if (key === 'status_code') return /^[1-5]\d\d$/.test(value);
  if (key === 'rule_id')
    return /^[1-9]\d{0,9}$/.test(value) && Number(value) <= 4294967295;
  if (key === 'path') return !/[?#]/.test(value);
  return true;
}

export function expression(clauses: Clauses) {
  return fields
    .flatMap((key) => {
      const v = clauses[key];
      if (!v) return [];
      const value = /[\s"\\]/.test(v) ? JSON.stringify(v) : v;
      return [key + ':' + value];
    })
    .join(' AND ');
}

export function assignClause(clauses: Clauses, key: Field, value: string) {
  const out = { ...clauses };
  if (value && key === 'host') delete out.exact_host;
  if (value && key === 'exact_host') delete out.host;
  if (value && key === 'status_code') delete out.status_class;
  if (value && key === 'status_class') delete out.status_code;
  if (value) out[key] = value;
  else delete out[key];
  return out;
}

export function openRequestWindow(hours: number, now = Date.now()) {
  return {
    since: new Date(now - hours * 3600000).toISOString(),
    until: new Date(now).toISOString(),
    hours,
  };
}

export function initialRequestSearch(input: string) {
  const params = new URLSearchParams(input);
  const clauses: Clauses = {};
  for (const key of fields)
    if (params.has(key)) clauses[key] = params.get(key) ?? '';
  const since = params.get('since') || '';
  const until = params.get('until') || '';
  const window =
    since || until ? { since, until, hours: 0 } : openRequestWindow(1);
  const valid =
    !(clauses.host && clauses.exact_host) &&
    !(clauses.status_code && clauses.status_class) &&
    !fields.some(
      (key) => key in clauses && !validField(key, clauses[key] ?? ''),
    ) &&
    (window.hours !== 0 ||
      (micros(until) > micros(since) &&
        micros(until) - micros(since) <= 31 * 86400000000));
  return { clauses, window, valid };
}
export function requestQuery(
  clauses: Clauses,
  window: ReturnType<typeof openRequestWindow>,
  page: number,
): RequestFilters {
  const {
    status_code,
    status_class,
    rule_id,
    waf_action,
    detail_state,
    ...other
  } = clauses;
  const exact = Boolean(
    (clauses.request_id || clauses.event_id) &&
      !rule_id &&
      detail_state !== 'available' &&
      window.hours > 0,
  );
  return {
    ...other,
    ...(exact ? {} : { since: window.since, until: window.until }),
    ...(status_code ? { status_code: Number(status_code) } : {}),
    ...(status_class
      ? { status_class: status_class as RequestFilters['status_class'] }
      : {}),
    ...(rule_id ? { rule_id: Number(rule_id) } : {}),
    ...(waf_action
      ? { waf_action: waf_action as RequestFilters['waf_action'] }
      : {}),
    ...(detail_state
      ? { detail_state: detail_state as RequestFilters['detail_state'] }
      : {}),
    p: page,
    page_size: 50,
  };
}
