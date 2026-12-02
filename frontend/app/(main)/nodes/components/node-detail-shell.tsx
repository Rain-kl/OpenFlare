'use client';

import Link from 'next/link';
import { usePathname, useRouter, useSearchParams } from 'next/navigation';
import type { ReactNode } from 'react';
import { ArrowLeft, type LucideIcon } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { PageContainer, PageHeader } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';

import { NodeStatusBadge } from './node-status-badge';
import type { StatusTone } from './node-utils';

const TAB_LABELS = {
  overview: 'tabOverview',
  proxy: 'tabProxy',
  tunnel: 'tabTunnel',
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
  if (
    value === 'proxy' ||
    value === 'settings' ||
    value === 'logs' ||
    value === 'tunnel'
  ) {
    return value;
  }
  return null;
}

export function NodeDetailShell({
  icon,
  title,
  typeLabel,
  typeTone = 'info',
  statusBadges,
  actions,
  backHref = '/nodes',
  backLabel,
  panels,
}: {
  icon: LucideIcon;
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
      <header className='flex flex-col gap-4'>
        <Button variant='ghost' size='sm' className='self-start' asChild>
          <Link href={backHref}>
            <ArrowLeft data-icon='inline-start' />
            {backLabel ?? t('backToList')}
          </Link>
        </Button>
        <PageHeader
          icon={icon}
          title={<span title={title}>{title}</span>}
          badge={
            <div className='flex flex-wrap items-center gap-2'>
              <NodeStatusBadge label={typeLabel} tone={typeTone} />
              {statusBadges.map((badge) => (
                <NodeStatusBadge
                  key={badge.label}
                  label={badge.label}
                  tone={badge.tone}
                />
              ))}
            </div>
          }
          actions={actions}
          className='sm:flex-col sm:items-start lg:flex-row'
        />
      </header>

      <Tabs
        value={activeTab}
        onValueChange={handleTabChange}
        className='w-full'
      >
        <TabsList
          variant='line'
          className='mb-6 max-w-full flex-wrap justify-start gap-x-6 gap-y-2 group-data-[orientation=horizontal]/tabs:h-auto sm:gap-x-8'
        >
          {tabs.map((tabId) => (
            <TabsTrigger
              key={tabId}
              value={tabId}
              className='h-auto flex-none px-0 pb-2 text-xs font-semibold'
            >
              {t(TAB_LABELS[tabId])}
            </TabsTrigger>
          ))}
        </TabsList>

        {tabs.map((tab) => (
          <TabsContent key={tab} value={tab}>
            {activeTab === tab ? panels[tab] : null}
          </TabsContent>
        ))}
      </Tabs>
    </PageContainer>
  );
}
