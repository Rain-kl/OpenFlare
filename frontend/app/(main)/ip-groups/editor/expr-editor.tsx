'use client';

import dynamic from 'next/dynamic';
import { useState } from 'react';
import { useTheme } from 'next-themes';
import { useTranslations } from 'next-intl';
import { useMutation } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { SectionCard } from '@/components/common';
import { WafService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';
import {
  automaticPresetRules,
  parseAutomaticConfig,
} from '@/lib/utils/ip-group';
import { IPGroupTestDialog } from '../components/ip-group-test-dialog';

const CodeMirror = dynamic(() => import('@uiw/react-codemirror'), {
  ssr: false,
});

function appendAutomaticPresetRule(
  autoConfigText: string,
  rule: (typeof automaticPresetRules)[number],
  invalidMessage: string,
) {
  const config = parseAutomaticConfig(autoConfigText, invalidMessage);
  const rules = config.rules ?? [];
  if (!Array.isArray(rules)) throw new Error(invalidMessage);
  if (rules.some((entry) => entry?.expr === rule.expr)) return autoConfigText;
  // The server already normalizes lookback, TTL and legacy fields.
  return JSON.stringify(
    { ...config, rules: [...rules, { name: rule.name, expr: rule.expr }] },
    null,
    2,
  );
}

export function ExprEditor({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  const t = useTranslations('ipGroups');
  const waf = useTranslations('waf');
  const { resolvedTheme } = useTheme();
  const [error, setError] = useState('');
  const test = useMutation({
    mutationFn: (draft: string) =>
      WafService.testIPGroup({
        auto_config: parseAutomaticConfig(draft, waf('autoConfigMustBeObject')),
      }),
  });
  function update(next: string) {
    // A late preview belongs to the old draft, not the edited one.
    if (!test.isIdle) test.reset();
    setError('');
    onChange(next);
  }
  const message = test.isError
    ? getErrorMessage(test.error, t('operationFailed'))
    : error;
  return (
    <SectionCard
      title={t('dialog.autoConfigJson')}
      description={t('intel.exprHint')}
      contentClassName='space-y-3'
    >
      <div className='flex flex-wrap gap-2 items-center'>
        {automaticPresetRules.map((rule) => (
          <Button
            key={rule.expr}
            variant='outline'
            size='sm'
            type='button'
            onClick={() => {
              try {
                update(
                  appendAutomaticPresetRule(
                    value,
                    rule,
                    waf('autoConfigMustBeObject'),
                  ),
                );
              } catch {
                setError(waf('autoConfigInvalid'));
              }
            }}
          >
            <Plus />
            {t(rule.labelKey)}
          </Button>
        ))}
        <Button
          size='sm'
          type='button'
          variant='secondary'
          disabled={test.isPending}
          onClick={() => {
            setError('');
            test.mutate(value);
          }}
        >
          {test.isPending ? t('testDialog.testing') : t('actions.test')}
        </Button>
      </div>
      <div
        role='group'
        aria-label={t('dialog.autoConfigJson')}
        className='overflow-hidden rounded-lg border border-dashed'
      >
        <CodeMirror
          height='18rem'
          value={value}
          theme={resolvedTheme === 'dark' ? 'dark' : 'light'}
          className='font-mono text-xs'
          onChange={update}
        />
      </div>
      {message && (
        <p role='alert' className='text-sm text-destructive'>
          {message}
        </p>
      )}
      <IPGroupTestDialog
        open={test.isSuccess}
        onOpenChange={(open) => {
          if (!open) test.reset();
        }}
        loading={test.isPending}
        result={test.data ?? null}
      />
    </SectionCard>
  );
}
