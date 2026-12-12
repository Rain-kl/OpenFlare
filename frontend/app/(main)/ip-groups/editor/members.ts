import { isAddressOrCIDR } from '@/lib/utils/ip-profile';

// Match netip.Prefix.Masked before deduplication. Use the browser's IPv6
// serializer for compressed notation instead of implementing another parser.
function normalizeMember(item: string) {
  const [ip, mask] = item.split('/');
  const v6 = ip.includes(':');
  const width = v6 ? 16 : 8;
  const radix = v6 ? 16 : 10;
  let parts = ip.split('.');
  if (v6) {
    const host = new URL('http://[' + ip + ']').hostname.slice(1, -1);
    const [left, right] = host.split('::');
    const head = left ? left.split(':') : [];
    const tail = right ? right.split(':') : [];
    parts = [
      ...head,
      ...Array(8 - head.length - tail.length).fill('0'),
      ...tail,
    ];
  }
  const words = parts.map((part, index) => {
    const hostBits =
      mask === undefined
        ? 0
        : Math.min(width, Math.max(0, (index + 1) * width - Number(mask)));
    return (Number.parseInt(part, radix) >> hostBits) << hostBits;
  });
  let address = words.join('.');
  if (v6) {
    const hex = words.map((n) => n.toString(16)).join(':');
    address = new URL('http://[' + hex + ']').hostname.slice(1, -1);
    if (words[5] === 0xffff && words.slice(0, 5).every((n) => n === 0)) {
      address =
        '::ffff:' +
        words
          .slice(6)
          .flatMap((n) => [n >> 8, n & 255])
          .join('.');
    }
  }
  return mask === undefined ? address : address + '/' + mask;
}

export function splitMembers(raw: string, existing: string[] = []) {
  if (!raw.trim()) return { rows: existing, invalid: [] as string[] };
  const rows = new Set(existing);
  const invalid = new Set<string>();
  for (const item of raw.split(/[\s,;]+/)) {
    if (!item) continue;
    if (isAddressOrCIDR(item)) rows.add(normalizeMember(item));
    else invalid.add(item);
  }
  return { rows: [...rows], invalid: [...invalid] };
}

// IPv4 prefixes can overlap. Count the union of the half-open ranges;
// IPv6 entries are reported separately, never rounded to a JS number.
export function memberCoverage(items: string[]) {
  const ranges: [number, number][] = [];
  let ipv6 = 0;
  for (const item of items) {
    if (item.includes(':')) {
      ipv6++;
      continue;
    }
    const [ip, mask = '32'] = item.split('/');
    const n = ip.split('.').reduce((a, b) => a * 256 + Number(b), 0);
    const size = 2 ** (32 - Number(mask));
    const low = Math.floor(n / size) * size;
    ranges.push([low, low + size]);
  }
  ranges.sort((a, b) => a[0] - b[0]);
  let ipv4 = 0;
  let end = 0;
  for (const [lo, hi] of ranges) {
    ipv4 += Math.max(0, hi - Math.max(lo, end));
    end = Math.max(hi, end);
  }
  return { ipv4, ipv6 };
}
