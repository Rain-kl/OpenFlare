'use client';

import Link from 'next/link';
import { ChevronRight } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import {
  EmptyInline,
  KeyValueGrid,
  TemporalEvidence,
} from '@/components/common';
import type { RequestSummary } from '@/lib/services/openflare';
import { resolveWAFNodeTitle } from '@/lib/utils/waf-node';
import { RequestIdentifier } from './request-identifier';

type Detection = NonNullable<RequestSummary['detections']>[number];
type Decision = NonNullable<RequestSummary['decision']>;

function DecisionSummary({ decision }: { decision: Decision }) {
  const t = useTranslations('requestDesk');
  const fmt = useFormatter();
  const action = decision.actual_action;
  return (
    <section className='grid gap-x-4 gap-y-1.5 rounded-md border border-dashed px-3 py-2 text-xs sm:grid-cols-2'>
      {decision.display_score != null && (
        <div className='flex items-baseline gap-2'>
          <span>{t('score')}</span>
          <strong className='text-sm tabular-nums text-primary'>
            {fmt.number(decision.display_score, {
              minimumFractionDigits: 1,
              maximumFractionDigits: 1,
            })}
          </strong>
        </div>
      )}
      {decision.raw_units != null && (
        <div>
          {t('raw')}:{' '}
          <span className='font-medium tabular-nums'>
            {decision.raw_units} / {decision.raw_block_boundary ?? '—'}
          </span>
        </div>
      )}
      {action && (
        <div>
          {t('actual')}:{' '}
          <span className='font-medium'>
            {t.has(`actions.${action}`) ? t(`actions.${action}`) : action}
          </span>
        </div>
      )}
      {decision.score_complete === false && (
        <div className='text-muted-foreground'>{t('incomplete')}</div>
      )}
      {!!decision.family_contributions?.length && (
        <ul className='flex min-w-0 flex-wrap gap-x-4 gap-y-1 border-t border-dashed pt-1.5 sm:col-span-2'>
          {decision.family_contributions.map(({ family_id, units }) => (
            <li key={family_id} className='inline-flex gap-1.5'>
              <span>
                {t.has(`families.${family_id}`)
                  ? t(`families.${family_id}`)
                  : family_id}
              </span>
              <span className='font-medium tabular-nums'>
                {units >= 0 ? '+' : ''}
                {units}
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function DetectionRow({ event, number }: { event: Detection; number: number }) {
  const t = useTranslations('requestDesk'),
    logs = useTranslations('attackLogs'),
    protection = useTranslations('attackProtection'),
    rt = useTranslations('runtime');
  const id = event.rule_id;
  const nodeTitle = resolveWAFNodeTitle(
    { type: event.flow_node_type, label: event.flow_node_name },
    rt,
  );
  const flowTitle = event.flow_name?.trim();
  const title =
    id && logs.has(`rules.${id}`)
      ? logs(`rules.${id}`)
      : nodeTitle
        ? `${t('event', { number })} · ${nodeTitle}`
        : t('event', { number });
  const reason =
    event.reason && logs.has(`reasons.${event.reason}`)
      ? logs(`reasons.${event.reason}`)
      : event.reason;
  const level =
    event.rule_level && protection.has(`levels.${event.rule_level}`)
      ? protection(`levels.${event.rule_level}`)
      : event.rule_level;
  const rawFlowNode = [event.flow_id, event.flow_node_id]
    .filter(Boolean)
    .join(' / ');
  const hasResolvedFlowOrNode = Boolean(flowTitle || nodeTitle);
  const showRawFlowNode = Boolean(
    rawFlowNode &&
      ((flowTitle && flowTitle !== event.flow_id) ||
        (nodeTitle && nodeTitle !== event.flow_node_id)),
  );
  const flowDisplay = flowTitle ? (
    event.flow_id ? (
      <Link
        href={'/waf/rules/editor?id=' + event.flow_id}
        data-testid={`detection-flow-link-${event.event_id}`}
        className='text-primary hover:underline'
      >
        {flowTitle}
      </Link>
    ) : (
      flowTitle
    )
  ) : (
    event.flow_id
  );
  const nodeDisplay = nodeTitle || event.flow_node_id;
  const groupTitle = event.attack_group_name?.trim();
  return (
    <details
      className='group/event'
      data-testid={`detection-item-${event.event_id}`}
    >
      <summary
        data-testid={`detection-summary-${event.event_id}`}
        className='grid min-h-9 cursor-pointer list-none grid-cols-[1rem_minmax(0,1fr)] items-baseline gap-x-2 rounded-sm px-1 py-1.5 text-xs hover:bg-muted/50 focus-visible:outline-2 focus-visible:outline-ring sm:grid-cols-[1rem_minmax(0,3fr)_minmax(0,2fr)] [&::-webkit-details-marker]:hidden'
      >
        <ChevronRight
          aria-hidden
          className='size-3.5 self-center text-muted-foreground group-open/event:rotate-90'
        />
        <span className='min-w-0 font-medium'>
          {id != null && (
            <code className='mr-2 font-normal text-muted-foreground'>{id}</code>
          )}
          {title}
        </span>
        <span className='col-start-2 text-muted-foreground sm:col-start-3'>
          {reason || '—'}
        </span>
      </summary>
      <KeyValueGrid
        columns={2}
        dashed={false}
        compact
        className='mx-1 mb-2 sm:ml-7'
        items={[
          {
            label: t('event_id'),
            value: <RequestIdentifier value={event.event_id} />,
          },
          {
            label: t('rule_id'),
            value:
              [id, level].filter((n) => n != null && n !== '').join(' · ') ||
              '—',
          },
          {
            label: t('flow'),
            value: hasResolvedFlowOrNode ? (
              <span
                className='flex flex-wrap items-baseline gap-x-2 gap-y-0.5'
                data-testid={`detection-flow-${event.event_id}`}
              >
                <span>
                  {flowDisplay}
                  {flowDisplay && nodeDisplay ? ' / ' : null}
                  {nodeDisplay}
                </span>
                {showRawFlowNode && (
                  <span className='font-mono text-[11px] font-normal text-muted-foreground'>
                    ({rawFlowNode})
                  </span>
                )}
              </span>
            ) : (
              rawFlowNode || '—'
            ),
            mono: !hasResolvedFlowOrNode,
          },
          {
            label: t('group'),
            value: groupTitle ? (
              <span className='flex flex-wrap items-baseline gap-x-2 gap-y-0.5'>
                <span>{groupTitle}</span>
                {event.attack_group_id &&
                  groupTitle !== event.attack_group_id && (
                    <span className='font-mono text-[11px] font-normal text-muted-foreground'>
                      ({event.attack_group_id})
                    </span>
                  )}
              </span>
            ) : (
              event.attack_group_id || '—'
            ),
            mono: !groupTitle,
          },
        ]}
      />
    </details>
  );
}

export function RequestSecurity({
  item,
  until,
}: {
  item: RequestSummary;
  until?: string;
}) {
  const t = useTranslations('requestDesk');
  return (
    <div className='flex min-w-0 flex-col gap-2 text-sm'>
      {item.decision && <DecisionSummary decision={item.decision} />}
      <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
        <span className='text-xs font-medium'>
          {t('detections', { n: item.detection_count })}
        </span>
        {item.detections_truncated && (
          <span className='text-xs text-muted-foreground'>
            {t('truncated')}
          </span>
        )}
      </div>
      {!item.detections?.length ? (
        <EmptyInline message={t('noEvidence')} />
      ) : (
        <div className='divide-y divide-dashed border-y border-dashed'>
          {item.detections.map((event, index) => (
            <DetectionRow
              key={event.event_id}
              event={event}
              number={index + 1}
            />
          ))}
        </div>
      )}
      {item.request_id && item.host && item.remote_addr && (
        <TemporalEvidence
          filters={{
            remote_addr: item.remote_addr,
            site_route_id: item.site_route_id || '0',
            exact_host: item.host,
            request_id: item.request_id,
            until,
          }}
        />
      )}
    </div>
  );
}
