'use client';

import { Settings } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useRouter } from 'next/navigation';
import { useEffect } from 'react';

import { LoadingStateWithBorder, PageContainer } from '@/components/common';

export default function CloudflareSettingsRedirectPage() {
  const router = useRouter();
  const t = useTranslations('dnsAccounts');

  useEffect(() => {
    router.replace('/dns-accounts');
  }, [router]);

  return (
    <PageContainer>
      <LoadingStateWithBorder icon={Settings} description={t('redirecting')} />
    </PageContainer>
  );
}
