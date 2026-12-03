import { Plus, Trash2 } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { useMemo, useState } from 'react';
import { allCountries } from 'country-region-data';

import { Button } from '@/components/ui/button';
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import type {
  SmartDNSFlowPredicate,
  SmartDNSFlowSwitchCase,
} from '@/lib/services/openflare';
import { createCountryOptions } from '@/lib/utils/geo-options';
import { PolicyMultiSelect } from './policy-filter-fields';

type MatchField = SmartDNSFlowPredicate['field'];

const fields: MatchField[] = [
  'area',
  'country',
  'continent',
  'region',
  'qtype',
  'ip',
  'asn',
  'asn_name',
  'time',
];
const continents = ['AF', 'AN', 'AS', 'EU', 'NA', 'OC', 'SA'] as const;
const areas = [
  'mainland_china',
  'hk_mo_tw',
  'jp_kr',
  'southeast_asia',
  'north_america',
  'europe',
] as const;
const recordTypes = ['A', 'AAAA'] as const;
const defaultTimeZone = 'Asia/Shanghai';
const timeZones = [
  'UTC',
  defaultTimeZone,
  'Asia/Hong_Kong',
  'Asia/Tokyo',
  'Asia/Seoul',
  'Asia/Singapore',
  'Europe/London',
  'Europe/Berlin',
  'Europe/Moscow',
  'America/New_York',
  'America/Los_Angeles',
];

export function isDefaultBranch(branch: SmartDNSFlowSwitchCase) {
  return !branch.match?.length && !branch.condition.trim();
}

function newPredicate(field: MatchField): SmartDNSFlowPredicate {
  if (field === 'time')
    return { field, start: '20:00', end: '00:00', time_zone: defaultTimeZone };
  if (field === 'asn_name') return { field, operator: 'contains', values: [] };
  return { field, values: [] };
}

export function BranchMatchFields({
  branch,
  onChange,
}: {
  branch: SmartDNSFlowSwitchCase;
  onChange: (patch: Partial<SmartDNSFlowSwitchCase>) => void;
}) {
  const t = useTranslations('smartdns.flow');
  const prefix = `sdns-flow-match-${branch.id}`;
  const [mode, setMode] = useState(
    branch.match?.length
      ? 'visual'
      : isDefaultBranch(branch)
        ? 'default'
        : 'expression',
  );
  const predicates = branch.match ?? [];
  const setPredicates = (match: SmartDNSFlowPredicate[]) =>
    onChange({ match, condition: '' });

  return (
    <>
      <OptionField
        id={`${prefix}-mode`}
        label={t('matchMode')}
        value={mode}
        options={['visual', 'default', 'expression'].map((value) => ({
          value,
          label: t(`matchModes.${value}`),
        }))}
        onChange={(value) => {
          setMode(value);
          onChange({
            match: value === 'visual' ? [newPredicate('country')] : undefined,
            condition: value === 'expression' ? branch.condition : '',
          });
        }}
      />
      {mode === 'expression' && (
        <Field>
          <FieldLabel htmlFor={`${prefix}-expression`}>
            {t('branchExpression')}
          </FieldLabel>
          <Input
            id={`${prefix}-expression`}
            className='font-mono'
            value={branch.condition}
            placeholder='client.country == "CN"'
            onChange={(event) => onChange({ condition: event.target.value })}
          />
        </Field>
      )}
      {mode === 'visual' && (
        <>
          <FieldDescription>{t('matchAllHint')}</FieldDescription>
          {predicates.map((predicate, index) => {
            const id = `${prefix}-${index}`;
            const update = (next: SmartDNSFlowPredicate) =>
              setPredicates(
                predicates.map((item, itemIndex) =>
                  itemIndex === index ? next : item,
                ),
              );
            return (
              <div key={id} className='flex min-w-0 flex-col gap-2'>
                <div className='flex items-end gap-2'>
                  <OptionField
                    id={`${id}-field`}
                    label={t('matchField')}
                    value={predicate.field}
                    options={fields.map((field) => ({
                      value: field,
                      label: t(`matchFields.${field}`),
                    }))}
                    onChange={(field) =>
                      update(newPredicate(field as MatchField))
                    }
                  />
                  {predicates.length > 1 && (
                    <Button
                      variant='ghost'
                      size='icon'
                      aria-label={t('removeMatch')}
                      onClick={() =>
                        setPredicates(
                          predicates.filter(
                            (_, itemIndex) => index !== itemIndex,
                          ),
                        )
                      }
                    >
                      <Trash2 />
                    </Button>
                  )}
                </div>
                <PredicateValue
                  key={predicate.field}
                  id={id}
                  predicate={predicate}
                  onChange={update}
                />
              </div>
            );
          })}
          <Button
            variant='outline'
            size='sm'
            className='self-start'
            onClick={() =>
              setPredicates([...predicates, newPredicate('country')])
            }
          >
            <Plus data-icon='inline-start' />
            {t('addMatch')}
          </Button>
        </>
      )}
    </>
  );
}

function PredicateValue({
  id,
  predicate,
  onChange,
}: {
  id: string;
  predicate: SmartDNSFlowPredicate;
  onChange: (value: SmartDNSFlowPredicate) => void;
}) {
  const t = useTranslations('smartdns.flow');
  const locale = useLocale();
  const countries = useMemo(() => createCountryOptions(locale), [locale]);
  const values = predicate.values ?? [];
  const update = (patch: Partial<SmartDNSFlowPredicate>) =>
    onChange({ ...predicate, ...patch });

  if (predicate.field === 'time') {
    const zone = predicate.time_zone ?? defaultTimeZone;
    const options = [...new Set([...timeZones, zone])].map((value) => ({
      value,
      label: value,
    }));
    return (
      <>
        <OptionField
          id={`${id}-zone`}
          label={t('timeZone')}
          options={options}
          value={zone}
          onChange={(time_zone) => update({ time_zone })}
        />
        <div className='grid grid-cols-2 gap-2'>
          {(['start', 'end'] as const).map((field) => (
            <Field key={field}>
              <FieldLabel htmlFor={`${id}-${field}`}>
                {t(field === 'start' ? 'timeStart' : 'timeEnd')}
              </FieldLabel>
              <Input
                id={`${id}-${field}`}
                type='time'
                value={predicate[field] ?? ''}
                onChange={(event) => update({ [field]: event.target.value })}
              />
            </Field>
          ))}
        </div>
        <FieldDescription>{t('timeHint')}</FieldDescription>
      </>
    );
  }

  if (predicate.field === 'asn_name') {
    const operator = predicate.operator ?? 'contains';
    return (
      <>
        <OptionField
          id={`${id}-operator`}
          label={t('matchOperator')}
          value={operator}
          options={[
            { value: 'contains', label: t('contains') },
            { value: 'regex', label: t('regex') },
          ]}
          onChange={(value) =>
            update({ operator: value as 'contains' | 'regex' })
          }
        />
        <Field>
          <FieldLabel htmlFor={`${id}-value`}>{t('matchValue')}</FieldLabel>
          <Input
            id={`${id}-value`}
            value={values[0] ?? ''}
            onChange={(event) => update({ values: [event.target.value] })}
          />
          <FieldDescription>
            {t(operator === 'regex' ? 'regexHint' : 'asnNameHint')}
          </FieldDescription>
        </Field>
      </>
    );
  }

  if (predicate.field === 'ip' || predicate.field === 'asn') {
    return (
      <Field>
        <FieldLabel htmlFor={`${id}-value`}>
          {t(`matchFields.${predicate.field}`)}
        </FieldLabel>
        <Input
          id={`${id}-value`}
          className='font-mono'
          value={values.join(',')}
          placeholder={
            predicate.field === 'ip'
              ? '203.0.113.0/24, 2001:db8::1'
              : 'AS4134, AS4809'
          }
          onChange={(event) =>
            update({ values: event.target.value.split(',') })
          }
        />
        <FieldDescription>{t('matchListHint')}</FieldDescription>
      </Field>
    );
  }

  const labeledOptions = (
    items: readonly string[],
    label: (value: string) => string,
  ) =>
    items.map((value) => ({
      value,
      label: label(value),
      searchText: `${label(value)} ${value}`,
    }));
  const options = {
    area: () => labeledOptions(areas, (value) => t(`areaNames.${value}`)),
    country: () => countries,
    continent: () =>
      labeledOptions(continents, (value) => t(`continentNames.${value}`)),
    region: () => {
      const countryLabels = new Map(
        countries.map((country) => [country.value, country.label]),
      );
      return allCountries.flatMap(([country, code, regions]) =>
        regions
          .filter(([, suffix]) => /^[A-Z0-9]{1,3}$/.test(suffix))
          .map(([name, suffix]) => ({
            value: `${code}-${suffix}`,
            label: `${countryLabels.get(code) ?? country} · ${name}`,
            searchText: `${country} ${name} ${code}-${suffix}`,
          })),
      );
    },
    qtype: () => labeledOptions(recordTypes, (value) => value),
  }[predicate.field]();
  return (
    <PolicyMultiSelect
      id={`${id}-value`}
      label={t(`matchFields.${predicate.field}`)}
      value={values}
      options={options}
      onChange={(values) => update({ values })}
    />
  );
}

function OptionField({
  id,
  label,
  value,
  options,
  onChange,
}: {
  id: string;
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
}) {
  return (
    <Field className='min-w-0'>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger id={id} className='w-full'>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectGroup>
            {options.map((option) => (
              <SelectItem key={option.value} value={option.value}>
                {option.label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </Field>
  );
}
