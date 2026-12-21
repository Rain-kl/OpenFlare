'use client';

import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, Gauge } from 'lucide-react';
import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { useTranslations } from 'next-intl';
import { type FormEvent, useId, useState } from 'react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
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
import { Separator } from '@/components/ui/separator';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  PerformanceService,
  SitePerformanceService,
  sitePerformanceQueryKey,
  type PerformanceRule,
  type SitePerformancePolicies,
  type PerformanceSettings,
  type PerformanceParameter,
  type PerformancePolicy,
  type PerformanceValue,
} from '@/lib/services/openflare';
import {
  ConditionalRules,
  getFirstRuleErrorTarget,
  validateRuleDetails,
} from './conditional-rules';
import { cn } from '@/lib/utils';

export const performancePoliciesQueryKey = [
  'openflare',
  'performance-policies',
] as const;

const automaticFields = new Set(['threads', 'upstream_keepalive_pool_size']);

interface Props {
  site?: boolean;
  copy?: boolean;
  policy?: PerformancePolicy;
  schema?: SitePerformancePolicies;
  parameters: PerformanceParameter[];
}

export function PolicyEditor({
  policy,
  parameters,
  schema,
  site = false,
  copy = false,
}: Props) {
  const t = useTranslations('performancePolicies');
  const router = useRouter();
  const client = useQueryClient();
  const id = useId();
  const formId = `${id}-form`;
  const back = site ? '/performance?scope=site' : '/performance';
  const [initialState] = useState(() => {
    const initialValues: PerformanceSettings = {};
    for (const p of parameters) {
      const value = policy?.settings[p.key];
      if (value !== undefined && !Array.isArray(value)) {
        initialValues[p.key] = value;
      } else if (!site) {
        initialValues[p.key] = p.default;
      }
    }
    const initialName = copy ? '' : (policy?.name ?? '');
    const initialRules = policy?.settings.rules ?? [];
    return {
      name: initialName,
      values: initialValues,
      rules: initialRules,
      snapshot: JSON.stringify({
        name: initialName,
        values: initialValues,
        rules: initialRules,
      }),
    };
  });
  const [name, setName] = useState(initialState.name);
  const [nameInvalid, setNameInvalid] = useState(false);
  const [rules, setRules] = useState<PerformanceRule[]>(initialState.rules);
  const [ruleError, setRuleError] = useState<number>();
  const [values, setValues] = useState<PerformanceSettings>(
    initialState.values,
  );
  const isDirty =
    JSON.stringify({ name, values, rules }) !== initialState.snapshot;
  const groups = [...new Set(parameters.map(({ group }) => group))];
  const [group, setGroup] = useState(() => groups[0] ?? '');
  const [saving, setSaving] = useState(false);
  const [invalid, setInvalid] = useState<string>();
  const automatic = values.threads_auto === true;

  function update(key: string, value: PerformanceValue | undefined) {
    setValues((current) => {
      const next = { ...current };
      if (value === undefined || (site && value === '')) delete next[key];
      else next[key] = value;
      return next;
    });
    if (invalid === key) setInvalid(undefined);
  }

  function focusElement(elementId: string) {
    requestAnimationFrame(() => {
      document.getElementById(elementId)?.focus();
    });
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    const trimmedName = name.trim();
    if (!trimmedName) {
      setNameInvalid(true);
      focusElement(`${id}-name`);
      return;
    }

    const settings = { ...values };
    for (const { key, group, min, max, default: defaultValue } of parameters) {
      if (values[key] === undefined || min === undefined || max === undefined)
        continue;
      const raw = String(values[key]).trim();
      const number = Number(raw);
      if (raw && Number.isInteger(number) && number >= min && number <= max) {
        settings[key] = number;
        continue;
      }
      if (automatic && automaticFields.has(key)) {
        settings[key] = defaultValue;
        continue;
      }
      setGroup(group);
      setInvalid(key);
      focusElement(`${id}-${key}`);
      return;
    }
    if (schema) {
      const index = rules.findIndex(
        (rule) => Object.keys(validateRuleDetails(rule, schema)).length > 0,
      );
      if (index !== -1) {
        const ruleErrors = validateRuleDetails(rules[index], schema);
        const firstTarget = getFirstRuleErrorTarget(ruleErrors);
        setRuleError(index);
        focusElement(
          firstTarget
            ? `${id}-rule-${index}-${firstTarget}`
            : `${id}-rule-${index}`,
        );
        return;
      }
    }
    setSaving(true);
    try {
      const service = site ? SitePerformanceService : PerformanceService;
      await service.save(copy ? undefined : policy?.id, {
        name: trimmedName,
        settings: site && rules.length ? { ...settings, rules } : settings,
      });
      toast.success(t('saved'));
      await client.invalidateQueries({
        queryKey: site ? sitePerformanceQueryKey : performancePoliciesQueryKey,
      });
      router.push(back);
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t('operationFailed'),
      );
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className='flex w-full flex-col gap-6 px-1 py-6'>
      <div className='flex flex-col gap-4'>
        <Button
          variant='ghost'
          size='sm'
          className='-ml-2 w-fit text-xs'
          asChild
        >
          <Link href={back}>
            <ArrowLeft data-icon='inline-start' />
            {t('back')}
          </Link>
        </Button>

        <div className='flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between'>
          <div className='flex flex-col gap-1.5'>
            <div className='flex flex-wrap items-center gap-2'>
              <Gauge className='size-5 text-primary' />
              <h1 className='text-2xl font-semibold tracking-tight'>
                {site
                  ? policy && !copy
                    ? t('siteEdit')
                    : t('siteCreate')
                  : policy && !copy
                    ? t('edit')
                    : t('create')}
              </h1>
              {isDirty && (
                <Badge variant='warning' data-testid='performance-dirty'>
                  {t('unsavedChanges')}
                </Badge>
              )}
            </div>
            <p className='text-sm text-muted-foreground'>
              {site ? t('siteEditDescription') : t('editDescription')}
            </p>
          </div>
          <div className='flex flex-wrap items-center gap-2 sm:shrink-0'>
            <Button
              type='button'
              variant='outline'
              disabled={saving}
              onClick={() => router.push(back)}
            >
              {t('cancel')}
            </Button>
            <Button
              type='submit'
              form={formId}
              data-testid='performance-save'
              disabled={saving || !name.trim()}
            >
              {saving && <Spinner data-icon='inline-start' />}
              {t('save')}
            </Button>
          </div>
        </div>
      </div>

      <form
        id={formId}
        className='flex flex-col gap-6'
        onSubmit={(event) => void save(event)}
        noValidate
      >
        <Card>
          <CardHeader>
            <CardTitle className='text-base'>{t('basicInfo')}</CardTitle>
          </CardHeader>
          <CardContent>
            <Field className='max-w-lg' data-invalid={nameInvalid || undefined}>
              <FieldLabel htmlFor={`${id}-name`}>{t('name')}</FieldLabel>
              <Input
                id={`${id}-name`}
                value={name}
                maxLength={100}
                placeholder={site ? t('sitePlaceholder') : t('namePlaceholder')}
                data-testid='performance-name'
                aria-invalid={nameInvalid || undefined}
                aria-describedby={nameInvalid ? `${id}-name-error` : undefined}
                onChange={(event) => {
                  setName(event.target.value);
                  if (nameInvalid && event.target.value.trim()) {
                    setNameInvalid(false);
                  }
                }}
                required
              />
              {nameInvalid && (
                <FieldError id={`${id}-name-error`}>
                  {t('nameRequired')}
                </FieldError>
              )}
            </Field>
          </CardContent>
        </Card>

        {groups.length > 0 && (
          <div id={`${id}-base-section`} className='w-full'>
            <Tabs value={group} onValueChange={setGroup} className='w-full'>
              <TabsList
                variant='line'
                className='mb-4 h-auto max-w-full flex-wrap justify-start gap-x-6 gap-y-2'
              >
                {groups.map((key) => {
                  const overrideCount = site
                    ? parameters.filter(
                        (parameter) =>
                          parameter.group === key &&
                          values[parameter.key] !== undefined,
                      ).length
                    : 0;
                  return (
                    <TabsTrigger
                      key={key}
                      value={key}
                      data-testid={'performance-group-' + key}
                      className='flex-none gap-1.5 px-0 pb-2 text-xs font-semibold'
                    >
                      <span>{t(`groups.${key}`)}</span>
                      {overrideCount > 0 && (
                        <Badge
                          variant='secondary'
                          className='h-4 px-1.5 tabular-nums'
                        >
                          {overrideCount}
                        </Badge>
                      )}
                    </TabsTrigger>
                  );
                })}
              </TabsList>

              {groups.map((key) => {
                const groupParameters = parameters.filter(
                  (parameter) => parameter.group === key,
                );
                const toggleParameters = groupParameters.filter(
                  (parameter) =>
                    !site && typeof parameter.default === 'boolean',
                );
                const valueParameters = groupParameters.filter(
                  (parameter) => site || typeof parameter.default !== 'boolean',
                );

                return (
                  <TabsContent
                    key={key}
                    value={key}
                    className='focus-visible:outline-none'
                  >
                    <Card>
                      <CardHeader>
                        <CardTitle className='text-base'>
                          {t(`groups.${key}`)}
                        </CardTitle>
                      </CardHeader>
                      <CardContent className='flex flex-col gap-6'>
                        {toggleParameters.length > 0 && (
                          <FieldGroup
                            className={cn(
                              'grid gap-3',
                              toggleParameters.length > 1 && 'md:grid-cols-2',
                            )}
                          >
                            {toggleParameters.map((parameter) => {
                              const inputID = `${id}-${parameter.key}`;
                              const descriptionID = `${inputID}-help`;
                              const label = t(`fields.${parameter.key}.label`);
                              const isInvalid = invalid === parameter.key;

                              return (
                                <Field
                                  key={parameter.key}
                                  orientation='horizontal'
                                  data-invalid={isInvalid || undefined}
                                  className='justify-between gap-4 rounded-lg border border-dashed p-4'
                                >
                                  <FieldContent>
                                    <FieldLabel
                                      htmlFor={inputID}
                                      className='cursor-pointer'
                                    >
                                      {label}
                                    </FieldLabel>
                                    <FieldDescription id={descriptionID}>
                                      {t(`fields.${parameter.key}.help`)}
                                    </FieldDescription>
                                  </FieldContent>
                                  <Switch
                                    id={inputID}
                                    className='self-center'
                                    checked={values[parameter.key] === true}
                                    onCheckedChange={(value) =>
                                      update(parameter.key, value)
                                    }
                                    aria-describedby={descriptionID}
                                  />
                                </Field>
                              );
                            })}
                          </FieldGroup>
                        )}

                        {toggleParameters.length > 0 &&
                          valueParameters.length > 0 && <Separator />}

                        {valueParameters.length > 0 && (
                          <FieldGroup className='grid gap-x-6 gap-y-5 md:grid-cols-2'>
                            {valueParameters.map((parameter) => {
                              const {
                                key: paramKey,
                                choices,
                                min,
                                max,
                              } = parameter;
                              const inputID = `${id}-${paramKey}`;
                              const descriptionID = `${inputID}-help`;
                              const boolean =
                                typeof parameter.default === 'boolean';
                              const current = values[paramKey];
                              const errorID = `${inputID}-error`;
                              const label = t(`fields.${paramKey}.label`);
                              const disabled =
                                automatic && automaticFields.has(paramKey);
                              const isInvalid =
                                !disabled && invalid === paramKey;

                              return (
                                <Field
                                  key={paramKey}
                                  data-invalid={isInvalid || undefined}
                                  data-disabled={disabled || undefined}
                                >
                                  <div className='flex items-center justify-between gap-2'>
                                    <FieldLabel htmlFor={inputID}>
                                      {label}
                                    </FieldLabel>
                                    {site &&
                                      !choices &&
                                      !boolean &&
                                      current !== undefined && (
                                        <Button
                                          type='button'
                                          size='xs'
                                          variant='ghost'
                                          data-testid={'inherit-' + paramKey}
                                          onClick={() =>
                                            update(paramKey, undefined)
                                          }
                                        >
                                          {t('reset')}
                                        </Button>
                                      )}
                                  </div>
                                  {choices || boolean ? (
                                    <Select
                                      value={String(current ?? 'inherit')}
                                      onValueChange={(value) => {
                                        if (value === 'inherit')
                                          update(paramKey, undefined);
                                        else
                                          update(
                                            paramKey,
                                            boolean ? value === 'true' : value,
                                          );
                                      }}
                                    >
                                      <SelectTrigger
                                        data-testid={'performance-' + paramKey}
                                        id={inputID}
                                        aria-describedby={descriptionID}
                                      >
                                        <SelectValue />
                                      </SelectTrigger>
                                      <SelectContent>
                                        <SelectGroup>
                                          {site && (
                                            <SelectItem
                                              value='inherit'
                                              data-testid={
                                                'performance-' +
                                                paramKey +
                                                '-inherit'
                                              }
                                            >
                                              {t('inherit')}
                                            </SelectItem>
                                          )}
                                          {(choices ?? ['true', 'false']).map(
                                            (choice) => (
                                              <SelectItem
                                                key={choice}
                                                data-testid={
                                                  'performance-' +
                                                  paramKey +
                                                  '-' +
                                                  choice
                                                }
                                                value={choice}
                                              >
                                                {t(`choices.${choice}`)}
                                              </SelectItem>
                                            ),
                                          )}
                                        </SelectGroup>
                                      </SelectContent>
                                    </Select>
                                  ) : (
                                    <Input
                                      id={inputID}
                                      type='number'
                                      min={min}
                                      max={max}
                                      step={1}
                                      value={String(current ?? '')}
                                      data-testid={'performance-' + paramKey}
                                      placeholder={
                                        site ? t('inherit') : undefined
                                      }
                                      disabled={disabled}
                                      aria-invalid={isInvalid || undefined}
                                      aria-describedby={
                                        isInvalid
                                          ? `${descriptionID} ${errorID}`
                                          : descriptionID
                                      }
                                      onChange={(event) =>
                                        update(paramKey, event.target.value)
                                      }
                                      onBlur={() => {
                                        if (
                                          !site &&
                                          String(values[paramKey]).trim() === ''
                                        ) {
                                          update(paramKey, parameter.default);
                                        }
                                      }}
                                    />
                                  )}
                                  <FieldDescription id={descriptionID}>
                                    {t(`fields.${paramKey}.help`)}{' '}
                                    {site &&
                                      min !== undefined &&
                                      max !== undefined &&
                                      t('range', { min, max })}
                                  </FieldDescription>
                                  {isInvalid &&
                                    min !== undefined &&
                                    max !== undefined && (
                                      <FieldError id={errorID}>
                                        {t('range', { min, max })}
                                      </FieldError>
                                    )}
                                </Field>
                              );
                            })}
                          </FieldGroup>
                        )}
                      </CardContent>
                    </Card>
                  </TabsContent>
                );
              })}
            </Tabs>
          </div>
        )}

        {site && schema?.rule_parameters && schema.response_parameters && (
          <ConditionalRules
            id={id}
            schema={schema}
            baseSettings={values}
            rules={rules}
            error={ruleError}
            onChange={(next) => {
              setRules(next);
              setRuleError(undefined);
            }}
          />
        )}
      </form>
    </div>
  );
}
