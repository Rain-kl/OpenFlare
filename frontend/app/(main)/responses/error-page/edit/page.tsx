'use client';

import { useTranslations } from 'next-intl';

import {
  ORIGIN_ERROR_PAGE_HTML_MAX_BYTES,
  previewOriginErrorPageHTML,
} from '@/lib/openflare/default-origin-error-page-html';
import {
  DEFAULT_ORIGIN_ERROR_PAGE_TEMPLATE_ID,
  ORIGIN_ERROR_PAGE_TEMPLATES,
} from '@/lib/openflare/origin-error-page-templates';

import { ResponsePageHtmlEditor } from '../../components/response-page-html-editor';
import { ResponsePageOption } from '../../components/response-page-option';
import { KEY_HTML } from '../../components/shared';

export default function ErrorPageEditPage() {
  const t = useTranslations('responses');

  return (
    <ResponsePageOption optionKey={KEY_HTML}>
      {(savedHTML) => (
        <ResponsePageHtmlEditor
          optionKey={KEY_HTML}
          savedHTML={savedHTML}
          template={{
            defaultId: DEFAULT_ORIGIN_ERROR_PAGE_TEMPLATE_ID,
            options: ORIGIN_ERROR_PAGE_TEMPLATES.map(({ id, name, html }) => ({
              id,
              label: name,
              html,
            })),
          }}
          maxBytes={ORIGIN_ERROR_PAGE_HTML_MAX_BYTES}
          title={t('editErrorHtml')}
          backPath='/responses?tab=error'
          backLabel={t('backToError')}
          savedMessage={t('errorHtmlSaved')}
          restoreDescription={t('restoreErrorDesc')}
          preview={previewOriginErrorPageHTML}
          previewTitle={t('errorPagePreview')}
          footerHint={undefined}
        />
      )}
    </ResponsePageOption>
  );
}
