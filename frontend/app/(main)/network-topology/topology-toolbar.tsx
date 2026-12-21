import { Activity, Layers, SlidersHorizontal } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { SearchInput } from '@/components/common';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { nodeKinds } from './topology-display';
import { graphModes, type GraphMode } from './topology-layout';

export function TopologyToolbar({
  graph,
  search,
  kind,
  linkStatus,
  mode,
  showLatency,
  onSearch,
  onKind,
  onStatus,
  onReset,
  onMode,
  onToggleLatency,
}: {
  graph: boolean;
  search: string;
  kind: string;
  linkStatus: string;
  mode: GraphMode;
  showLatency: boolean;
  onSearch: (value: string) => void;
  onKind: (value: string) => void;
  onStatus: (value: string) => void;
  onReset: () => void;
  onMode: (mode: GraphMode) => void;
  onToggleLatency: () => void;
}) {
  const t = useTranslations('networkTopology');
  const controls = (
    <div className='pointer-events-auto flex min-w-0 items-center rounded-lg border border-dashed bg-card p-1'>
      <SearchInput
        value={search}
        onValueChange={onSearch}
        aria-label={t('search')}
        placeholder={t('search')}
        containerClassName='min-w-0 sm:w-52'
        className='h-8 border-none bg-transparent shadow-none'
        data-testid='topology-search'
      />
      <Popover>
        <PopoverTrigger asChild>
          <Button
            variant='ghost'
            size='icon-sm'
            aria-label={t('filters')}
            title={t('filters')}
            className={cn(
              (kind !== 'all' || linkStatus !== 'all') &&
                'bg-primary/10 text-primary',
            )}
          >
            <SlidersHorizontal />
          </Button>
        </PopoverTrigger>
        <PopoverContent align='start' className='grid gap-2 text-sm'>
          <span>{t('filterKind')}</span>
          <Select value={kind} onValueChange={onKind}>
            <SelectTrigger aria-label={t('filterKind')} className='w-full'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value='all'>{t('allNodes')}</SelectItem>
              {nodeKinds.map((k) => (
                <SelectItem key={k} value={k}>
                  {t(`kind.${k}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <span>{t('filterStatus')}</span>
          <Select value={linkStatus} onValueChange={onStatus}>
            <SelectTrigger aria-label={t('filterStatus')} className='w-full'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value='all'>{t('allLinks')}</SelectItem>
              {(['connected', 'candidate', 'stale', 'failed'] as const).map(
                (s) => (
                  <SelectItem key={s} value={s}>
                    {t(`status.${s}`)}
                  </SelectItem>
                ),
              )}
              <SelectItem value='heartbeat'>{t('heartbeat')}</SelectItem>
              <SelectItem value='unverifiedLinks'>
                {t('unverifiedLinks')}
              </SelectItem>
            </SelectContent>
          </Select>
          <Button variant='ghost' size='sm' onClick={onReset}>
            {t('resetFilters')}
          </Button>
        </PopoverContent>
      </Popover>
    </div>
  );
  if (!graph) return controls;
  return (
    <div className='pointer-events-none absolute inset-x-3 top-3 z-10 flex justify-between gap-2'>
      {controls}
      <div className='pointer-events-auto flex shrink-0 items-center gap-1 rounded-lg border border-dashed bg-card p-1'>
        <Select value={mode} onValueChange={(v) => onMode(v as GraphMode)}>
          <SelectTrigger
            className='gap-1 border-0 px-2 shadow-none'
            aria-label={t('mode')}
          >
            <Layers />
            <span className='hidden sm:inline'>{t(`modes.${mode}`)}</span>
          </SelectTrigger>
          <SelectContent align='end'>
            {graphModes.map((m) => (
              <SelectItem key={m} value={m}>
                {t(`modes.${m}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          size='sm'
          variant='ghost'
          aria-pressed={showLatency}
          title={t('rtt')}
          aria-label={t('rtt')}
          className='aria-pressed:bg-primary/10 aria-pressed:text-primary'
          onClick={onToggleLatency}
        >
          <Activity />
          <span className='hidden sm:inline'>{t('latency')}</span>
        </Button>
      </div>
    </div>
  );
}
