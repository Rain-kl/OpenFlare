'use client';

import * as React from 'react';
import { FolderOpen } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { PageContainer, PageHeader } from '@/components/common';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { FileStats } from './components/file-stats';
import { FileList } from './components/file-list';
import { StorageConfigTab } from './components/storage-config-tab';

export default function FilesPage() {
  const t = useTranslations('admin.files');
  const [activeTab, setActiveTab] = React.useState('stats');

  return (
    <PageContainer className='flex flex-col gap-6'>
      <PageHeader icon={FolderOpen} title={t('pageTitle')} />

      <Tabs value={activeTab} onValueChange={setActiveTab} className='w-full'>
        <TabsList variant='line' className='w-fit inline-flex gap-8 mb-6'>
          <TabsTrigger
            value='stats'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('tabStats')}
          </TabsTrigger>
          <TabsTrigger value='list' className='px-0 pb-2 text-xs font-semibold'>
            {t('tabList')}
          </TabsTrigger>
          <TabsTrigger
            value='storage'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('tabStorage')}
          </TabsTrigger>
        </TabsList>

        {/* ──────── TAB 1: 统计看板 ──────── */}
        <TabsContent value='stats' className='outline-hidden'>
          {activeTab === 'stats' ? <FileStats /> : null}
        </TabsContent>

        {/* ──────── TAB 2: 文件列表 ──────── */}
        <TabsContent value='list' className='outline-hidden'>
          {activeTab === 'list' ? <FileList /> : null}
        </TabsContent>

        <TabsContent value='storage' className='outline-hidden'>
          {activeTab === 'storage' ? <StorageConfigTab /> : null}
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}
