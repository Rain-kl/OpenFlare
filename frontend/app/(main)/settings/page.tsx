'use client';

import Link from 'next/link';
import { useTranslations } from 'next-intl';
import { Bell, Key, Palette, Settings, UserRound } from 'lucide-react';

import { PageContainer, PageHeader } from '@/components/common';
import {
  Card,
  CardContent,
  CardDescription,
  CardTitle,
} from '@/components/ui/card';

export default function SettingsPage() {
  const t = useTranslations('settings');

  const settingsItems = [
    {
      title: t('items.profile'),
      description: t('items.profileDesc'),
      icon: UserRound,
      href: '/settings/profile',
      category: t('categories.personal'),
    },
    {
      title: t('items.accessToken'),
      description: t('items.accessTokenDesc'),
      icon: Key,
      href: '/settings/access-token',
      category: t('categories.personal'),
    },
    {
      title: t('items.notifications'),
      description: t('items.notificationsDesc'),
      icon: Bell,
      href: '/settings/notifications',
      category: t('categories.account'),
    },
    {
      title: t('items.appearance'),
      description: t('items.appearanceDesc'),
      icon: Palette,
      href: '/settings/appearance',
      category: t('categories.personal'),
    },
  ];

  const groupedSettings = settingsItems.reduce(
    (acc, item) => {
      if (!acc[item.category]) {
        acc[item.category] = [];
      }
      acc[item.category].push(item);
      return acc;
    },
    {} as Record<string, typeof settingsItems>,
  );

  return (
    <PageContainer className='space-y-6'>
      <PageHeader icon={Settings} title={t('title')} />

      {Object.entries(groupedSettings).map(([category, items]) => (
        <div key={category} className='space-y-4'>
          <div className='text-sm font-medium text-muted-foreground'>
            {category}
          </div>
          <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
            {items.map((item) => (
              <Link key={item.href} href={item.href}>
                <Card className='h-full cursor-pointer py-2 transition-colors hover:bg-muted/50'>
                  <CardContent>
                    <div className='flex items-center gap-4'>
                      <item.icon className='size-5 shrink-0 text-primary' />
                      <div>
                        <CardTitle className='mb-1 text-sm'>
                          {item.title}
                        </CardTitle>
                        <CardDescription className='text-xs'>
                          {item.description}
                        </CardDescription>
                      </div>
                    </div>
                  </CardContent>
                </Card>
              </Link>
            ))}
          </div>
        </div>
      ))}
    </PageContainer>
  );
}
