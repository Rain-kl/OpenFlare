'use client';

import { useTranslations } from 'next-intl';

import {
  defaultWAFBlockPageHTML,
  previewWAFBlockPageHTML,
  WAF_BLOCK_PAGE_HTML_MAX_BYTES,
} from '@/lib/openflare/waf-block-page';

import { ResponsePageHtmlEditor } from '../../components/response-page-html-editor';
import { ResponsePageOption } from '../../components/response-page-option';
import { KEY_WAF_BLOCK_HTML } from '../../components/shared';

export default function BlockPageEditPage() {
  const t = useTranslations('responses');

  return (
    <ResponsePageOption optionKey={KEY_WAF_BLOCK_HTML}>
      {(savedHTML) => (
        <ResponsePageHtmlEditor
          optionKey={KEY_WAF_BLOCK_HTML}
          savedHTML={savedHTML}
          template={{
            defaultId: 'minimalist',
            options: [
              {
                id: 'minimalist',
                label: t('blockTemplateMinimal'),
                html: defaultWAFBlockPageHTML,
              },
            ],
          }}
          maxBytes={WAF_BLOCK_PAGE_HTML_MAX_BYTES}
          title={t('editBlockHtml')}
          backPath='/responses?tab=block'
          backLabel={t('backToBlock')}
          help={t('blockPlaceholdersHelp')}
          savedMessage={t('blockHtmlSaved')}
          restoreDescription={t('restoreBlockDesc')}
          preview={previewWAFBlockPageHTML}
          previewTitle={t('blockPagePreview')}
          footerHint={undefined}
        />
      )}
    </ResponsePageOption>
  );
}
