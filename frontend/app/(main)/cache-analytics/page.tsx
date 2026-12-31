'use client';

import { RequireAdminAuth } from '@/components/auth/require-auth';

import { CacheAnalyticsView } from './components/cache-analytics-view';

export default function CacheAnalyticsPage() {
  return (
    <RequireAdminAuth>
      <CacheAnalyticsView />
    </RequireAdminAuth>
  );
}
