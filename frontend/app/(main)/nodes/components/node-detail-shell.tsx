'use client';

import Link from 'next/link';
import { usePathname, useRouter, useSearchParams } from 'next/navigation';
import type { ReactNode } from 'react';
import { ArrowLeft } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { PageContainer } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';

import { NodeStatusBadge } from './node-status-badge';
import type { StatusTone } from './node-utils';

const TAB_LABELS = {
  overview: 'tabOverview',
  proxy: 'tabProxy',
  settings: 'tabDeploymentSettings',
  logs: 'tabLogs',
} as const;

type NodeDetailTabId = keyof typeof TAB_LABELS;

function resolveTab(value: string | null): NodeDetailTabId | null {
  if (value === 'overview' || value === 'dashboard') {
    return 'overview';
  }
  if (value === 'manage') {
    return 'proxy';
  }
  if (value === 'proxy' || value === 'settings' || value === 'logs') {
    return value;
  }
  return null;
}

export function NodeDetailShell({
  title,
  typeLabel,
  typeTone = 'info',
  statusBadges,
  actions,
  backHref = '/nodes',
  backLabel,
  panels,
}: {
  title: string;
  typeLabel: string;
  typeTone?: StatusTone;
  statusBadges: Array<{ label: string; tone: StatusTone }>;
  actions?: ReactNode;
  backHref?: string;
  backLabel?: string;
  panels: Partial<Record<NodeDetailTabId, ReactNode>> & { overview: ReactNode };
}) {
  const t = useTranslations('nodes');
  const router = useRouter();
  const pathname = usePathname();
  const searchParams = useSearchParams();

  const tabs = (Object.keys(TAB_LABELS) as NodeDetailTabId[]).filter(
    (tab) => panels[tab] != null,
  );
  const requestedTab = resolveTab(searchParams.get('tab'));
  const activeTab =
    requestedTab && tabs.includes(requestedTab) ? requestedTab : 'overview';

  const handleTabChange = (tab: string) => {
    const params = new URLSearchParams(searchParams.toString());
    params.set('tab', tab);
    router.replace(`${pathname}?${params.toString()}`, { scroll: false });
  };

  return (
    <PageContainer>
      <header className='flex flex-wrap items-start justify-between gap-4'>
        <div className='flex min-w-0 items-start gap-3'>
          <Button variant='ghost' size='icon-sm' className='shrink-0' asChild>
            <Link href={backHref} aria-label={backLabel ?? t('backToList')}>
              <ArrowLeft className='size-4' />
            </Link>
          </Button>

          <div className='min-w-0 space-y-2'>
            <div className='flex flex-wrap items-center gap-2'>
              <h1 className='min-w-0 text-2xl font-semibold tracking-tight wrap-anywhere'>
                {title}
              </h1>
              <NodeStatusBadge label={typeLabel} tone={typeTone} />
            </div>
            <div className='flex flex-wrap items-center gap-2'>
              {statusBadges.map((badge) => (
                <NodeStatusBadge
                  key={badge.label}
                  label={badge.label}
                  tone={badge.tone}
                />
              ))}
            </div>
          </div>
        </div>
        {actions}
      </header>

      <Tabs
        value={activeTab}
        onValueChange={handleTabChange}
        className='w-full gap-0'
      >
        <TabsList
          variant='line'
          className='h-auto w-full flex-wrap justify-start gap-x-4 gap-y-1 bg-transparent p-0 sm:gap-x-6'
        >
          {tabs.map((tabId) => (
            <TabsTrigger
              key={tabId}
              value={tabId}
              className='h-auto flex-none rounded-none px-0 pb-3 pt-1 text-sm font-semibold data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground'
            >
              {t(TAB_LABELS[tabId])}
            </TabsTrigger>
          ))}
        </TabsList>

        {tabs.map((tab) => (
          <TabsContent key={tab} value={tab} className='mt-6 outline-none'>
            {activeTab === tab ? panels[tab] : null}
          </TabsContent>
        ))}
      </Tabs>
    </PageContainer>
  );
}
