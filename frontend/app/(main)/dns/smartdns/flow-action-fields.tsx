import { useTranslations } from 'next-intl';
import { useState } from 'react';

import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import type {
  SmartDNSFlowNodeData,
  SmartDNSPolicyFilters,
} from '@/lib/services/openflare';
import { answerLimits, isValidAnswerSetting } from './flow-graph';
import { PolicyFilterFields } from './policy-filter-fields';

const defaultWeights = { latency: 0.55, load: 0.3, geo: 0.15 };
const emptyFilters: SmartDNSPolicyFilters = {
  node_ids: [],
  countries: [],
  tags: [],
};

export function FlowActionFields({
  data,
  onChange,
}: {
  data: SmartDNSFlowNodeData;
  onChange: (patch: Partial<SmartDNSFlowNodeData>) => void;
}) {
  const t = useTranslations('smartdns.flow');
  const tp = useTranslations('smartdns.policies');
  const filters = data.filters ?? emptyFilters;
  const backup = data.backup;
  const weights = data.weights ?? defaultWeights;
  const [weightText, setWeightText] = useState({
    latency: String(weights.latency),
    load: String(weights.load),
    geo: String(weights.geo),
  });
  const weightFields = [
    { key: 'latency', label: t('wLatency') },
    { key: 'load', label: t('wLoad') },
    { key: 'geo', label: t('wGeo') },
  ] as const;
  const alias = data.target_cname !== undefined;
  const scoped = backup !== undefined || filters.exclude !== undefined;
  return (
    <FieldGroup className='gap-4'>
      <Field>
        <FieldLabel htmlFor='sdns-flow-outcome'>{t('outcome')}</FieldLabel>
        <Select
          value={alias ? 'cname' : data.no_data ? 'empty' : 'resolve'}
          onValueChange={(value) => {
            setWeightText({ latency: '0.55', load: '0.3', geo: '0.15' });
            onChange({
              mode: undefined,
              filters: undefined,
              weights: undefined,
              use_tag_weights: undefined,
              max_answers: undefined,
              strict_pool: undefined,
              backup: undefined,
              ttl: value === 'empty' ? undefined : data.ttl,
              target_cname: value === 'cname' ? '' : undefined,
              no_data: value === 'empty' ? true : undefined,
            });
          }}
        >
          <SelectTrigger
            id='sdns-flow-outcome'
            data-testid='flow-outcome'
            className='w-full'
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem value='resolve'>{t('resolve')}</SelectItem>
              <SelectItem value='cname' data-testid='flow-outcome-cname'>
                CNAME
              </SelectItem>
              <SelectItem value='empty' data-testid='flow-outcome-empty'>
                {t('noData')}
              </SelectItem>
            </SelectGroup>
          </SelectContent>
        </Select>
        {data.no_data && <FieldDescription>{t('noDataHint')}</FieldDescription>}
      </Field>
      {alias && (
        <>
          <Field>
            <FieldLabel htmlFor='sdns-cname'>{t('cnameTarget')}</FieldLabel>
            <Input
              id='sdns-cname'
              data-testid='flow-cname-target'
              value={data.target_cname}
              placeholder='abc.cdn.example.net'
              autoCapitalize='none'
              spellCheck={false}
              onChange={(event) =>
                onChange({ target_cname: event.target.value })
              }
            />
            <FieldDescription>{t('cnameHint')}</FieldDescription>
          </Field>
          <AnswerFields
            id='sdns-cname'
            data={data}
            ttlOnly
            onChange={onChange}
          />
        </>
      )}
      {!data.no_data && !alias && (
        <>
          <Field>
            <FieldLabel htmlFor='sdns-flow-action-mode'>
              {t('actionMode')}
            </FieldLabel>
            <Select
              value={data.mode || 'smart'}
              onValueChange={(mode) => onChange({ mode })}
            >
              <SelectTrigger id='sdns-flow-action-mode' className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value='smart'>{tp('strategySmart')}</SelectItem>
                  <SelectItem value='load_balance'>
                    {tp('strategyLB')}
                  </SelectItem>
                </SelectGroup>
              </SelectContent>
            </Select>
          </Field>
          <div className='grid grid-cols-3 gap-2'>
            {weightFields.map(({ key, label }) => (
              <Field key={key}>
                <FieldLabel htmlFor={`sdns-flow-${key}`}>{label}</FieldLabel>
                <Input
                  id={`sdns-flow-${key}`}
                  type='number'
                  step='any'
                  value={weightText[key]}
                  onChange={(event) => {
                    const value = event.target.value;
                    setWeightText((previous) => ({
                      ...previous,
                      [key]: value,
                    }));
                    if (value.trim() && Number.isFinite(Number(value)))
                      onChange({
                        weights: { ...weights, [key]: Number(value) },
                      });
                  }}
                  onBlur={() =>
                    setWeightText((previous) => ({
                      ...previous,
                      [key]: String(weights[key]),
                    }))
                  }
                />
              </Field>
            ))}
          </div>
          <Field orientation='horizontal'>
            <FieldLabel htmlFor='sdns-flow-tag-weights'>
              {t('useTagWeights')}
            </FieldLabel>
            <Switch
              id='sdns-flow-tag-weights'
              checked={data.use_tag_weights ?? true}
              onCheckedChange={(use_tag_weights) =>
                onChange({ use_tag_weights })
              }
            />
          </Field>
          <FieldSet className='gap-2'>
            <FieldLegend variant='label'>{t('primaryPool')}</FieldLegend>
            <PoolFilters
              id='sdns-flow-primary'
              filters={filters}
              onChange={(filters) => onChange({ filters })}
            />
            <AnswerFields
              id='sdns-flow-primary'
              data={data}
              onChange={onChange}
            />
          </FieldSet>
          <Field orientation='horizontal'>
            <FieldLabel htmlFor='sdns-flow-strict'>
              {t('strictPool')}
            </FieldLabel>
            <Switch
              id='sdns-flow-strict'
              checked={scoped || !!data.strict_pool}
              disabled={scoped}
              onCheckedChange={(strict_pool) => onChange({ strict_pool })}
            />
          </Field>
          <FieldDescription>{t('strictPoolHint')}</FieldDescription>
          <Field orientation='horizontal'>
            <FieldLabel htmlFor='sdns-flow-backup'>
              {t('enableBackup')}
            </FieldLabel>
            <Switch
              id='sdns-flow-backup'
              checked={backup !== undefined}
              onCheckedChange={(enabled) =>
                onChange({
                  backup: enabled ? { filters: emptyFilters } : undefined,
                })
              }
            />
          </Field>
          {backup && (
            <FieldSet className='gap-2'>
              <FieldLegend variant='label'>{t('backupPool')}</FieldLegend>
              <FieldDescription>{t('backupPoolHint')}</FieldDescription>
              <PoolFilters
                id='sdns-flow-backup-pool'
                filters={backup.filters}
                onChange={(filters) =>
                  onChange({ backup: { ...backup, filters } })
                }
              />
              <AnswerFields
                id='sdns-flow-backup-pool'
                data={backup}
                backup
                onChange={(patch) =>
                  onChange({ backup: { ...backup, ...patch } })
                }
              />
              <Field orientation='horizontal'>
                <FieldLabel htmlFor='sdns-flow-overflow'>
                  {t('overloadOverflow')}
                </FieldLabel>
                <Switch
                  id='sdns-flow-overflow'
                  checked={backup.overflow ?? false}
                  onCheckedChange={(overflow) =>
                    onChange({ backup: { ...backup, overflow } })
                  }
                />
              </Field>
              <FieldDescription>{t('overloadHint')}</FieldDescription>
            </FieldSet>
          )}
        </>
      )}
    </FieldGroup>
  );
}

function PoolFilters({
  id,
  filters,
  onChange,
}: {
  id: string;
  filters: SmartDNSPolicyFilters;
  onChange: (filters: SmartDNSPolicyFilters) => void;
}) {
  const t = useTranslations('smartdns.flow');
  const excluded = filters.exclude ?? emptyFilters;
  return (
    <>
      <FieldDescription>{t('includeHint')}</FieldDescription>
      <PolicyFilterFields
        id={id}
        value={filters}
        includeNodes
        onChange={(patch) => onChange({ ...filters, ...patch })}
      />
      <details open={filters.exclude ? true : undefined} className='text-sm'>
        <summary className='cursor-pointer'>{t('exclusions')}</summary>
        <div className='flex flex-col gap-2 pt-2'>
          <FieldDescription>{t('excludeHint')}</FieldDescription>
          <PolicyFilterFields
            id={`${id}-exclude`}
            value={excluded}
            includeNodes
            exclusion
            onChange={(patch) => {
              const exclude = { ...excluded, ...patch };
              onChange({
                ...filters,
                exclude: Object.values(exclude).some((values) => values.length)
                  ? exclude
                  : undefined,
              });
            }}
          />
        </div>
      </details>
    </>
  );
}

type AnswerSettings = Pick<SmartDNSFlowNodeData, 'max_answers' | 'ttl'>;

function AnswerFields({
  id,
  data,
  backup = false,
  ttlOnly = false,
  onChange,
}: {
  id: string;
  data: AnswerSettings;
  backup?: boolean;
  ttlOnly?: boolean;
  onChange: (patch: AnswerSettings) => void;
}) {
  const t = useTranslations('smartdns.flow');
  const tp = useTranslations('smartdns.policies');
  const inheritanceId = `${id}-answer-inheritance`;
  const answerFields = [
    { key: 'max_answers', label: tp('maxAnswers') },
    { key: 'ttl', label: tp('ttlLabel') },
  ] as const;
  return (
    <>
      <FieldDescription id={inheritanceId}>
        {t(
          ttlOnly
            ? 'ttlInheritance'
            : backup
              ? 'backupInheritance'
              : 'answerInheritance',
        )}
      </FieldDescription>
      <div className='grid grid-cols-2 gap-3'>
        {answerFields.map(({ key, label }) => {
          if (ttlOnly && key !== 'ttl') return null;
          const inputId = `${id}-${key}`;
          const value = data[key];
          const invalid =
            value !== undefined && !isValidAnswerSetting(key, value);
          return (
            <Field key={key} data-invalid={invalid}>
              <FieldLabel htmlFor={inputId}>{label}</FieldLabel>
              <Input
                id={inputId}
                data-testid={inputId}
                type='number'
                inputMode='numeric'
                step={1}
                {...answerLimits[key]}
                value={Number.isNaN(value) ? '' : (value ?? '')}
                aria-invalid={invalid}
                aria-describedby={
                  invalid ? `${inheritanceId} ${inputId}-error` : inheritanceId
                }
                onChange={({ currentTarget }) => {
                  const { validity, value, valueAsNumber } = currentTarget;
                  onChange({
                    [key]:
                      value === '' && !validity.badInput
                        ? undefined
                        : valueAsNumber,
                  });
                }}
              />
              {invalid && (
                <FieldError id={`${inputId}-error`}>
                  {t('answerOverrideRange', answerLimits[key])}
                </FieldError>
              )}
            </Field>
          );
        })}
      </div>
    </>
  );
}
