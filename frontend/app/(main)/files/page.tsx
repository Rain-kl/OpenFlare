'use client';

import { FolderOpen } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { RequireAuth } from '@/components/auth/require-auth';
import { PageContainer, PageHeader } from '@/components/common';
import { UserFileManager } from './components/user-file-manager';

export default function UserFilesPage() {
  const t = useTranslations('files');
  return (
    <RequireAuth>
      <PageContainer className='flex flex-col gap-6'>
        <PageHeader icon={FolderOpen} title={t('myFiles')} />
        <UserFileManager />
      </PageContainer>
    </RequireAuth>
  );
}
