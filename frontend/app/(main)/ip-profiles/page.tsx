'use client';

import { useState, Suspense } from 'react';
import { useSearchParams } from 'next/navigation';
import { RequireAdminAuth } from '@/components/auth/require-auth';
import Link from 'next/link';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { Fingerprint, Download, RefreshCw } from 'lucide-react';
import {
  PageContainer,
  PageHeader,
  SearchInput,
  ErrorInline,
  LoadingStateWithBorder,
  EmptyInline,
} from '@/components/common';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectGroup,
  SelectItem,
} from '@/components/ui/select';
import {
  Sheet,
  SheetHeader,
  SheetTitle,
  SheetContent,
} from '@/components/ui/sheet';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { useIsMobile } from '@/hooks/use-mobile';
import {
  AccessLogService,
  type IPProfileFilters,
} from '@/lib/services/openflare';
import { ProfileList } from './components/profile-list';
import { RiskTab } from './components/risk-tab';
import { TrafficTab } from './components/traffic-tab';
import { addressBits } from '@/lib/utils/ip-profile';
import { formatDateTime } from '@/lib/utils';
import {
  validProfileSearch,
  exportProfilePage,
  requestHref,
  type ProfileScope,
} from './components/profile-scope';

function ProfileDetail({ scope }: { scope: ProfileScope }) {
  const t = useTranslations('ipProfiles');
  const valid = addressBits(scope.row.remote_addr) > 0;
  return (
    <Tabs defaultValue='risk'>
      <TabsList variant='line' className='w-full'>
        <TabsTrigger value='risk'>{t('portrait')}</TabsTrigger>
        <TabsTrigger value='stats' disabled={!valid}>
          {t('stats')}
        </TabsTrigger>
      </TabsList>
      <h2 className='font-mono text-lg tracking-tight tabular-nums break-all mt-3'>
        {scope.row.remote_addr}
      </h2>
      {!!scope.row.groups?.length && (
        <div className='my-2 flex flex-wrap items-center gap-1.5'>
          <span className='text-xs text-muted-foreground'>
            {t('currentGroups')}
          </span>
          {scope.row.groups.map((group) => (
            <Badge
              key={group.id}
              variant='neutral'
              className='max-w-full whitespace-normal break-all'
              asChild
            >
              <Link href={'/ip-groups/detail?id=' + group.id}>
                {group.name}
              </Link>
            </Badge>
          ))}
        </div>
      )}
      <TabsContent value='risk'>
        {valid ? (
          <RiskTab scope={scope} />
        ) : (
          <EmptyInline message={t('history')} />
        )}
      </TabsContent>
      <TabsContent value='stats'>
        {valid && <TrafficTab scope={scope} />}
      </TabsContent>
      <div className='mt-4 flex gap-2 flex-wrap border-t border-dashed pt-3'>
        {valid && (
          <Button size='sm' asChild>
            <Link href={requestHref(scope)}>{t('requests')}</Link>
          </Button>
        )}
        <Button size='sm' variant='outline' asChild>
          <Link href='/ip-groups'>{t('groups')}</Link>
        </Button>
      </div>
    </Tabs>
  );
}

function Profiles({
  initial,
  cutoff,
  hours,
}: {
  initial: string;
  cutoff?: string;
  hours: number;
}) {
  const t = useTranslations('ipProfiles');
  const td = useTranslations('requestDesk');
  const mobile = useIsMobile();
  const [draft, setDraft] = useState(initial);
  const [params, setParams] = useState<IPProfileFilters>({
    remote_addr: initial || undefined,
    until: cutoff,
    hours,
    p: 0,
    page_size: 10,
  });
  const [generation, setGeneration] = useState(0);
  const [selected, setSelected] = useState('');
  const valid = validProfileSearch(params.remote_addr ?? '');
  const result = useQuery({
    queryKey: ['openflare', 'access-logs', 'ip-profiles', params, generation],
    queryFn: () => AccessLogService.ipProfiles(params),
    enabled: valid,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const data = result.data;
  const current =
    data?.items.find((row) => row.remote_addr === selected) ??
    (!mobile
      ? (data?.items.find((row) => row.remote_addr === params.remote_addr) ??
        data?.items[0])
      : undefined);
  const active =
    current && data ? (
      <ProfileDetail
        scope={{
          row: current,
          since: data.since,
          until: data.until,
          hours: params.hours ?? 24,
          action: params.waf_action,
        }}
      />
    ) : null;
  function apply(changes: IPProfileFilters) {
    setSelected('');
    setParams({ ...params, p: 0, until: undefined, ...changes });
    setGeneration((n) => n + 1);
  }
  return (
    <PageContainer>
      <PageHeader
        icon={Fingerprint}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              disabled={!data?.items.length || !!result.error}
              onClick={() => data && exportProfilePage(data, params)}
            >
              <Download className='size-4' />
              {t('export')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={result.isFetching || !valid}
              onClick={() => apply({})}
            >
              <RefreshCw className='size-4' />
              {td('refresh')}
            </Button>
          </>
        }
      />
      <div className='flex flex-wrap items-center gap-2'>
        <form
          className='min-w-0 w-full sm:w-auto sm:flex-1 flex gap-2'
          onSubmit={(e) => {
            e.preventDefault();
            apply({ remote_addr: draft.trim() || undefined });
          }}
        >
          <SearchInput
            containerClassName='sm:w-auto flex-1 min-w-0'
            maxLength={64}
            aria-label={t('search')}
            value={draft}
            onValueChange={setDraft}
            onClear={() => apply({ remote_addr: undefined })}
            placeholder={t('search')}
          />
          <Button type='submit' variant='outline'>
            {t('submit')}
          </Button>
        </form>
        <Select
          value={String(params.hours)}
          onValueChange={(v) => apply({ hours: Number(v) })}
        >
          <SelectTrigger aria-label={td('time')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {[1, 6, 24, 168, 720].map((n) => (
                <SelectItem key={n} value={String(n)}>
                  {n <= 24 ? td('hours', { n }) : t('days', { n: n / 24 })}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        <Select
          value={params.waf_action ?? 'any'}
          onValueChange={(v) =>
            apply({
              waf_action:
                v === 'any' ? undefined : (v as IPProfileFilters['waf_action']),
            })
          }
        >
          <SelectTrigger aria-label={td('waf_action')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem value='any'>{t('scope')}</SelectItem>
              {(['all', 'blocked', 'observed'] as const).map((k) => (
                <SelectItem key={k} value={k}>
                  {td(k)}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      </div>
      {data && !result.error && (
        <p className='text-xs text-muted-foreground tabular-nums'>
          <time dateTime={data.since} title={data.since}>
            {formatDateTime(data.since)}
          </time>{' '}
          –{' '}
          <time dateTime={data.until} title={data.until}>
            {formatDateTime(data.until)}
          </time>
        </p>
      )}
      {!valid ? (
        <ErrorInline message={t('invalid')} />
      ) : result.isPending ? (
        <LoadingStateWithBorder title={td('loading')} />
      ) : result.error ? (
        <ErrorInline
          message={t('failed')}
          onRetry={() => void result.refetch()}
        />
      ) : (
        data &&
        (!data.items.length && data.page === 0 ? (
          <EmptyInline
            message={
              params.remote_addr || params.waf_action
                ? t('noMatch')
                : t('empty')
            }
          />
        ) : (
          <div className='grid items-start gap-4 min-w-0 md:grid-cols-[minmax(0,3fr)_minmax(18rem,2fr)]'>
            <ProfileList
              data={data}
              active={current?.remote_addr}
              select={setSelected}
              change={(p) => apply({ p, until: data.until })}
            />
            {mobile ? (
              <Sheet
                open={!!active}
                onOpenChange={(v) => {
                  if (!v) setSelected('');
                }}
              >
                <SheetContent className='overflow-y-auto'>
                  <SheetHeader>
                    <SheetTitle>{t('title')}</SheetTitle>
                  </SheetHeader>
                  <div className='px-4 pb-4'>{active}</div>
                </SheetContent>
              </Sheet>
            ) : (
              active && (
                <aside className='min-w-0 rounded-lg border border-dashed p-4 md:sticky md:top-3 max-h-[82dvh] overflow-y-auto'>
                  {active}
                </aside>
              )
            )}
          </div>
        ))
      )}
    </PageContainer>
  );
}
function FromSearch() {
  const query = useSearchParams();
  const ip = query.get('remote_addr') ?? '';
  return (
    <Profiles
      initial={ip}
      hours={query.get('hours') === '720' ? 720 : 24}
      cutoff={query.get('until') || undefined}
      key={query.toString()}
    />
  );
}
export default function IPProfilesPage() {
  const t = useTranslations('requestDesk');
  return (
    <RequireAdminAuth>
      <Suspense fallback={<LoadingStateWithBorder title={t('loading')} />}>
        <FromSearch />
      </Suspense>
    </RequireAdminAuth>
  );
}
