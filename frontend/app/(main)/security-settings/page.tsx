'use client';

import { SlidersHorizontal } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { useAuth } from '@/components/providers/auth-provider';

import { RateLimitConfigCard } from './components/rate-limit-config-card';

export default function SecuritySettingsPage() {
  const t = useTranslations('securitySettings');
  const { user, loading: authLoading } = useAuth();

  if (authLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder
          icon={SlidersHorizontal}
          description={t('loadingAuth')}
        />
      </PageContainer>
    );
  }

  if (!user?.is_admin) {
    return (
      <PageContainer>
        <EmptyStateWithBorder
          icon={SlidersHorizontal}
          title={t('forbiddenTitle')}
          description={t('forbiddenDesc')}
        />
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <PageHeader
        icon={SlidersHorizontal}
        title={t('title')}
        description={t('subtitle')}
      />

      <RateLimitConfigCard />
    </PageContainer>
  );
}
