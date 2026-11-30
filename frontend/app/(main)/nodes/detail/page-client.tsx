'use client';

import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, Cpu, Server } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect } from 'react';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { computeInstancesPath } from '@/lib/navigation/openflare-nav';
import { NodeService, type NodeType } from '@/lib/services/openflare';

import { EdgeNodeDetail } from '../components/edge-node-detail';
import { getErrorMessage, getNodeDetailHref } from '../components/node-utils';
import { ComputeInstanceDetail } from '../compute/components/compute-instance-detail';

const nodesQueryKey = ['openflare', 'nodes'];

function NodeDetailRedirect({ href }: { href: string }) {
  const router = useRouter();

  useEffect(() => {
    router.replace(href);
  }, [href, router]);

  return <LoadingStateWithBorder />;
}

export function NodeDetailPageClient({
  nodeType = 'edge_node',
}: {
  nodeType?: NodeType;
} = {}) {
  const t = useTranslations('nodes');
  const compute = useTranslations('compute');
  const isCompute = nodeType === 'compute_node';
  const Icon = isCompute ? Cpu : Server;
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
        <EmptyStateWithBorder icon={Icon} description={t('missingId')} />
      </PageContainer>
    );
  }

  if (nodesQuery.isLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder icon={Icon} description={t('loadingDetail')} />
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
          <Link href={isCompute ? computeInstancesPath : '/nodes'}>
            <ArrowLeft className='size-4 mr-1' />
            {isCompute ? compute('backToInstances') : t('backToList')}
          </Link>
        </Button>
        <EmptyStateWithBorder icon={Icon} description={t('notFound')} />
      </PageContainer>
    );
  }

  if ((node.node_type === 'compute_node') !== isCompute) {
    return <NodeDetailRedirect href={getNodeDetailHref(node)} />;
  }

  return isCompute ? (
    <ComputeInstanceDetail node={node} />
  ) : (
    <EdgeNodeDetail node={node} />
  );
}
