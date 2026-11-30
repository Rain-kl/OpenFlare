import { Suspense } from 'react';

import { LoadingStateWithBorder } from '@/components/common';

import { NodeDetailPageClient } from '../../detail/page-client';

export default function ComputeInstanceDetailPage() {
  return (
    <Suspense fallback={<LoadingStateWithBorder />}>
      <NodeDetailPageClient nodeType='compute_node' />
    </Suspense>
  );
}
