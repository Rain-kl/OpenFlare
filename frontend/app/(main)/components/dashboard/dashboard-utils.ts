export {
  calculateNiceAxisMax,
  formatBytes,
  formatBytesPerSecond,
  formatCompactNumber,
  formatPercent,
} from '@/lib/utils/metrics';

export type DashboardRangeHours = 24 | 72 | 168;

export const DASHBOARD_RANGE_OPTIONS: readonly DashboardRangeHours[] = [
  24, 72, 168,
];

export function dashboardRangeKey(
  hours: DashboardRangeHours,
): 'h24' | 'h72' | 'h168' {
  if (hours === 72) return 'h72';
  if (hours === 168) return 'h168';
  return 'h24';
}

export function formatTrendHour(value: string, hours = 24) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return '—';
  }
  const hour = date.getHours().toString().padStart(2, '0');
  if (hours <= 24) {
    return `${hour}:00`;
  }
  const month = (date.getMonth() + 1).toString().padStart(2, '0');
  const day = date.getDate().toString().padStart(2, '0');
  return `${month}/${day} ${hour}:00`;
}
