// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Suspense } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';
import { Bell, History, Inbox, Layers, Settings } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { PageContainer, PageHeader } from '@/components/common';
import { Spinner } from '@/components/ui/spinner';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';

import { EventsTab } from './components/events-tab';
import { HistoriesTab } from './components/histories-tab';
import { InboxForwardingTab } from './components/inbox-forwarding-tab';
import { SettingsTab } from './components/settings-tab';

const VALID_TABS = new Set([
  'events',
  'inbox-forwarding',
  'histories',
  'settings',
]);

function PushAdminPageContent() {
  const t = useTranslations('admin.push');
  const searchParams = useSearchParams();
  const router = useRouter();
  const tabParam = searchParams.get('tab') ?? 'events';
  const activeTab = VALID_TABS.has(tabParam) ? tabParam : 'events';

  const handleTabChange = (value: string) => {
    router.replace(`/admin/push?tab=${value}`);
  };

  return (
    <PageContainer className='space-y-6'>
      <PageHeader icon={Bell} title={t('pageTitle')} />

      <Tabs
        value={activeTab}
        onValueChange={handleTabChange}
        className='w-full'
      >
        <TabsList variant='line' className='inline-flex w-fit gap-8'>
          <TabsTrigger
            value='events'
            className='px-0 pb-2 text-xs font-semibold'
          >
            <Layers className='mr-1 size-3.5' />
            {t('eventsTab')}
          </TabsTrigger>
          <TabsTrigger
            value='inbox-forwarding'
            data-testid='push-tab-inbox-forwarding'
            className='px-0 pb-2 text-xs font-semibold'
          >
            <Inbox className='mr-1 size-3.5' />
            {t('inboxForwardingTab')}
          </TabsTrigger>
          <TabsTrigger
            value='histories'
            className='px-0 pb-2 text-xs font-semibold'
          >
            <History className='mr-1 size-3.5' />
            {t('historiesTab')}
          </TabsTrigger>
          <TabsTrigger
            value='settings'
            className='px-0 pb-2 text-xs font-semibold'
          >
            <Settings className='mr-1 size-3.5' />
            {t('settingsTab')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value='events' className='focus-visible:outline-none'>
          <EventsTab />
        </TabsContent>

        <TabsContent
          value='inbox-forwarding'
          className='focus-visible:outline-none'
        >
          <InboxForwardingTab />
        </TabsContent>

        <TabsContent value='histories' className='focus-visible:outline-none'>
          <HistoriesTab />
        </TabsContent>

        <TabsContent value='settings' className='focus-visible:outline-none'>
          <SettingsTab />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}

export default function PushAdminPage() {
  return (
    <Suspense
      fallback={
        <div className='flex min-h-[400px] items-center justify-center'>
          <Spinner className='size-8' />
        </div>
      }
    >
      <PushAdminPageContent />
    </Suspense>
  );
}
