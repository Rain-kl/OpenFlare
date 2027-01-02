// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Suspense } from 'react';
import { Inbox } from 'lucide-react';

import { LoadingStateWithBorder, PageContainer } from '@/components/common';

import { InboxWorkspace } from './components/inbox-workspace';

export default function AdminInboxPage() {
  return (
    <Suspense
      fallback={
        <PageContainer>
          <LoadingStateWithBorder icon={Inbox} />
        </PageContainer>
      }
    >
      <InboxWorkspace />
    </Suspense>
  );
}
