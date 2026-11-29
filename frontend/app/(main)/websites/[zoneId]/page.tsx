import { Suspense } from 'react';
import { Globe } from 'lucide-react';
import { getTranslations } from 'next-intl/server';
import { LoadingStateWithBorder, PageContainer } from '@/components/common';
import { ZonePageClient } from './page-client';

export async function generateStaticParams() {
  return [{ zoneId: '1' }];
}

export default async function ZonePage() {
  const t = await getTranslations('websites');
  return (
    <Suspense
      fallback={
        <PageContainer>
          <LoadingStateWithBorder
            icon={Globe}
            description={t('loadingDetail')}
          />
        </PageContainer>
      }
    >
      <ZonePageClient />
    </Suspense>
  );
}
