'use client';

import { useMemo, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Loader2, Save } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field';
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group';
import { previewWAFBlockPageHTML } from '@/lib/openflare/waf-block-page';
import { OptionService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

import { ResponsePagePreviewCard } from './response-page-preview-card';
import {
  invalidateResponseQueries,
  KEY_WAF_BLOCK_ENABLED,
  KEY_WAF_BLOCK_HTML,
  mapOptionsToWafBlockFields,
} from './shared';

export function WafBlockPageTab({
  optionMap,
}: {
  optionMap: Record<string, string>;
}) {
  const t = useTranslations('responses');
  const tc = useTranslations('common');
  const queryClient = useQueryClient();
  const [draftEnabled, setDraftEnabled] = useState<boolean | null>(null);

  const saved = useMemo(
    () => mapOptionsToWafBlockFields(optionMap),
    [optionMap],
  );
  const enabled = draftEnabled ?? saved.enabled;
  const html = optionMap[KEY_WAF_BLOCK_HTML] ?? '';

  const previewSrcDoc = useMemo(() => previewWAFBlockPageHTML(html), [html]);

  const saveMutation = useMutation({
    mutationFn: async () => {
      await OptionService.updateBatch([
        { key: KEY_WAF_BLOCK_ENABLED, value: String(enabled) },
      ]);
    },
    onSuccess: async () => {
      setDraftEnabled(null);
      toast.success(t('blockSaved'));
      await invalidateResponseQueries(queryClient);
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('saveFailed')));
    },
  });

  const hasChanges = enabled !== saved.enabled;

  return (
    <div className='space-y-6'>
      <Card className='border-dashed shadow-none'>
        <CardHeader className='flex flex-row items-start justify-between gap-4 space-y-0'>
          <div className='space-y-1.5'>
            <CardTitle className='text-base'>
              {t('blockPageSettings')}
            </CardTitle>
            <CardDescription>{t('blockPageSettingsDesc')}</CardDescription>
          </div>
          <Button
            size='sm'
            className='shrink-0'
            data-testid='waf-block-save-policy'
            disabled={saveMutation.isPending || !hasChanges}
            onClick={() => saveMutation.mutate()}
          >
            {saveMutation.isPending ? (
              <Loader2 className='size-3.5 animate-spin' />
            ) : (
              <Save className='size-3.5' />
            )}
            {tc('save')}
          </Button>
        </CardHeader>
        <CardContent>
          <FieldGroup>
            <Field>
              <FieldLabel>{t('blockResponseMode')}</FieldLabel>
              <ToggleGroup
                type='single'
                variant='outline'
                disabled={saveMutation.isPending}
                value={enabled ? 'page' : 'status'}
                onValueChange={(mode) => {
                  if (mode === 'page' || mode === 'status') {
                    setDraftEnabled(mode === 'page');
                  }
                }}
              >
                <ToggleGroupItem value='page' data-testid='waf-block-mode-page'>
                  {t('blockModeReturnPage')}
                </ToggleGroupItem>
                <ToggleGroupItem
                  value='status'
                  data-testid='waf-block-mode-status'
                >
                  {t('blockModeStatusOnly')}
                </ToggleGroupItem>
              </ToggleGroup>
              <FieldDescription>
                {enabled
                  ? t('blockModeReturnPageDesc')
                  : t('blockModeStatusOnlyDesc')}
              </FieldDescription>
            </Field>
          </FieldGroup>
        </CardContent>
      </Card>

      <ResponsePagePreviewCard
        title={t('blockPagePreview')}
        editLabel={t('editBlockHtml')}
        previewPath='/responses/block/preview'
        editPath='/responses/block/edit'
        html={previewSrcDoc}
      />
    </div>
  );
}
