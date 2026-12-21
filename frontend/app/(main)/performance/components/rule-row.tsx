'use client';

import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  ChevronDown,
  ChevronUp,
  Copy,
  Plus,
  Trash2,
  X,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';
import {
  ListActionButton,
  ListActions,
  SearchInput,
} from '@/components/common';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group';
import type {
  PerformanceParameter,
  PerformanceRule,
  PerformanceValue,
  SitePerformancePolicies,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import {
  getRuleParameterGroup,
  getRuleParameters,
  HTTP_METHODS,
  type IndexedRule,
  MAX_RULES,
  PARAMETER_UNIT_KEYS,
  QUICK_MIME_TYPES,
  type RuleValidationErrors,
  validateRuleDetails,
} from './rule-helpers';

const PICKER_GROUP_ORDER = [
  'stream',
  'upstream',
  'cache',
  'compression',
] as const;

type PathMode = 'none' | 'path_prefix' | 'path';

interface RuleRowProps {
  id: string;
  item: IndexedRule;
  phaseLength: number;
  schema: SitePerformancePolicies;
  expanded: boolean;
  showSubmitErrors: boolean;
  quotaFull: boolean;
  onToggleExpand: () => void;
  onReplace: (next: PerformanceRule) => void;
  onMove: (offset: -1 | 1) => void;
  onDuplicate: () => void;
  onDelete: () => void;
}

export function RuleRow({
  id,
  item,
  phaseLength,
  schema,
  expanded,
  showSubmitErrors,
  quotaFull,
  onToggleExpand,
  onReplace,
  onMove,
  onDuplicate,
  onDelete,
}: RuleRowProps) {
  const t = useTranslations('performancePolicies');
  const c = useTranslations('performancePolicies.conditions');
  const units = useTranslations('performancePolicies.conditions.units');

  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerQuery, setPickerQuery] = useState('');
  const [showWhyResponseOnly, setShowWhyResponseOnly] = useState(false);

  const { rule, index, phaseIndex } = item;
  const { match, settings, phase } = rule;
  const isResponse = phase === 'response';
  const prefix = `rule-${index}`;
  const fields = getRuleParameters(phase, schema);
  const errs = validateRuleDetails(rule, schema);
  const fieldErrorCount = Object.keys(errs).filter(
    (key) => !key.startsWith('_'),
  ).length;
  const visibleErrorCount = showSubmitErrors
    ? Object.keys(errs).length
    : fieldErrorCount;
  const available = fields.filter((param) => !(param.key in settings));
  const settingEntries = Object.entries(settings);
  const isFirstInPhase = phaseIndex === 0;
  const isLastInPhase = phaseIndex === phaseLength - 1;

  const filteredAvailable = available.filter((param) => {
    const keyword = pickerQuery.trim().toLowerCase();
    if (!keyword) return true;
    return (
      t(`fields.${param.key}.label`).toLowerCase().includes(keyword) ||
      param.key.toLowerCase().includes(keyword)
    );
  });
  const pickerGroups = PICKER_GROUP_ORDER.map((groupKey) => ({
    groupKey,
    items: filteredAvailable.filter(
      (param) => getRuleParameterGroup(param) === groupKey,
    ),
  })).filter((group) => group.items.length > 0);

  const conditionChips: { key: string; label: string; value: string }[] = [];
  if (match.method) {
    conditionChips.push({
      key: 'method',
      label: c('shortMethod'),
      value: match.method,
    });
  }
  if (match.path) {
    conditionChips.push({ key: 'path', label: c('path'), value: match.path });
  }
  if (match.path_prefix) {
    conditionChips.push({
      key: 'path_prefix',
      label: c('path_prefix'),
      value: match.path_prefix,
    });
  }
  if (match.header_name || match.header_value) {
    conditionChips.push({
      key: 'header',
      label: c('shortHeader'),
      value: `${match.header_name || c('unset')} = ${match.header_value || c('unset')}`,
    });
  }
  if (isResponse && match.content_type) {
    conditionChips.push({
      key: 'content_type',
      label: c('shortMime'),
      value: match.content_type,
    });
  }
  if (isResponse && match.status !== undefined) {
    conditionChips.push({
      key: 'status',
      label: c('shortStatus'),
      value: String(match.status),
    });
  }

  function errorText(
    code: RuleValidationErrors[string] | undefined,
    field?: PerformanceParameter,
  ) {
    if (!code) return null;
    if (
      code === 'invalidRange' &&
      field?.min !== undefined &&
      field.max !== undefined
    ) {
      return t('range', { min: field.min, max: field.max });
    }
    return c(`errors.${code}`);
  }

  function updateSetting(key: string, value: PerformanceValue | undefined) {
    const next = { ...settings };
    if (value === undefined) delete next[key];
    else next[key] = value;
    onReplace({ ...rule, settings: next });
  }

  function renderEffectChip(key: string, value: PerformanceValue) {
    const label = t(`fields.${key}.label`);
    if (typeof value === 'boolean') {
      if (key === 'cache_no_store') {
        return (
          <Badge key={key} variant={value ? 'warning' : 'neutral'}>
            {c(value ? 'effectNoStore' : 'effectAllowStore')}
          </Badge>
        );
      }
      if (key === 'cache_bypass') {
        return (
          <Badge key={key} variant={value ? 'warning' : 'neutral'}>
            {c(value ? 'effectBypassCache' : 'effectNormalCache')}
          </Badge>
        );
      }
      return (
        <Badge
          key={key}
          variant={key === 'gzip_enabled' && !value ? 'warning' : 'neutral'}
        >
          {label} · {t(`choices.${value}`)}
        </Badge>
      );
    }
    const unitKey = PARAMETER_UNIT_KEYS[key];
    const displayValue =
      typeof value === 'number'
        ? unitKey
          ? `${value}${units(unitKey)}`
          : String(value)
        : value === ''
          ? c('unset')
          : t(`choices.${value}`);
    return (
      <Badge key={key} variant='outline' className='border-dashed tabular-nums'>
        <span className='text-muted-foreground'>{label}</span>
        <span>{displayValue}</span>
      </Badge>
    );
  }

  function renderChoiceLabel(key: string, choice: string) {
    if (key === 'cache_no_store') {
      return c(choice === 'true' ? 'choiceBlockWrite' : 'choiceAllowWrite');
    }
    if (key === 'cache_bypass') {
      return c(choice === 'true' ? 'choiceBypass' : 'choiceNormalCache');
    }
    return t(`choices.${choice}`);
  }

  const upTooltip =
    phaseLength < 2
      ? c('singleRuleNoSort')
      : isFirstInPhase
        ? c('alreadyTop')
        : c('up');
  const downTooltip =
    phaseLength < 2
      ? c('singleRuleNoSort')
      : isLastInPhase
        ? c('alreadyBottom')
        : c('down');

  return (
    <div
      data-testid={prefix}
      className={cn(
        'min-w-0 border-t border-dashed first:border-t-0',
        visibleErrorCount > 0 && 'border-l-2 border-l-destructive',
      )}
    >
      <div className='flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-start sm:gap-3'>
        <button
          id={`${id}-${prefix}`}
          type='button'
          className='flex min-w-0 flex-1 items-start gap-2.5 rounded-md px-1 py-0.5 text-left transition-colors hover:bg-accent/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
          aria-expanded={expanded}
          data-testid={`${prefix}-toggle`}
          onClick={() => {
            setPickerOpen(false);
            setPickerQuery('');
            onToggleExpand();
          }}
        >
          {expanded ? (
            <ChevronUp
              className='mt-0.5 size-4 shrink-0 text-muted-foreground'
              aria-hidden='true'
            />
          ) : (
            <ChevronDown
              className='mt-0.5 size-4 shrink-0 text-muted-foreground'
              aria-hidden='true'
            />
          )}
          <Badge
            variant={isResponse ? 'default' : 'secondary'}
            className='mt-0.5 shrink-0 tabular-nums'
          >
            #{phaseIndex + 1}
          </Badge>
          <div className='flex min-w-0 flex-1 flex-col gap-1.5'>
            <div className='flex flex-wrap items-center gap-1.5 text-xs'>
              <span className='font-medium text-muted-foreground'>
                {c('clauseIf')}
              </span>
              {conditionChips.length > 0 ? (
                conditionChips.map((chip, chipIndex) => (
                  <span
                    key={chip.key}
                    className='inline-flex items-center gap-1.5'
                  >
                    {chipIndex > 0 && (
                      <span className='text-muted-foreground'>
                        {c('clauseAnd')}
                      </span>
                    )}
                    <Badge variant='neutral' className='font-normal'>
                      <span className='text-muted-foreground'>
                        {chip.label}
                      </span>
                      <span className='font-mono font-medium text-foreground'>
                        {chip.value}
                      </span>
                    </Badge>
                  </span>
                ))
              ) : (
                <Badge
                  variant='outline'
                  className='border-dashed text-muted-foreground'
                >
                  {c('noConditionsYet')}
                </Badge>
              )}
              {visibleErrorCount > 0 && (
                <Badge variant='destructive' className='tabular-nums'>
                  {c('errorCount', { count: visibleErrorCount })}
                </Badge>
              )}
            </div>
            <div className='flex flex-wrap items-center gap-1.5 text-xs'>
              <span className='font-medium text-muted-foreground'>
                {c('clauseThen')}
              </span>
              {settingEntries.length > 0 ? (
                settingEntries.map(([key, value]) =>
                  renderEffectChip(key, value),
                )
              ) : (
                <Badge
                  variant='outline'
                  className='border-dashed text-muted-foreground'
                >
                  {c('noOverridesYet')}
                </Badge>
              )}
            </div>
          </div>
        </button>

        <ListActions align='end' className='shrink-0'>
          <ListActionButton
            icon={ArrowUp}
            label={c('up')}
            tooltip={upTooltip}
            disabled={isFirstInPhase}
            data-testid={`${prefix}-up`}
            onClick={() => onMove(-1)}
          />
          <ListActionButton
            icon={ArrowDown}
            label={c('down')}
            tooltip={downTooltip}
            disabled={isLastInPhase}
            data-testid={`${prefix}-down`}
            onClick={() => onMove(1)}
          />
          <ListActionButton
            icon={Copy}
            label={c('duplicate')}
            tooltip={
              quotaFull ? c('limitReached', { max: MAX_RULES }) : c('duplicate')
            }
            disabled={quotaFull}
            data-testid={`${prefix}-duplicate`}
            onClick={onDuplicate}
          />
          <ListActionButton
            icon={Trash2}
            tone='destructive'
            label={t('delete')}
            tooltip={c('removeDraftTooltip')}
            data-testid={`${prefix}-delete`}
            onClick={onDelete}
          />
        </ListActions>
      </div>

      {expanded && (
        <div className='flex flex-col gap-5 border-t border-dashed bg-muted/20 px-4 py-4 sm:pl-11'>
          {showSubmitErrors && (errs._match || errs._settings) && (
            <Alert
              variant='destructive'
              className='border-dashed border-destructive/40 bg-destructive/10'
            >
              <AlertTriangle aria-hidden='true' />
              <AlertDescription>
                {[
                  errs._match ? errorText(errs._match) : null,
                  errs._settings ? errorText(errs._settings) : null,
                ]
                  .filter(Boolean)
                  .join(' ')}
              </AlertDescription>
            </Alert>
          )}

          <div className='flex flex-col gap-3'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <h4 className='text-sm font-semibold'>{c('matchTitle')}</h4>
              <span className='text-xs text-muted-foreground'>
                {c('matchAllHint')}
              </span>
            </div>

            {isResponse ? (
              <div className='flex flex-col gap-3'>
                <div className='flex flex-col gap-3 rounded-lg border border-dashed bg-background p-3'>
                  <div className='text-xs font-semibold'>
                    {c('responseFeaturesTitle')}
                  </div>
                  <div className='grid gap-4 sm:grid-cols-2'>
                    <Field
                      data-invalid={Boolean(errs.content_type) || undefined}
                    >
                      <FieldLabel htmlFor={`${id}-${prefix}-content_type`}>
                        {c('content_type')}
                      </FieldLabel>
                      <Input
                        id={`${id}-${prefix}-content_type`}
                        data-testid={`${prefix}-content_type`}
                        className='font-mono'
                        value={match.content_type ?? ''}
                        maxLength={1024}
                        placeholder='text/event-stream'
                        aria-invalid={Boolean(errs.content_type) || undefined}
                        onChange={(event) => {
                          const next = { ...match };
                          if (!event.target.value) delete next.content_type;
                          else next.content_type = event.target.value;
                          onReplace({ ...rule, match: next });
                        }}
                      />
                      <div className='flex flex-wrap gap-1.5'>
                        {QUICK_MIME_TYPES.map((mime) => (
                          <Button
                            key={mime}
                            type='button'
                            variant='dashed'
                            size='xs'
                            className='font-mono'
                            data-testid={`${prefix}-quick-ct-${mime}`}
                            onClick={() =>
                              onReplace({
                                ...rule,
                                match: { ...match, content_type: mime },
                              })
                            }
                          >
                            {mime}
                          </Button>
                        ))}
                      </div>
                      {errs.content_type ? (
                        <FieldError>{errorText(errs.content_type)}</FieldError>
                      ) : (
                        <FieldDescription>
                          {c('contentTypeHint')}
                        </FieldDescription>
                      )}
                    </Field>

                    <Field data-invalid={Boolean(errs.status) || undefined}>
                      <FieldLabel htmlFor={`${id}-${prefix}-status`}>
                        {c('status')}
                      </FieldLabel>
                      <Input
                        id={`${id}-${prefix}-status`}
                        data-testid={`${prefix}-status`}
                        type='number'
                        min={200}
                        max={599}
                        step={1}
                        className='font-mono tabular-nums'
                        value={match.status ?? ''}
                        placeholder='200'
                        aria-invalid={Boolean(errs.status) || undefined}
                        onChange={(event) => {
                          const next = { ...match };
                          if (!event.target.value) delete next.status;
                          else next.status = Number(event.target.value);
                          onReplace({ ...rule, match: next });
                        }}
                      />
                      {errs.status ? (
                        <FieldError>{errorText(errs.status)}</FieldError>
                      ) : (
                        <FieldDescription>{c('statusHint')}</FieldDescription>
                      )}
                    </Field>
                  </div>
                </div>

                <div className='flex flex-col gap-3 rounded-lg border border-dashed bg-muted/30 p-3'>
                  <div className='flex flex-wrap items-center gap-2 text-xs'>
                    <span className='font-semibold'>
                      {c('requestScopeTitle')}
                    </span>
                    <span className='text-muted-foreground'>
                      {c('requestScopeHint')}
                    </span>
                  </div>
                  <RequestConditionFields
                    id={id}
                    prefix={prefix}
                    rule={rule}
                    errs={errs}
                    onReplace={onReplace}
                    errorText={errorText}
                  />
                </div>
              </div>
            ) : (
              <div className='rounded-lg border border-dashed bg-background p-3'>
                <RequestConditionFields
                  id={id}
                  prefix={prefix}
                  rule={rule}
                  errs={errs}
                  onReplace={onReplace}
                  errorText={errorText}
                />
              </div>
            )}
          </div>

          <div className='flex flex-col gap-3'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <div className='flex flex-wrap items-center gap-2'>
                <h4 className='text-sm font-semibold'>
                  {c('overrideTitle', { count: settingEntries.length })}
                </h4>
                {isResponse && (
                  <Button
                    type='button'
                    variant='ghost'
                    size='xs'
                    className='text-muted-foreground'
                    data-testid={`${prefix}-why-response-only`}
                    onClick={() =>
                      setShowWhyResponseOnly((current) => !current)
                    }
                  >
                    {c('whyResponseOnly')}
                  </Button>
                )}
              </div>

              {available.length > 0 ? (
                <Popover
                  open={pickerOpen}
                  onOpenChange={(open) => {
                    setPickerOpen(open);
                    if (!open) setPickerQuery('');
                  }}
                >
                  <PopoverTrigger asChild>
                    <Button
                      type='button'
                      variant='dashed'
                      size='sm'
                      data-testid={`${prefix}-add-field`}
                    >
                      <Plus data-icon='inline-start' aria-hidden='true' />
                      {c('addFieldCount', { count: available.length })}
                    </Button>
                  </PopoverTrigger>
                  <PopoverContent
                    align='end'
                    className='flex w-80 max-w-[calc(100vw-2rem)] flex-col gap-3 p-3'
                  >
                    <SearchInput
                      containerClassName='sm:w-full'
                      data-testid={`${prefix}-picker-search`}
                      aria-label={c('searchParameters')}
                      placeholder={c('searchParameters')}
                      value={pickerQuery}
                      onValueChange={setPickerQuery}
                    />
                    <div className='flex max-h-72 flex-col gap-3 overflow-y-auto pr-1'>
                      {pickerGroups.length > 0 ? (
                        pickerGroups.map(({ groupKey, items }) => (
                          <div key={groupKey} className='flex flex-col gap-1'>
                            <div className='border-b border-dashed pb-1 text-xs font-semibold text-muted-foreground'>
                              {c(`pickerGroups.${groupKey}`)}
                            </div>
                            {items.map((param) => (
                              <button
                                key={param.key}
                                type='button'
                                data-testid={`${prefix}-add-${param.key}`}
                                className='flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
                                onClick={() => {
                                  updateSetting(param.key, param.default);
                                  setPickerOpen(false);
                                  setPickerQuery('');
                                }}
                              >
                                <span className='min-w-0'>
                                  <span className='block font-medium'>
                                    {t(`fields.${param.key}.label`)}
                                  </span>
                                  <span className='block font-mono text-muted-foreground'>
                                    {param.key}
                                  </span>
                                </span>
                                <Plus
                                  className='size-3.5 shrink-0 text-muted-foreground'
                                  aria-hidden='true'
                                />
                              </button>
                            ))}
                          </div>
                        ))
                      ) : (
                        <div className='py-4 text-center text-xs text-muted-foreground'>
                          {c('noMatchingParameter')}
                        </div>
                      )}
                    </div>
                  </PopoverContent>
                </Popover>
              ) : (
                <span className='text-xs text-muted-foreground'>
                  {c('allFieldsAdded')}
                </span>
              )}
            </div>

            {isResponse && showWhyResponseOnly && (
              <Alert className='border-dashed bg-background'>
                <AlertDescription className='text-xs'>
                  {c('whyResponseOnlyDetail')}
                </AlertDescription>
              </Alert>
            )}

            {settingEntries.length > 0 ? (
              <div className='flex flex-col gap-2'>
                {fields
                  .filter((param) => param.key in settings)
                  .map((param) => {
                    const key = param.key;
                    const inputId = `${id}-${prefix}-${key}`;
                    const isBoolean = typeof param.default === 'boolean';
                    const choices =
                      param.choices ?? (isBoolean ? ['true', 'false'] : null);
                    const unitKey = PARAMETER_UNIT_KEYS[key];
                    const settingError = errs[`s_${key}`];

                    return (
                      <div
                        key={key}
                        className={cn(
                          'grid gap-3 rounded-lg border border-dashed bg-background p-3 md:grid-cols-[minmax(180px,220px)_minmax(180px,240px)_1fr_auto] md:items-center',
                          settingError &&
                            'border-destructive/60 bg-destructive/5',
                        )}
                      >
                        <div className='flex flex-col gap-0.5'>
                          <FieldLabel htmlFor={inputId}>
                            {t(`fields.${key}.label`)}
                          </FieldLabel>
                          <span className='font-mono text-xs text-muted-foreground'>
                            {key}
                          </span>
                        </div>

                        <div>
                          {choices ? (
                            <ToggleGroup
                              type='single'
                              size='sm'
                              variant='outline'
                              aria-label={t(`fields.${key}.label`)}
                              data-testid={`${prefix}-${key}`}
                              value={String(settings[key])}
                              onValueChange={(value) => {
                                if (!value) return;
                                updateSetting(
                                  key,
                                  isBoolean ? value === 'true' : value,
                                );
                              }}
                            >
                              {choices.map((choice) => (
                                <ToggleGroupItem
                                  key={choice}
                                  value={choice}
                                  className='px-2.5 text-xs'
                                  data-testid={`${prefix}-${key}-${choice}`}
                                >
                                  {renderChoiceLabel(key, choice)}
                                </ToggleGroupItem>
                              ))}
                            </ToggleGroup>
                          ) : (
                            <div className='flex items-stretch'>
                              <Input
                                id={inputId}
                                data-testid={`${prefix}-${key}`}
                                type='number'
                                min={param.min}
                                max={param.max}
                                step={1}
                                value={String(settings[key])}
                                aria-invalid={
                                  Boolean(settingError) || undefined
                                }
                                className={cn(
                                  'tabular-nums',
                                  unitKey && 'rounded-r-none',
                                )}
                                onChange={(event) =>
                                  updateSetting(
                                    key,
                                    event.target.value === ''
                                      ? ''
                                      : Number(event.target.value),
                                  )
                                }
                              />
                              {unitKey && (
                                <span className='inline-flex shrink-0 items-center rounded-r-md border border-l-0 bg-muted px-2.5 text-xs text-muted-foreground'>
                                  {units(unitKey)}
                                </span>
                              )}
                            </div>
                          )}
                        </div>

                        <div className='text-xs text-muted-foreground'>
                          {settingError ? (
                            <span className='font-medium text-destructive'>
                              {errorText(settingError, param)}
                            </span>
                          ) : (
                            <>
                              {t(`fields.${key}.help`)}{' '}
                              {param.min !== undefined &&
                                param.max !== undefined &&
                                t('range', {
                                  min: param.min,
                                  max: param.max,
                                })}
                            </>
                          )}
                        </div>

                        <div className='flex justify-end'>
                          <ListActionButton
                            icon={X}
                            tone='destructive'
                            label={c('remove')}
                            data-testid={`${prefix}-remove-${key}`}
                            onClick={() => updateSetting(key, undefined)}
                          />
                        </div>
                      </div>
                    );
                  })}
              </div>
            ) : (
              <div className='rounded-lg border border-dashed bg-background px-3 py-4 text-xs text-muted-foreground'>
                {c('emptyOverridesHint')}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

interface RequestConditionFieldsProps {
  id: string;
  prefix: string;
  rule: PerformanceRule;
  errs: RuleValidationErrors;
  onReplace: (next: PerformanceRule) => void;
  errorText: (code: RuleValidationErrors[string] | undefined) => string | null;
}

function RequestConditionFields({
  id,
  prefix,
  rule,
  errs,
  onReplace,
  errorText,
}: RequestConditionFieldsProps) {
  const c = useTranslations('performancePolicies.conditions');
  const { match } = rule;
  const pathMode: PathMode =
    match.path !== undefined
      ? 'path'
      : match.path_prefix !== undefined
        ? 'path_prefix'
        : 'none';
  const pathValue = pathMode === 'none' ? '' : (match[pathMode] ?? '');
  const methodKnown =
    !match.method ||
    HTTP_METHODS.includes(match.method as (typeof HTTP_METHODS)[number]);
  const methodSelectValue = !match.method
    ? 'any'
    : methodKnown
      ? match.method
      : 'custom';
  const pathInputId = `${id}-${prefix}-${pathMode === 'none' ? 'path' : pathMode}`;

  return (
    <div className='grid gap-4 lg:grid-cols-3'>
      <Field data-invalid={Boolean(errs.method) || undefined}>
        <FieldLabel htmlFor={`${id}-${prefix}-method`}>
          {c('method')}
        </FieldLabel>
        <Select
          value={methodSelectValue}
          onValueChange={(value) => {
            const next = { ...match };
            if (value === 'any') delete next.method;
            else if (value === 'custom') {
              next.method =
                match.method && !methodKnown ? match.method : 'PROPFIND';
            } else next.method = value;
            onReplace({ ...rule, match: next });
          }}
        >
          <SelectTrigger
            id={`${id}-${prefix}-method`}
            data-testid={`${prefix}-method`}
            className='w-full'
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value='any'>{c('anyMethod')}</SelectItem>
            {HTTP_METHODS.map((method) => (
              <SelectItem
                key={method}
                value={method}
                data-testid={`${prefix}-method-${method}`}
              >
                {method}
              </SelectItem>
            ))}
            <SelectItem value='custom'>{c('customMethod')}</SelectItem>
          </SelectContent>
        </Select>
        {methodSelectValue === 'custom' && (
          <Input
            data-testid={`${prefix}-method-custom`}
            className='font-mono'
            value={match.method ?? ''}
            maxLength={64}
            placeholder='PROPFIND'
            aria-invalid={Boolean(errs.method) || undefined}
            onChange={(event) => {
              const next = { ...match };
              if (!event.target.value) delete next.method;
              else next.method = event.target.value.toUpperCase();
              onReplace({ ...rule, match: next });
            }}
          />
        )}
        {errs.method && <FieldError>{errorText(errs.method)}</FieldError>}
      </Field>

      <Field
        className='lg:col-span-2'
        data-invalid={Boolean(errs.path || errs.path_prefix) || undefined}
      >
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <FieldLabel htmlFor={pathInputId}>{c('pathMatch')}</FieldLabel>
          <ToggleGroup
            type='single'
            size='sm'
            variant='outline'
            aria-label={c('pathMatch')}
            value={pathMode}
            onValueChange={(value) => {
              if (!value) return;
              const mode = value as PathMode;
              const prev = match.path ?? match.path_prefix ?? '';
              const next = { ...match };
              delete next.path;
              delete next.path_prefix;
              if (mode !== 'none') next[mode] = prev;
              onReplace({ ...rule, match: next });
            }}
          >
            <ToggleGroupItem
              value='none'
              className='px-2.5 text-xs'
              data-testid={`${prefix}-path-mode-none`}
            >
              {c('pathNone')}
            </ToggleGroupItem>
            <ToggleGroupItem
              value='path_prefix'
              className='px-2.5 text-xs'
              data-testid={`${prefix}-path-mode-path_prefix`}
            >
              {c('path_prefix')}
            </ToggleGroupItem>
            <ToggleGroupItem
              value='path'
              className='px-2.5 text-xs'
              data-testid={`${prefix}-path-mode-path`}
            >
              {c('path')}
            </ToggleGroupItem>
          </ToggleGroup>
        </div>
        <Input
          id={pathInputId}
          data-testid={`${prefix}-${pathMode === 'none' ? 'path' : pathMode}`}
          className='font-mono'
          disabled={pathMode === 'none'}
          value={pathValue}
          maxLength={1024}
          placeholder={
            pathMode === 'none'
              ? c('pathPlaceholderNone')
              : pathMode === 'path_prefix'
                ? '/v1/'
                : '/v1/chat/completions'
          }
          aria-invalid={Boolean(errs.path || errs.path_prefix) || undefined}
          onChange={(event) => {
            if (pathMode === 'none') return;
            onReplace({
              ...rule,
              match: { ...match, [pathMode]: event.target.value },
            });
          }}
        />
        {errs.path || errs.path_prefix ? (
          <FieldError>{errorText(errs.path ?? errs.path_prefix)}</FieldError>
        ) : (
          <FieldDescription>{c('pathHint')}</FieldDescription>
        )}
      </Field>

      <Field
        className='lg:col-span-3'
        data-invalid={Boolean(errs.header) || undefined}
      >
        <div className='grid gap-3 sm:grid-cols-[1fr_auto_1fr] sm:items-end'>
          <div className='flex flex-col gap-1.5'>
            <FieldLabel htmlFor={`${id}-${prefix}-header_name`}>
              {c('header_name')}
            </FieldLabel>
            <Input
              id={`${id}-${prefix}-header_name`}
              data-testid={`${prefix}-header_name`}
              className='font-mono'
              value={match.header_name ?? ''}
              maxLength={1024}
              placeholder='X-Stream'
              aria-invalid={Boolean(errs.header) || undefined}
              onChange={(event) => {
                const next = { ...match };
                if (!event.target.value) delete next.header_name;
                else next.header_name = event.target.value;
                onReplace({ ...rule, match: next });
              }}
            />
          </div>
          <span
            className='hidden pb-2 text-sm font-medium text-muted-foreground sm:inline'
            aria-hidden='true'
          >
            =
          </span>
          <div className='flex flex-col gap-1.5'>
            <FieldLabel htmlFor={`${id}-${prefix}-header_value`}>
              {c('header_value')}
            </FieldLabel>
            <Input
              id={`${id}-${prefix}-header_value`}
              data-testid={`${prefix}-header_value`}
              className='font-mono'
              value={match.header_value ?? ''}
              maxLength={1024}
              placeholder='1'
              aria-invalid={Boolean(errs.header) || undefined}
              onChange={(event) => {
                const next = { ...match };
                if (!event.target.value) delete next.header_value;
                else next.header_value = event.target.value;
                onReplace({ ...rule, match: next });
              }}
            />
          </div>
        </div>
        {errs.header && <FieldError>{errorText(errs.header)}</FieldError>}
      </Field>
    </div>
  );
}
