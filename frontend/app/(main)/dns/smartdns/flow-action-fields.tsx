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
import type { SmartDNSFlowNodeData } from '@/lib/services/openflare';
import { answerLimits, isValidAnswerSetting } from './flow-graph';
import { PolicyFilterFields } from './policy-filter-fields';

const defaultWeights = { latency: 0.55, load: 0.3, geo: 0.15 };

export function FlowActionFields({
  data,
  onChange,
}: {
  data: SmartDNSFlowNodeData;
  onChange: (patch: Partial<SmartDNSFlowNodeData>) => void;
}) {
  const t = useTranslations('smartdns.flow');
  const tp = useTranslations('smartdns.policies');
  const filters = {
    node_ids: data.filters?.node_ids ?? [],
    countries: data.filters?.countries ?? [],
    tags: data.filters?.tags ?? [],
  };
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
  const answerFields = [
    { key: 'max_answers', label: tp('maxAnswers') },
    { key: 'ttl', label: tp('ttlLabel') },
  ] as const;
  return (
    <FieldGroup className='gap-4'>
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
              <SelectItem value='load_balance'>{tp('strategyLB')}</SelectItem>
            </SelectGroup>
          </SelectContent>
        </Select>
      </Field>
      <FieldSet className='gap-2'>
        <FieldLegend variant='label'>{t('branchAnswers')}</FieldLegend>
        <FieldDescription id='sdns-flow-answer-inheritance'>
          {t('answerInheritance')}
        </FieldDescription>
        <div className='grid grid-cols-2 gap-3'>
          {answerFields.map(({ key, label }) => {
            const id = `sdns-flow-${key}`;
            const value = data[key];
            const invalid =
              value !== undefined && !isValidAnswerSetting(key, value);
            return (
              <Field key={key} data-invalid={invalid}>
                <FieldLabel htmlFor={id}>{label}</FieldLabel>
                <Input
                  id={id}
                  name={key}
                  type='number'
                  inputMode='numeric'
                  step={1}
                  {...answerLimits[key]}
                  value={Number.isNaN(value) ? '' : (value ?? '')}
                  aria-invalid={invalid}
                  aria-describedby={
                    invalid
                      ? `sdns-flow-answer-inheritance ${id}-error`
                      : 'sdns-flow-answer-inheritance'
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
                  <FieldError id={`${id}-error`}>
                    {t('answerOverrideRange', answerLimits[key])}
                  </FieldError>
                )}
              </Field>
            );
          })}
        </div>
      </FieldSet>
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
                setWeightText((previous) => ({ ...previous, [key]: value }));
                if (value.trim() && Number.isFinite(Number(value)))
                  onChange({ weights: { ...weights, [key]: Number(value) } });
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
          onCheckedChange={(use_tag_weights) => onChange({ use_tag_weights })}
        />
      </Field>
      <PolicyFilterFields
        id='sdns-flow-filter'
        value={filters}
        onChange={(patch) => onChange({ filters: { ...filters, ...patch } })}
      />
    </FieldGroup>
  );
}
