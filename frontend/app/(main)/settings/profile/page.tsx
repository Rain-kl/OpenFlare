'use client';

import * as React from 'react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  LoadingStateWithBorder,
  PageContainer,
} from '@/components/common';
import { useUser } from '@/contexts/user-context';
import { SettingsSubpageHeader } from '../components/settings-subpage-header';
import { ExternalAccountsCard } from './components/external-accounts-card';
import { PasswordChangeCard } from './components/password-change-card';
import { ProfileEditDialog } from './components/profile-edit-dialog';
import { ProfileInfoCard } from './components/profile-info-card';

export default function ProfilePage() {
  const { user, loading, refetch } = useUser();
  const t = useTranslations('settings.profile');
  const [isEditDialogOpen, setIsEditDialogOpen] = React.useState(false);

  if (loading) {
    return (
      <PageContainer className='space-y-6'>
        <SettingsSubpageHeader breadcrumb={t('breadcrumbProfile')} />
        <LoadingStateWithBorder title={t('title')} />
      </PageContainer>
    );
  }

  if (!user) {
    return (
      <PageContainer className='space-y-6'>
        <SettingsSubpageHeader breadcrumb={t('breadcrumbProfile')} />
        <EmptyStateWithBorder title={t('userNotFound')} description='' />
      </PageContainer>
    );
  }

  return (
    <PageContainer className='space-y-6'>
      <SettingsSubpageHeader breadcrumb={t('breadcrumbProfile')} srOnlyTitle />

      <ProfileInfoCard user={user} onEdit={() => setIsEditDialogOpen(true)} />

      <div className='grid grid-cols-1 gap-6 md:grid-cols-2'>
        <PasswordChangeCard
          needChangePassword={user.need_change_password}
          onSuccess={() => void refetch()}
        />
        <ExternalAccountsCard />
      </div>

      <ProfileEditDialog
        open={isEditDialogOpen}
        onOpenChange={setIsEditDialogOpen}
        user={user}
        onSuccess={() => void refetch()}
      />
    </PageContainer>
  );
}
