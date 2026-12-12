// Date.parse drops sub-millisecond precision. Preserve microseconds for
// single-request time spans and exact comparisons at incident boundaries.
export function requestMicros(value: string) {
  const suffix = /\.(\d{1,9})(?:Z|[+-]\d{2}:\d{2})$/.exec(value)?.[1] ?? '';
  return Date.parse(value) * 1000 + Number(suffix.padEnd(6, '0').slice(3, 6));
}
