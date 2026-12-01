import { Suspense } from 'react';

import { LoadingStateWithBorder, PageContainer } from '@/components/common';

import { TopologyWorkspace } from './topology-workspace';

export default function NetworkTopologyPage() {
  return (
    <Suspense
      fallback={
        <PageContainer>
          <LoadingStateWithBorder />
        </PageContainer>
      }
    >
      <TopologyWorkspace />
    </Suspense>
  );
}
