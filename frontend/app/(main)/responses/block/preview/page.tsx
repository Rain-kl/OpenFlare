'use client';

import { useTranslations } from 'next-intl';

import { previewWAFBlockPageHTML } from '@/lib/openflare/waf-block-page';

import { ResponsePageFullPreview } from '../../components/response-page-full-preview';
import { ResponsePageOption } from '../../components/response-page-option';
import { KEY_WAF_BLOCK_HTML } from '../../components/shared';

export default function BlockPagePreviewPage() {
  const t = useTranslations('responses');

  return (
    <ResponsePageOption optionKey={KEY_WAF_BLOCK_HTML}>
      {(html) => (
        <ResponsePageFullPreview
          title={t('blockPreview')}
          backPath='/responses?tab=block'
          backLabel={t('backToBlock')}
          editPath='/responses/block/edit'
          html={previewWAFBlockPageHTML(html)}
        />
      )}
    </ResponsePageOption>
  );
}
