'use client';

import { useEffect, useMemo, useState } from 'react';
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

import { ResponsePagePreviewCard } from './response-page-preview-card';
import {
  defaultWafBlockPageFields,
  invalidateResponseQueries,
  KEY_WAF_BLOCK_ENABLED,
  mapOptionsToWafBlockFields,
  type WafBlockPageFields,
} from './shared';

export function WafBlockPageTab({
  optionMap,
}: {
  optionMap: Record<string, string>;
}) {
  const t = useTranslations('responses');
  const tc = useTranslations('common');
  const queryClient = useQueryClient();

  const [fields, setFields] = useState<WafBlockPageFields>(
    defaultWafBlockPageFields,
  );

  useEffect(() => {
    setFields(mapOptionsToWafBlockFields(optionMap));
  }, [optionMap]);

  const saved = useMemo(
    () => mapOptionsToWafBlockFields(optionMap),
    [optionMap],
  );

  const previewSrcDoc = useMemo(
    () => previewWAFBlockPageHTML(fields.html),
    [fields.html],
  );

  const saveMutation = useMutation({
    mutationFn: async () => {
      await OptionService.updateBatch([
        { key: KEY_WAF_BLOCK_ENABLED, value: String(fields.enabled) },
      ]);
    },
    onSuccess: async () => {
      toast.success(t('blockSaved'));
      await invalidateResponseQueries(queryClient);
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : t('saveFailed'));
    },
  });

  const hasChanges = fields.enabled !== saved.enabled;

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
                value={fields.enabled ? 'page' : 'status'}
                onValueChange={(mode) => {
                  if (mode === 'page' || mode === 'status') {
                    setFields((prev) => ({
                      ...prev,
                      enabled: mode === 'page',
                    }));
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
                {fields.enabled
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
