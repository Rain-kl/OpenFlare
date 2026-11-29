'use client';

import { useTranslations } from 'next-intl';

import { effectiveOfflinePageHTML } from '@/lib/openflare/offline-page-templates';

import { ResponsePageFullPreview } from '../../components/response-page-full-preview';
import { ResponsePageOption } from '../../components/response-page-option';
import { KEY_SW_HTML } from '../../components/shared';

export default function OfflinePagePreviewPage() {
  const t = useTranslations('responses');

  return (
    <ResponsePageOption optionKey={KEY_SW_HTML}>
      {(html) => (
        <ResponsePageFullPreview
          title={t('offlinePreview')}
          backPath='/responses?tab=offline'
          backLabel={t('backToOffline')}
          editPath='/responses/offline/edit'
          html={effectiveOfflinePageHTML(html)}
        />
      )}
    </ResponsePageOption>
  );
}
