import { useTranslations } from 'next-intl';

import { DataTableFrame, EmptyStateWithBorder } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

import {
  TopologyAccess,
  topologyPath,
  topologyProtocol,
  topologyRtt,
  TopologyStatus,
} from './topology-display';

export function TopologyNodeTable({
  items,
  selectedId,
  onSelect,
}: {
  items: TopologyNode[];
  selectedId?: string;
  onSelect: (id: string) => void;
}) {
  const t = useTranslations('networkTopology');
  return (
    <DataTableFrame>
      <Table aria-label={t('list')}>
        <TableHeader>
          <TableRow>
            <TableHead>{t('node')}</TableHead>
            <TableHead>{t('filterKind')}</TableHead>
            <TableHead>{t('nodeState')}</TableHead>
            <TableHead>{t('accessPath')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {items.map((item) => (
            <TableRow
              key={item.id}
              data-state={item.id === selectedId ? 'selected' : undefined}
            >
              <TableCell>
                <Button
                  variant='link'
                  size='sm'
                  className='h-auto p-0'
                  onClick={() => onSelect(item.id)}
                >
                  {item.name}
                </Button>
              </TableCell>
              <TableCell>{t(`kind.${item.kind}`)}</TableCell>
              <TableCell>
                <TopologyStatus status={item.status} />
              </TableCell>
              <TableCell>
                {item.access ? <TopologyAccess access={item.access} /> : '—'}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </DataTableFrame>
  );
}

export function TopologyLinkTable({
  links,
  names,
  selectedId,
  onSelect,
}: {
  links: TopologyLink[];
  names: ReadonlyMap<string, string>;
  selectedId?: string;
  onSelect: (id: string) => void;
}) {
  const t = useTranslations('networkTopology');
  if (!links.length)
    return <EmptyStateWithBorder compact description={t('noLinks')} />;
  return (
    <DataTableFrame>
      <Table aria-label={t('links')}>
        <TableHeader>
          <TableRow>
            <TableHead>{t('path')}</TableHead>
            <TableHead>{t('protocol')}</TableHead>
            <TableHead>{t('linkStatus')}</TableHead>
            <TableHead className='text-right'>{t('rtt')}</TableHead>
            <TableHead className='text-right'>{t('observedAt')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {links.map((link) => (
            <TableRow
              key={link.id}
              data-state={link.id === selectedId ? 'selected' : undefined}
            >
              <TableCell>
                <Button
                  variant='link'
                  size='sm'
                  className='h-auto p-0'
                  onClick={() => onSelect(link.id)}
                >
                  {topologyPath(link, names)}
                </Button>
              </TableCell>
              <TableCell>{topologyProtocol(t, link.protocol) || '—'}</TableCell>
              <TableCell>
                <TopologyStatus status={link.status} />
              </TableCell>
              <TableCell className='text-right tabular-nums'>
                {topologyRtt(t, link.rtt_ms)}
              </TableCell>
              <TableCell className='text-right tabular-nums'>
                {link.observed_at ? (
                  <time dateTime={link.observed_at}>
                    {formatDateTime(link.observed_at)}
                  </time>
                ) : (
                  '—'
                )}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </DataTableFrame>
  );
}
