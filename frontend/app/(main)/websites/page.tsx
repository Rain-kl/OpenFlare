'use client';

import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useRouter } from 'next/navigation';
import { Eye, Globe, Plus } from 'lucide-react';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SearchInput,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { ZoneService, zoneQueryKey } from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';
import { useTranslations } from 'next-intl';

import { ZoneEditorDialog } from './[zoneId]/components/zone-editor-dialog';
import { getErrorMessage } from './components/website-utils';

export default function WebsitesPage() {
  const t = useTranslations('websites');
  const router = useRouter();
  const [search, setSearch] = useState('');
  const [editorOpen, setEditorOpen] = useState(false);
  const zonesQuery = useQuery({
    queryKey: zoneQueryKey,
    queryFn: () => ZoneService.list(),
  });

  const zones = useMemo(() => {
    const keyword = search.trim().toLowerCase();
    const list = zonesQuery.data ?? [];
    if (!keyword) {
      return list;
    }
    return list.filter((zone) => zone.domain.toLowerCase().includes(keyword));
  }, [search, zonesQuery.data]);

  return (
    <PageContainer className='gap-4'>
      <PageHeader
        icon={Globe}
        title={t('title')}
        className='pb-2'
        actions={
          <Button
            variant='secondary'
            size='sm'
            className='h-7 text-xs'
            onClick={() => setEditorOpen(true)}
          >
            <Plus className='mr-1 size-3.5' />
            {t('createZone')}
          </Button>
        }
      />

      <SearchInput
        aria-label={t('searchRoot')}
        placeholder={t('searchRoot')}
        value={search}
        onValueChange={setSearch}
        className='h-8 text-xs'
      />

      {zonesQuery.isLoading ? (
        <LoadingStateWithBorder icon={Globe} description={t('loadingList')} />
      ) : zonesQuery.isError ? (
        <div className='rounded-lg border border-dashed p-8'>
          <ErrorInline
            className='justify-center'
            message={getErrorMessage(zonesQuery.error, t('requestFailed'))}
            onRetry={() => void zonesQuery.refetch()}
          />
        </div>
      ) : zones.length === 0 ? (
        <EmptyStateWithBorder
          icon={Globe}
          description={search ? t('emptySearch') : t('emptyList')}
        />
      ) : (
        <DataTableFrame>
          <Table className='w-full min-w-full caption-bottom text-sm'>
            <TableHeader className='sticky top-0 z-20 bg-background'>
              <TableRow className='border-b border-dashed hover:bg-transparent'>
                <TableHead className='h-8 w-[90px] whitespace-nowrap py-2'>
                  ID
                </TableHead>
                <TableHead className='h-8 min-w-[180px] whitespace-nowrap py-2'>
                  {t('rootDomain')}
                </TableHead>
                <TableHead className='h-8 min-w-[100px] whitespace-nowrap py-2'>
                  {t('domainCount')}
                </TableHead>
                <TableHead className='h-8 min-w-[140px] whitespace-nowrap py-2'>
                  {t('createdAt')}
                </TableHead>
                <TableHead className='h-8 min-w-[140px] whitespace-nowrap py-2'>
                  {t('updatedAt')}
                </TableHead>
                <TableHead className='sticky right-0 z-10 h-8 w-[90px] bg-background py-2 text-center'>
                  {t('actions')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {zones.map((zone) => (
                <TableRow
                  key={zone.id}
                  className='group cursor-pointer border-dashed hover:bg-muted/30'
                  onClick={() => router.push(`/websites/${zone.id}`)}
                >
                  <TableCell className='py-1 font-mono text-[11px] text-muted-foreground'>
                    {zone.id}
                  </TableCell>
                  <TableCell className='py-1 font-mono text-[11px] font-medium'>
                    {zone.domain}
                  </TableCell>
                  <TableCell className='py-1 font-mono text-[11px] text-muted-foreground'>
                    {zone.domain_count ?? 0}
                  </TableCell>
                  <TableCell className='py-1 font-mono text-[10px] whitespace-nowrap text-muted-foreground'>
                    {formatDateTime(zone.created_at)}
                  </TableCell>
                  <TableCell className='py-1 font-mono text-[10px] whitespace-nowrap text-muted-foreground'>
                    {formatDateTime(zone.updated_at)}
                  </TableCell>
                  <TableCell
                    className='sticky right-0 z-10 bg-background py-1 text-center'
                    onClick={(event) => event.stopPropagation()}
                  >
                    <ListActions>
                      <ListActionButton
                        icon={Eye}
                        label={t('manage')}
                        tooltip={t('manageZone')}
                        href={`/websites/${zone.id}`}
                      />
                    </ListActions>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </DataTableFrame>
      )}

      <ZoneEditorDialog open={editorOpen} onOpenChange={setEditorOpen} />
    </PageContainer>
  );
}
