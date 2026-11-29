'use client';

import type { ReactNode } from 'react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from '@/components/ui/breadcrumb';

export interface SettingsSubpageHeaderProps {
  breadcrumb: string;
  title?: string;
  description?: string;
  actions?: ReactNode;
  srOnlyTitle?: boolean;
}

/**
 * Shared settings breadcrumb and optional page header bar for user settings subpages.
 */
export function SettingsSubpageHeader({
  breadcrumb,
  title,
  description,
  actions,
  srOnlyTitle = false,
}: SettingsSubpageHeaderProps) {
  const t = useTranslations('settings');

  return (
    <div className='space-y-4'>
      <div className='font-semibold'>
        {srOnlyTitle && !title ? (
          <h1 className='sr-only'>{breadcrumb}</h1>
        ) : null}
        <Breadcrumb>
          <BreadcrumbList>
            <BreadcrumbItem>
              <BreadcrumbLink asChild>
                <Link href='/settings' className='text-base text-primary'>
                  {t('title')}
                </Link>
              </BreadcrumbLink>
            </BreadcrumbItem>
            <BreadcrumbSeparator />
            <BreadcrumbItem>
              <BreadcrumbPage className='text-base font-semibold'>
                {breadcrumb}
              </BreadcrumbPage>
            </BreadcrumbItem>
          </BreadcrumbList>
        </Breadcrumb>
      </div>

      {title ? (
        <div className='flex flex-col gap-4 border-b border-dashed pb-5 md:flex-row md:items-center md:justify-between'>
          <div className='space-y-1'>
            <h1 className='text-2xl font-semibold tracking-tight'>{title}</h1>
            {description ? (
              <p className='text-sm text-muted-foreground'>{description}</p>
            ) : null}
          </div>
          {actions ? <div className='shrink-0'>{actions}</div> : null}
        </div>
      ) : null}
    </div>
  );
}
