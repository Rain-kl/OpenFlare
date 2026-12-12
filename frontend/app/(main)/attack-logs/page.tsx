'use client';

import { ScrollText } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';

import { PageContainer, PageHeader } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import type {
  AttackEvent,
  AttackLogFilter,
} from '@/lib/services/openflare/attack-types';

import { IncidentDashboard } from './components/incident-dashboard';
import { AttackEventsTab } from './components/attack-events-tab';
import { AttackRecordsTab } from './components/attack-records-tab';

type Tab = 'events' | 'records';

export default function AttackLogsPage() {
  const [historical, setHistorical] = useState(false);
  if (!historical)
    return <IncidentDashboard onHistory={() => setHistorical(true)} />;
  return <History onBack={() => setHistorical(false)} />;
}

function History({ onBack }: { onBack: () => void }) {
  const ti = useTranslations('incidents');
  const t = useTranslations('attackLogs');
  const [tab, setTab] = useState<Tab>('events');
  const [eventFilter, setEventFilter] = useState<AttackLogFilter>();

  function openEvent(event: AttackEvent, filter: AttackLogFilter) {
    setEventFilter({
      ...filter,
      page: 0,
      exact: true,
      host: event.host,
      remote_addr: event.remote_addr,
      since: Math.max(event.first_unix, filter.since ?? 0),
      until: Math.min(
        event.last_unix + 1,
        filter.until ?? Number.POSITIVE_INFINITY,
      ),
    });
    setTab('records');
  }

  return (
    <PageContainer className='gap-5'>
      <PageHeader
        icon={ScrollText}
        title={t('title')}
        actions={
          <Button variant='outline' size='sm' onClick={onBack}>
            {ti('back')}
          </Button>
        }
      />
      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value === 'events' || value === 'records') {
            setEventFilter(undefined);
            setTab(value);
          }
        }}
      >
        <TabsList>
          <TabsTrigger value='events'>{t('events')}</TabsTrigger>
          <TabsTrigger value='records'>{t('records')}</TabsTrigger>
        </TabsList>
        <TabsContent value='events'>
          <AttackEventsTab onOpen={openEvent} />
        </TabsContent>
        <TabsContent value='records'>
          <AttackRecordsTab initialFilter={eventFilter} />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}
