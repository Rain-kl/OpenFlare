'use client';

import { useState, Suspense } from 'react';
import { useSearchParams } from 'next/navigation';
import { RequireAdminAuth } from '@/components/auth/require-auth';
import Link from 'next/link';
import { useInfiniteQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { Fingerprint, Download, RefreshCw, ShieldPlus } from 'lucide-react';
import {
  PageContainer,
  PageHeader,
  SearchInput,
  ErrorInline,
  LoadingStateWithBorder,
  EmptyInline,
  IPGroupQuickAddBody,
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
import {
  validProfileSearch,
  exportProfilePage,
  requestHref,
  type ProfileScope,
} from './components/profile-scope';

function ProfileDetail({ scope }: { scope: ProfileScope }) {
  const t = useTranslations('ipProfiles');
  const [quickAddOpen, setQuickAddOpen] = useState(false);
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
        {valid && (
          <Button
            type='button'
            size='sm'
            variant='outline'
            aria-expanded={quickAddOpen}
            aria-controls='ip-profile-quick-add-panel'
            data-testid='ip-profile-quick-add-toggle'
            onClick={() => setQuickAddOpen((open) => !open)}
          >
            <ShieldPlus className='size-3.5' />
            {t('quickAdd')}
          </Button>
        )}
        <Button size='sm' variant='outline' asChild>
          <Link href='/ip-groups'>{t('groups')}</Link>
        </Button>
      </div>
      {valid && quickAddOpen && (
        <section
          id='ip-profile-quick-add-panel'
          data-testid='ip-profile-quick-add-panel'
          aria-label={t('quickAdd')}
          className='mt-3 rounded-lg border border-dashed p-3'
        >
          <IPGroupQuickAddBody
            key={scope.row.remote_addr}
            ip={scope.row.remote_addr}
            enabled={quickAddOpen}
          />
        </section>
      )}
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
    page_size: 50,
  });
  const [generation, setGeneration] = useState(0);
  const [selected, setSelected] = useState('');
  const valid = validProfileSearch(params.remote_addr ?? '');
  const [visiblePage, setVisiblePage] = useState(0);
  const result = useInfiniteQuery({
    queryKey: ['openflare', 'access-logs', 'ip-profiles', params, generation],
    initialPageParam: { p: 0, until: params.until },
    queryFn: ({ pageParam }) =>
      AccessLogService.ipProfiles({ ...params, ...pageParam }),
    getNextPageParam: (last) =>
      last.has_more && last.items.length && last.page < 10000
        ? { p: last.page + 1, until: last.until }
        : undefined,
    enabled: valid,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const pages = result.data?.pages;
  const data = pages?.[0];
  const exportPage = pages?.[visiblePage];
  const current =
    pages
      ?.map((p) => p.items.find((r) => r.remote_addr === selected))
      .find(Boolean) ??
    (!mobile
      ? (data?.items.find((r) => r.remote_addr === params.remote_addr) ??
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
    setVisiblePage(0);
    setParams({ ...params, until: undefined, ...changes });
    setGeneration((n) => n + 1);
  }
  return (
    <PageContainer fillViewport className='gap-3 sm:gap-4'>
      <PageHeader
        icon={Fingerprint}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              disabled={!exportPage?.items.length}
              title={t('exportScope')}
              onClick={() =>
                exportPage &&
                exportProfilePage(exportPage, {
                  ...params,
                  p: exportPage.page,
                  until: visiblePage === 0 ? params.until : exportPage.until,
                })
              }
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
      {!valid ? (
        <ErrorInline message={t('invalid')} />
      ) : result.isPending ? (
        <LoadingStateWithBorder title={td('loading')} />
      ) : result.error && !data ? (
        <ErrorInline
          message={t('failed')}
          onRetry={() => void result.refetch()}
        />
      ) : (
        data &&
        pages &&
        (!data.items.length && data.page === 0 ? (
          <EmptyInline
            message={
              params.remote_addr || params.waf_action
                ? t('noMatch')
                : t('empty')
            }
          />
        ) : (
          <div className='grid flex-1 min-h-0 min-w-0 grid-rows-[minmax(0,1fr)] gap-4 md:grid-cols-[minmax(0,1fr)_clamp(16rem,30%,24rem)]'>
            <ProfileList
              pages={pages}
              active={current?.remote_addr}
              select={setSelected}
              onVisiblePage={setVisiblePage}
              more={result.hasNextPage}
              loading={result.isFetchingNextPage}
              failed={result.isFetchNextPageError}
              load={() => void result.fetchNextPage({ cancelRefetch: false })}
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
                <aside className='min-h-0 min-w-0 overflow-y-auto overscroll-contain rounded-lg border border-dashed p-3 lg:p-4'>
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
