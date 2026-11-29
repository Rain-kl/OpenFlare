'use client';

import { useTranslations } from 'next-intl';

import {
  DEFAULT_OFFLINE_PAGE_TEMPLATE_ID,
  OFFLINE_PAGE_TEMPLATES,
  effectiveOfflinePageHTML,
} from '@/lib/openflare/offline-page-templates';

import { ResponsePageHtmlEditor } from '../../components/response-page-html-editor';
import { ResponsePageOption } from '../../components/response-page-option';
import { KEY_SW_HTML } from '../../components/shared';

const OFFLINE_PAGE_HTML_MAX_BYTES = 256 * 1024;

export default function OfflinePageEditPage() {
  const t = useTranslations('responses');

  return (
    <ResponsePageOption optionKey={KEY_SW_HTML}>
      {(savedHTML) => (
        <ResponsePageHtmlEditor
          optionKey={KEY_SW_HTML}
          savedHTML={savedHTML}
          template={{
            defaultId: DEFAULT_OFFLINE_PAGE_TEMPLATE_ID,
            options: OFFLINE_PAGE_TEMPLATES.map(({ id, name, html }) => ({
              id,
              label: name,
              html,
            })),
          }}
          maxBytes={OFFLINE_PAGE_HTML_MAX_BYTES}
          title={t('editOfflineHtml')}
          backPath='/responses?tab=offline'
          backLabel={t('backToOffline')}
          savedMessage={t('offlineHtmlSaved')}
          restoreDescription={t('restoreOfflineDesc')}
          preview={effectiveOfflinePageHTML}
          previewTitle={t('offlinePreview')}
        />
      )}
    </ResponsePageOption>
  );
}
