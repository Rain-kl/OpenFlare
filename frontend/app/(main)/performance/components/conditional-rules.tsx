'use client';

import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  ChevronUp,
  Trash2,
  X,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';
import { ListActionButton, ListActions } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Card, CardHeader, CardTitle, CardContent } from '@/components/ui/card';
import {
  Field,
  FieldLabel,
  FieldDescription,
  FieldError,
} from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import type {
  PerformanceRule,
  SitePerformancePolicies,
  PerformanceValue,
} from '@/lib/services/openflare';

function parameters(rule: PerformanceRule, schema: SitePerformancePolicies) {
  return (
    (rule.phase === 'request'
      ? schema.rule_parameters
      : schema.response_parameters) ?? []
  );
}

export function invalidRule(
  rule: PerformanceRule,
  schema: SitePerformancePolicies,
) {
  const { match, settings } = rule;
  if (
    !Object.keys(match).length ||
    !Object.keys(settings).length ||
    Boolean(match.header_name) !== Boolean(match.header_value) ||
    (match.status !== undefined &&
      (!Number.isInteger(match.status) ||
        match.status < 200 ||
        match.status > 599)) ||
    [match.path, match.path_prefix].some(
      (path) => path && !/^\/[^?#\s]*$/.test(path),
    ) ||
    Object.values(match).some((value) => !String(value).trim())
  )
    return true;
  return Object.entries(settings).some(([key, value]) => {
    const field = parameters(rule, schema).find((p) => p.key === key);
    if (!field) return true;
    if (field.min === undefined || field.max === undefined) return false;
    return (
      typeof value !== 'number' ||
      !Number.isInteger(value) ||
      value < field.min ||
      value > field.max
    );
  });
}

function preset(model: boolean): PerformanceRule[] {
  const rules: PerformanceRule[] = [];
  if (model)
    rules.push({
      phase: 'request',
      match: { method: 'POST', path_prefix: '/v1/' },
      settings: { response_header_timeout: 180, write_timeout: 60 },
    });
  rules.push({
    phase: 'response',
    match: { content_type: 'text/event-stream' },
    settings: {
      gzip_enabled: false,
      cache_no_store: true,
      flush_immediately: true,
      response_body_timeout: 90,
    },
  });
  return rules;
}

type Props = {
  id: string;
  schema: SitePerformancePolicies;
  rules: PerformanceRule[];
  error?: number;
  onChange: (next: PerformanceRule[]) => void;
};

export function ConditionalRules({
  id,
  schema,
  rules,
  error,
  onChange,
}: Props) {
  const t = useTranslations('performancePolicies');
  const c = useTranslations('performancePolicies.conditions');
  const [open, setOpen] = useState<number>();
  function append(next: PerformanceRule[]) {
    onChange([...rules, ...next]);
    setOpen(rules.length);
  }
  function move(index: number, offset: number) {
    const next = rules.slice();
    const target = index + offset;
    [next[index], next[target]] = [next[target], next[index]];
    onChange(next);
    setOpen(target);
  }
  return (
    <Card>
      <CardHeader className='flex flex-wrap items-center justify-between gap-3'>
        <CardTitle className='text-base'>{c('title')}</CardTitle>
        <div className='flex flex-wrap gap-2'>
          {(['request', 'response'] as const).map((phase) => (
            <Button
              key={phase}
              type='button'
              size='sm'
              variant='outline'
              data-testid={'add-' + phase}
              disabled={rules.length >= 32}
              onClick={() => append([{ phase, match: {}, settings: {} }])}
            >
              {c('add_' + phase)}
            </Button>
          ))}
        </div>
      </CardHeader>
      <CardContent className='flex flex-col gap-4'>
        <FieldDescription>{c('hint')}</FieldDescription>
        {!rules.length && (
          <div className='flex flex-wrap items-center gap-2'>
            <span className='mr-1 text-sm font-medium'>{c('preset')}</span>
            <Button
              type='button'
              variant='dashed'
              size='sm'
              data-testid='preset-stream'
              onClick={() => append(preset(false))}
            >
              {c('stream')}
            </Button>
            <Button
              type='button'
              variant='dashed'
              size='sm'
              data-testid='preset-llm'
              onClick={() => append(preset(true))}
            >
              {c('llm')}
            </Button>
          </div>
        )}
        {rules.map((rule, index) => {
          const expanded = error === index || open === index;
          const prefix = 'rule-' + index;
          const fields = parameters(rule, schema);
          const { settings, match } = rule;
          const conditions: (keyof PerformanceRule['match'])[] = [
            'method',
            'path',
            'path_prefix',
            'header_name',
            'header_value',
          ];
          if (rule.phase === 'response')
            conditions.push('content_type', 'status');
          function replace(next: PerformanceRule) {
            onChange(rules.map((item, i) => (i === index ? next : item)));
            setOpen(index);
          }
          function update(key: string, value: PerformanceValue | undefined) {
            const next = { ...settings };
            if (value === undefined) delete next[key];
            else next[key] = value;
            replace({ ...rule, settings: next });
          }
          const available = fields.filter((p) => !(p.key in settings));
          return (
            <div
              key={index}
              className='min-w-0 border-t border-dashed pt-3'
              data-testid={prefix}
            >
              <div className='flex items-center gap-3'>
                <button
                  id={id + '-' + prefix}
                  type='button'
                  className='flex min-w-0 flex-1 items-center gap-2 text-left text-sm'
                  aria-expanded={expanded}
                  data-testid={prefix + '-toggle'}
                  onClick={() => setOpen(expanded ? undefined : index)}
                >
                  {expanded ? (
                    <ChevronUp className='size-4 shrink-0' />
                  ) : (
                    <ChevronDown className='size-4 shrink-0' />
                  )}
                  <span className='shrink-0 font-medium tabular-nums'>
                    {index + 1} · {c(rule.phase)}
                  </span>
                  <span className='min-w-0 truncate font-mono text-xs text-muted-foreground'>
                    {conditions
                      .filter(
                        (k) => match[k] !== undefined && k !== 'header_value',
                      )
                      .map((k) =>
                        k === 'path_prefix' ? match[k] + '*' : match[k],
                      )
                      .join(' · ')}
                  </span>
                </button>
                <ListActions>
                  <ListActionButton
                    icon={ArrowUp}
                    label={c('up')}
                    disabled={!index}
                    data-testid={prefix + '-up'}
                    onClick={() => move(index, -1)}
                  />
                  <ListActionButton
                    icon={ArrowDown}
                    label={c('down')}
                    disabled={index === rules.length - 1}
                    data-testid={prefix + '-down'}
                    onClick={() => move(index, 1)}
                  />
                  <ListActionButton
                    icon={Trash2}
                    tone='destructive'
                    label={t('delete')}
                    data-testid={prefix + '-delete'}
                    onClick={() => {
                      onChange(rules.filter((_, i) => i !== index));
                      setOpen(undefined);
                    }}
                  />
                </ListActions>
              </div>
              {!expanded && (
                <div className='mt-1 pl-6 text-xs text-muted-foreground'>
                  {Object.entries(settings)
                    .map(
                      ([key, value]) =>
                        t('fields.' + key + '.label') +
                        ' · ' +
                        (typeof value === 'number' || value === ''
                          ? value
                          : t('choices.' + value)),
                    )
                    .join(' / ')}
                </div>
              )}
              {expanded && (
                <div className='mt-4 flex flex-col gap-4'>
                  {error === index && <FieldError>{c('invalid')}</FieldError>}
                  <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-3'>
                    {conditions.map((key) => {
                      const input = id + '-' + prefix + '-' + key;
                      return (
                        <Field key={key}>
                          <FieldLabel htmlFor={input}>{c(key)}</FieldLabel>
                          <Input
                            id={input}
                            data-testid={prefix + '-' + key}
                            value={match[key] ?? ''}
                            disabled={
                              (key === 'path' && !!match.path_prefix) ||
                              (key === 'path_prefix' && !!match.path)
                            }
                            type={key === 'status' ? 'number' : 'text'}
                            maxLength={1024}
                            onChange={(e) => {
                              const value = e.target.value;
                              const next = { ...match };
                              if (!value) delete next[key];
                              else if (key === 'status')
                                next.status = Number(value);
                              else
                                next[key] =
                                  key === 'method'
                                    ? value.toUpperCase()
                                    : value;
                              replace({ ...rule, match: next });
                            }}
                          />
                        </Field>
                      );
                    })}
                  </div>
                  <FieldDescription>{c('matchHint')}</FieldDescription>
                  <div className='grid gap-4 md:grid-cols-2'>
                    {fields
                      .filter((p) => p.key in settings)
                      .map((p) => {
                        const key = p.key;
                        const input = id + '-' + prefix + '-' + key;
                        const choices =
                          p.choices ??
                          (typeof p.default === 'boolean'
                            ? ['true', 'false']
                            : null);
                        return (
                          <Field key={key}>
                            <div className='flex items-center justify-between gap-2'>
                              <FieldLabel htmlFor={input}>
                                {t('fields.' + key + '.label')}
                              </FieldLabel>
                              <ListActionButton
                                icon={X}
                                label={c('remove')}
                                data-testid={prefix + '-remove-' + key}
                                onClick={() => update(key, undefined)}
                              />
                            </div>
                            {choices ? (
                              <Select
                                value={String(settings[key])}
                                onValueChange={(v) =>
                                  update(
                                    key,
                                    typeof p.default === 'boolean'
                                      ? v === 'true'
                                      : v,
                                  )
                                }
                              >
                                <SelectTrigger
                                  className='w-full'
                                  id={input}
                                  data-testid={prefix + '-' + key}
                                >
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  {choices.map((v) => (
                                    <SelectItem
                                      key={v}
                                      value={v}
                                      data-testid={prefix + '-' + key + '-' + v}
                                    >
                                      {t('choices.' + v)}
                                    </SelectItem>
                                  ))}
                                </SelectContent>
                              </Select>
                            ) : (
                              <Input
                                id={input}
                                data-testid={prefix + '-' + key}
                                type='number'
                                min={p.min}
                                max={p.max}
                                value={String(settings[key])}
                                onChange={(e) =>
                                  update(
                                    key,
                                    e.target.value === ''
                                      ? ''
                                      : Number(e.target.value),
                                  )
                                }
                              />
                            )}
                            <FieldDescription>
                              {t('fields.' + key + '.help')}{' '}
                              {p.min !== undefined &&
                                p.max !== undefined &&
                                t('range', { min: p.min, max: p.max })}
                            </FieldDescription>
                          </Field>
                        );
                      })}
                  </div>
                  {available.length > 0 && (
                    <Select
                      value=''
                      onValueChange={(key) => {
                        const param = available.find((p) => p.key === key);
                        if (param) update(param.key, param.default);
                      }}
                    >
                      <SelectTrigger
                        aria-label={c('addField')}
                        data-testid={prefix + '-add-field'}
                      >
                        <SelectValue placeholder={c('addField')} />
                      </SelectTrigger>
                      <SelectContent>
                        {available.map((p) => (
                          <SelectItem
                            value={p.key}
                            data-testid={prefix + '-add-' + p.key}
                            key={p.key}
                          >
                            {t('fields.' + p.key + '.label')}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </CardContent>
    </Card>
  );
}
