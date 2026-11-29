'use client';

import { useTranslations } from 'next-intl';
import { Bell } from 'lucide-react';

import { PageContainer } from '@/components/common';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import { useNotificationSettings } from '@/contexts/notification-settings-context';
import { SettingsSubpageHeader } from '../components/settings-subpage-header';

export default function NotificationsPage() {
  const { showBell, setShowBell } = useNotificationSettings();
  const tn = useTranslations('settings.notifications');

  return (
    <PageContainer className='space-y-6'>
      <SettingsSubpageHeader breadcrumb={tn('breadcrumb')} srOnlyTitle />

      <div className='space-y-6'>
        <div>
          <h2 className='text-sm font-medium text-foreground'>
            {tn('display')}
          </h2>
          <p className='text-xs text-muted-foreground'>{tn('displayDesc')}</p>
        </div>

        <div className='flex items-center justify-between rounded-lg border border-dashed p-4'>
          <div className='flex items-center gap-3'>
            <Bell className='size-5 text-primary' />
            <div className='space-y-0.5'>
              <Label
                htmlFor='show-bell'
                className='cursor-pointer text-sm font-medium'
              >
                {tn('showBell')}
              </Label>
              <p className='text-xs text-muted-foreground'>
                {tn('showBellDesc')}
              </p>
            </div>
          </div>
          <Switch
            id='show-bell'
            checked={showBell}
            onCheckedChange={setShowBell}
          />
        </div>
      </div>
    </PageContainer>
  );
}
