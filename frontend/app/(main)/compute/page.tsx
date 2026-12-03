'use client';

import { useDeferredValue, useState } from 'react';
import Link from 'next/link';
import { useRouter } from 'next/navigation';
import {
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query';
import {
  ChartNoAxesColumnIncreasing,
  Cpu,
  Layers,
  Plus,
  RefreshCw,
  ScrollText,
  Settings2,
} from 'lucide-react';
import { useFormatter, useNow, useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SearchInput,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Field, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  ComputeService,
  computePageSize,
  computeProjectKey,
  computeProjectsKey,
  type ComputeProjectList,
} from '@/lib/services/openflare/compute';
import { cn, getErrorMessage } from '@/lib/utils';

export default function ComputePage() {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const format = useFormatter();
  const now = useNow({ updateInterval: 60000 });
  const router = useRouter();
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const [search, setSearch] = useState('');
  const [status, setStatus] = useState<ComputeProjectList['status']>();
  const [sort, setSort] = useState<ComputeProjectList['sort']>('updated');
  const keyword = useDeferredValue(search.trim());
  const query = useInfiniteQuery({
    queryKey: [...computeProjectsKey, { keyword, status, sort }],
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      ComputeService.listProjects({
        search: keyword,
        status,
        sort,
        offset: pageParam,
      }),
    getNextPageParam: (page, _pages, offset) =>
      page.length === computePageSize ? offset + page.length : undefined,
  });
  const projects = query.data?.pages.flat() ?? [];
  const create = useMutation({
    mutationFn: () => ComputeService.createProject(name.trim()),
    onSuccess: (project) => {
      client.setQueryData(computeProjectKey(project.id), project);
      void client.invalidateQueries({
        queryKey: computeProjectsKey,
      });
      router.push(`/compute/detail?id=${project.id}`);
    },
  });

  return (
    <PageContainer compact className='gap-4'>
      <PageHeader
        icon={Cpu}
        title={t('applicationManagement')}
        actions={
          <Button
            size='sm'
            onClick={() => {
              create.reset();
              setName('');
              setOpen(true);
            }}
          >
            <Plus data-icon='inline-start' />
            {t('create')}
          </Button>
        }
      />
      <div className='flex flex-wrap items-center gap-2 rounded-lg border border-dashed bg-muted/25 p-2'>
        <SearchInput
          value={search}
          onValueChange={setSearch}
          maxLength={128}
          aria-label={t('searchApplications')}
          placeholder={t('searchApplications')}
          containerClassName='w-full flex-1 basis-full sm:basis-48'
        />
        <select
          className='h-9 min-w-0 flex-1 rounded-md border border-dashed bg-background px-2 text-sm sm:flex-none'
          aria-label={t('filterApplications')}
          value={status ?? ''}
          onChange={(event) =>
            setStatus(
              (event.target.value || undefined) as ComputeProjectList['status'],
            )
          }
        >
          <option value=''>{t('allApplications')}</option>
          <option value='configured'>{t('deploymentConfigured')}</option>
          <option value='stopped'>{t('stopped')}</option>
          <option value='unpublished'>{t('unpublished')}</option>
        </select>
        <select
          className='h-9 min-w-0 flex-1 rounded-md border border-dashed bg-background px-2 text-sm sm:flex-none'
          aria-label={t('sortApplications')}
          value={sort}
          onChange={(event) =>
            setSort(event.target.value as ComputeProjectList['sort'])
          }
        >
          <option value='updated'>{t('updatedApplications')}</option>
          <option value='created'>{t('newestApplications')}</option>
          <option value='name'>{t('application')}</option>
        </select>
        <Button
          variant='ghost'
          size='icon'
          aria-label={t('refreshApplications')}
          title={t('refreshApplications')}
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw
            className={cn(
              'size-4',
              query.isRefetching && 'motion-safe:animate-spin',
            )}
          />
        </Button>
      </div>
      {query.isError && (
        <ErrorInline
          message={getErrorMessage(query.error, common('loadFailed'))}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.isLoading ? (
        <LoadingStateWithBorder />
      ) : projects.length ? (
        <>
          <ul className='flex flex-col gap-3'>
            {projects.map((project) => {
              const detail = `/compute/detail?id=${project.id}`;
              const targets = project.targets ?? [];
              const versions = [
                ...new Set(targets.map(({ deployment_id }) => deployment_id)),
              ];
              const updated = new Date(project.updated_at);
              return (
                <li
                  key={project.id}
                  className='overflow-hidden rounded-lg border border-dashed'
                >
                  <div className='flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3'>
                    <Link
                      href={detail}
                      className='flex min-w-24 flex-1 items-center gap-3 rounded-sm font-semibold wrap-anywhere hover:text-primary hover:underline'
                    >
                      <Cpu
                        aria-hidden='true'
                        className='size-5 shrink-0 text-primary'
                      />
                      {project.name}
                    </Link>
                    <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
                      <StatusBadge
                        tone={
                          targets.length && !project.stopped
                            ? 'info'
                            : 'neutral'
                        }
                      >
                        {t(
                          project.stopped
                            ? 'stopped'
                            : targets.length
                              ? 'deploymentConfigured'
                              : 'unpublished',
                        )}
                      </StatusBadge>
                      <time
                        dateTime={project.updated_at}
                        title={format.dateTime(updated, {
                          dateStyle: 'medium',
                          timeStyle: 'short',
                        })}
                        className='text-xs text-muted-foreground tabular-nums'
                      >
                        {format.relativeTime(updated, now)}
                      </time>
                      <ListActions align='end'>
                        <ListActionButton
                          icon={Layers}
                          label={t('viewDeployments')}
                          href={`${detail}&tab=deployments`}
                        />
                        <ListActionButton
                          icon={ChartNoAxesColumnIncreasing}
                          label={t('viewMetrics')}
                          href={`${detail}&tab=metrics`}
                        />
                        <ListActionButton
                          icon={ScrollText}
                          label={t('logs')}
                          href={`${detail}&tab=logs`}
                        />
                        <ListActionButton
                          icon={Settings2}
                          label={t('settings')}
                          href={`${detail}&tab=settings`}
                        />
                      </ListActions>
                    </div>
                  </div>
                  {targets.length > 0 && (
                    <div className='flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-dashed bg-muted/25 px-4 py-2 text-xs text-muted-foreground'>
                      <span>
                        {t('configuredRegionsCount', { count: targets.length })}
                      </span>
                      <span className='min-w-0 wrap-anywhere'>
                        {t('targetVersions')}{' '}
                        <span className='font-mono text-foreground'>
                          {versions.map((id) => `#${id}`).join(', ')}
                        </span>
                      </span>
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
          {query.hasNextPage && (
            <Button
              variant='outline'
              size='sm'
              className='self-center'
              disabled={query.isFetchingNextPage}
              onClick={() => void query.fetchNextPage()}
            >
              {t('more')}
            </Button>
          )}
        </>
      ) : (
        !query.isError && (
          <EmptyStateWithBorder
            description={t(
              keyword || status ? 'noMatchingApplications' : 'emptyProjects',
            )}
            action={
              (keyword || status) && (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => {
                    setSearch('');
                    setStatus(undefined);
                  }}
                >
                  {t('clearApplicationFilters')}
                </Button>
              )
            }
          />
        )
      )}
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!create.isPending) setOpen(next);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('create')}</DialogTitle>
            <DialogDescription>{t('createDescription')}</DialogDescription>
          </DialogHeader>
          <form
            className='flex flex-col gap-4'
            onSubmit={(event) => {
              event.preventDefault();
              create.mutate();
            }}
          >
            <Field>
              <FieldLabel htmlFor='compute-project-name'>
                {t('application')}
              </FieldLabel>
              <Input
                id='compute-project-name'
                autoFocus
                required
                maxLength={128}
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
            </Field>
            {create.isError && (
              <ErrorInline
                message={getErrorMessage(create.error, t('actionFailed'))}
              />
            )}
            <DialogFooter>
              <Button
                type='button'
                variant='outline'
                disabled={create.isPending}
                onClick={() => setOpen(false)}
              >
                {common('cancel')}
              </Button>
              <Button type='submit' disabled={!name.trim() || create.isPending}>
                {t('create')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
