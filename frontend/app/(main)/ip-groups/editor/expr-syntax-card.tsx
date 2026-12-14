'use client';

import { useTranslations } from 'next-intl';
import { SectionCard } from '@/components/common';

type SyntaxEntry = {
  name: string;
  type: string;
  descKey: string;
};

const fieldEntries: SyntaxEntry[] = [
  { name: 'lookback', type: 'string', descKey: 'syntax.fields.lookback' },
  { name: 'ttl', type: 'int', descKey: 'syntax.fields.ttl' },
  { name: 'rules', type: 'array', descKey: 'syntax.fields.rules' },
  { name: 'rules[].name', type: 'string', descKey: 'syntax.fields.ruleName' },
  { name: 'rules[].expr', type: 'string', descKey: 'syntax.fields.ruleExpr' },
];

const variableEntries: SyntaxEntry[] = [
  { name: 'ip', type: 'string', descKey: 'syntax.vars.ip' },
  {
    name: 'request_count',
    type: 'int',
    descKey: 'syntax.vars.requestCount',
  },
  {
    name: 'status_404_count',
    type: 'int',
    descKey: 'syntax.vars.status404Count',
  },
  {
    name: 'status_404_ratio',
    type: 'float',
    descKey: 'syntax.vars.status404Ratio',
  },
  { name: 'ip_host_count', type: 'int', descKey: 'syntax.vars.ipHostCount' },
  {
    name: 'ip_host_ratio',
    type: 'float',
    descKey: 'syntax.vars.ipHostRatio',
  },
  {
    name: 'client_error_count',
    type: 'int',
    descKey: 'syntax.vars.clientErrorCount',
  },
  {
    name: 'server_error_count',
    type: 'int',
    descKey: 'syntax.vars.serverErrorCount',
  },
  {
    name: 'last_seen_unix',
    type: 'int64',
    descKey: 'syntax.vars.lastSeenUnix',
  },
];

const functionEntries: SyntaxEntry[] = [
  {
    name: 'StatusCount(code)',
    type: 'int',
    descKey: 'syntax.funcs.statusCount',
  },
  {
    name: 'StatusRatio(code)',
    type: 'float',
    descKey: 'syntax.funcs.statusRatio',
  },
];

const operators = [
  '>',
  '>=',
  '<',
  '<=',
  '==',
  '!=',
  '&&',
  '||',
  '!',
  'in',
  'not in',
  '()',
];

function SyntaxSection({
  title,
  entries,
  bordered = true,
  translate,
}: {
  title: string;
  entries: SyntaxEntry[];
  bordered?: boolean;
  translate: (key: string) => string;
}) {
  return (
    <section className={bordered ? 'border-t border-dashed pt-3' : undefined}>
      <h3 className='mb-2 font-semibold text-foreground'>{title}</h3>
      <dl className='space-y-2.5'>
        {entries.map((entry) => (
          <div key={entry.name}>
            <dt>
              <div className='flex flex-wrap items-baseline justify-between gap-x-2 gap-y-0.5'>
                <code className='font-mono font-medium text-foreground break-all'>
                  {entry.name}
                </code>
                <span className='font-mono text-[11px] text-muted-foreground'>
                  {entry.type}
                </span>
              </div>
            </dt>
            <dd className='mt-0.5 leading-relaxed text-muted-foreground'>
              {translate(entry.descKey)}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

export function ExprSyntaxCard() {
  const t = useTranslations('ipGroups');
  const translate = (key: string) => t(key as Parameters<typeof t>[0]);
  return (
    <SectionCard
      title={t('syntax.title')}
      description={t('syntax.description')}
      contentClassName='space-y-4 text-xs lg:max-h-[min(65dvh,40rem)] lg:overflow-y-auto lg:overscroll-contain'
    >
      <SyntaxSection
        title={t('syntax.fieldsTitle')}
        entries={fieldEntries}
        bordered={false}
        translate={translate}
      />
      <SyntaxSection
        title={t('syntax.variablesTitle')}
        entries={variableEntries}
        translate={translate}
      />
      <SyntaxSection
        title={t('syntax.functionsTitle')}
        entries={functionEntries}
        translate={translate}
      />
      <section className='space-y-2 border-t border-dashed pt-3'>
        <h3 className='font-semibold text-foreground'>
          {t('syntax.operatorsTitle')}
        </h3>
        <div className='flex flex-wrap gap-1.5'>
          {operators.map((op) => (
            <code
              key={op}
              className='rounded bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] text-foreground'
            >
              {op}
            </code>
          ))}
        </div>
        <p className='leading-relaxed text-muted-foreground'>
          {t('syntax.publicOnlyNote')}
        </p>
        <p className='leading-relaxed text-muted-foreground'>
          {t('syntax.ttlNote')}
        </p>
      </section>
    </SectionCard>
  );
}
