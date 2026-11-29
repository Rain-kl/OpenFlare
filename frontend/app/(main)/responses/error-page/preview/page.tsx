'use client';

import { useTranslations } from 'next-intl';

import { previewOriginErrorPageHTML } from '@/lib/openflare/default-origin-error-page-html';

import { ResponsePageFullPreview } from '../../components/response-page-full-preview';
import { ResponsePageOption } from '../../components/response-page-option';
import { KEY_HTML } from '../../components/shared';

export default function ErrorPagePreviewPage() {
  const t = useTranslations('responses');

  return (
    <ResponsePageOption optionKey={KEY_HTML}>
      {(html) => (
        <ResponsePageFullPreview
          title={t('errorPreview')}
          backPath='/responses?tab=error'
          backLabel={t('backToError')}
          editPath='/responses/error-page/edit'
          html={previewOriginErrorPageHTML(html)}
        />
      )}
    </ResponsePageOption>
  );
}
