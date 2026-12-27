'use client';

import { useTranslations } from 'next-intl';
import { useState } from 'react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import type {
  NodeFleetRow,
  NodeFleetThresholds,
  NodeFleetUptimeSegment,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  formatNumber,
  formatPercentValue,
  requestHealthColors,
} from './fleet-utils';

type Traffic = NodeFleetRow['uptime_traffic'];

const segmentLabels = {
  online: 'segmentOnline',
  warning: 'segmentWarning',
  offline: 'segmentOffline',
  quarantined: 'segmentQuarantined',
  untracked: 'segmentUntracked',
} as const;

function segmentClass(
  segment: NodeFleetUptimeSegment,
  point: NonNullable<Traffic>[number] | undefined,
  thresholds: NodeFleetThresholds,
) {
  if (segment === 'offline') return 'h-1.5 bg-muted-foreground/55';
  if (segment === 'quarantined') return 'h-1.5 bg-muted-foreground/25';
  if (segment === 'untracked') return 'h-1.5 bg-muted';
  const success = point?.request_count
    ? (100 * (point.request_count - point.status_5xx_count)) /
      point.request_count
    : 100;
  return requestHealthColors(success, thresholds).bar;
}

export function FleetUptimeStrip({
  periods,
  segments,
  traffic,
  thresholds,
}: {
  periods: string[];
  segments: NodeFleetUptimeSegment[];
  traffic: Traffic;
  thresholds: NodeFleetThresholds;
}) {
  const t = useTranslations('nodeObservability.table');
  const [cursor, setCursor] = useState<number | null>(null);
  if (!segments.length) return null;
  const last = segments.length - 1;
  const active = Math.min(cursor ?? last, last);
  const point = traffic?.[active];

  return (
    <Tooltip
      onOpenChange={(open) => {
        if (!open) setCursor(null);
      }}
    >
      <TooltipTrigger asChild>
        <div
          role='group'
          tabIndex={0}
          aria-label={t('timeline')}
          data-testid='uptime-strip'
          className='flex h-3 items-center gap-0.5 rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring'
          onKeyDown={(event) => {
            if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
            event.preventDefault();
            const next = active + (event.key === 'ArrowLeft' ? -1 : 1);
            setCursor(Math.max(0, Math.min(last, next)));
          }}
        >
          {segments.map((segment, i) => (
            <span
              key={periods[i] ?? i}
              onPointerEnter={() => setCursor(i)}
              className='flex h-full min-w-[2px] flex-1 items-center'
            >
              <span
                className={cn(
                  'w-full rounded-[2px]',
                  segmentClass(segment, traffic?.[i], thresholds),
                  cursor !== null && i === active && 'ring-1 ring-foreground',
                )}
              />
            </span>
          ))}
        </div>
      </TooltipTrigger>
      <TooltipContent
        data-testid='uptime-detail'
        side='bottom'
        sideOffset={5}
        className='text-xs tabular-nums'
      >
        <div>{periods[active]}</div>
        <div aria-live='polite'>
          {t(segmentLabels[segments[active]])}
          {point && (
            <span className='ms-2'>
              {point.request_count > 0
                ? t('segmentErrors', {
                    rate: formatPercentValue(
                      (100 * point.status_5xx_count) / point.request_count,
                    ),
                    errors: formatNumber(point.status_5xx_count),
                    requests: formatNumber(point.request_count),
                  })
                : t('noTraffic')}
            </span>
          )}
        </div>
      </TooltipContent>
    </Tooltip>
  );
}
