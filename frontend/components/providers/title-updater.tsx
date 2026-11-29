'use client';

import { useEffect } from 'react';
import { usePathname } from 'next/navigation';
import { useTranslations } from 'next-intl';

import { usePublicConfig } from '@/hooks/use-public-config';

export function SiteTitleUpdater() {
  const t = useTranslations('providers.titleUpdater');
  const pathname = usePathname();
  const { config } = usePublicConfig();

  useEffect(() => {
    const siteName = config?.site_name || 'OpenFlare';

    let suffix = '';
    if (pathname === '/login') {
      suffix = ` - ${t('login')}`;
    } else if (pathname === '/register') {
      suffix = ` - ${t('register')}`;
    } else if (pathname.startsWith('/admin')) {
      suffix = ` - ${t('admin')}`;
    } else if (pathname === '/') {
      suffix = ` - ${t('dashboard')}`;
    }

    document.title = `${siteName}${suffix}`;
  }, [config?.site_name, pathname, t]);

  return null;
}
