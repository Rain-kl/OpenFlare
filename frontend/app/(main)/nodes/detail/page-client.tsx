'use client';

import Link from 'next/link';
import { useSearchParams } from 'next/navigation';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, Server } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { NodeService } from '@/lib/services/openflare';

import { EdgeNodeDetail } from '../components/edge-node-detail';
import { getErrorMessage } from '../components/node-utils';

const nodesQueryKey = ['openflare', 'nodes'];

export function NodeDetailPageClient() {
  const t = useTranslations('nodes');
  const searchParams = useSearchParams();
  const nodeId = searchParams.get('id')?.trim() ?? '';

  const validNodeId =
    Number.isSafeInteger(Number(nodeId)) && Number(nodeId) > 0;
  const nodesQuery = useQuery({
    queryKey: [...nodesQueryKey, 'detail', nodeId],
    queryFn: () => NodeService.getNode(Number(nodeId)),
    enabled: validNodeId,
    refetchInterval: (query) =>
      query.state.status === 'error' ? false : 15000,
    refetchIntervalInBackground: false,
  });

  const node = nodesQuery.data;

  if (!validNodeId) {
    return (
      <PageContainer>
        <EmptyStateWithBorder icon={Server} description={t('missingId')} />
      </PageContainer>
    );
  }

  if (nodesQuery.isLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder
          icon={Server}
          description={t('loadingDetail')}
        />
      </PageContainer>
    );
  }

  if (nodesQuery.isError) {
    return (
      <PageContainer>
        <div className='p-8 border border-dashed rounded-lg'>
          <ErrorInline
            message={getErrorMessage(nodesQuery.error, t('requestFailed'))}
            onRetry={() => void nodesQuery.refetch()}
            className='justify-center'
          />
        </div>
      </PageContainer>
    );
  }

  if (!node) {
    return (
      <PageContainer className='gap-4'>
        <Button variant='ghost' size='sm' className='h-8 w-fit px-2' asChild>
          <Link href='/nodes'>
            <ArrowLeft className='size-4 mr-1' />
            {t('backToList')}
          </Link>
        </Button>
        <EmptyStateWithBorder icon={Server} description={t('notFound')} />
      </PageContainer>
    );
  }

  return <EdgeNodeDetail node={node} />;
}
