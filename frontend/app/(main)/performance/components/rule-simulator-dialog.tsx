'use client';

import { FlaskConical } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { DataTableFrame } from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Field, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type {
  PerformanceParameter,
  PerformanceRule,
  PerformanceSettings,
  PerformanceValue,
} from '@/lib/services/openflare';
import {
  type EffectiveSource,
  HTTP_METHODS,
  PARAMETER_UNIT_KEYS,
  type SimulatorInput,
  simulateEffectiveSettings,
} from './rule-helpers';

interface RuleSimulatorDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  idPrefix: string;
  baseSettings: PerformanceSettings;
  rules: PerformanceRule[];
  parameters: PerformanceParameter[];
  input: SimulatorInput;
  onInputChange: (next: SimulatorInput) => void;
}

export function RuleSimulatorDialog({
  open,
  onOpenChange,
  idPrefix,
  baseSettings,
  rules,
  parameters,
  input,
  onInputChange,
}: RuleSimulatorDialogProps) {
  const t = useTranslations('performancePolicies');
  const c = useTranslations('performancePolicies.conditions');
  const sim = useTranslations('performancePolicies.conditions.simulator');
  const units = useTranslations('performancePolicies.conditions.units');

  const result = simulateEffectiveSettings(baseSettings, rules, input);

  function formatValue(key: string, value: PerformanceValue) {
    if (typeof value === 'boolean' || typeof value === 'string') {
      const param = parameters.find((item) => item.key === key);
      if (param?.choices || typeof value === 'boolean') {
        return t(`choices.${String(value)}`);
      }
      return value;
    }
    const unitKey = PARAMETER_UNIT_KEYS[key];
    return unitKey ? `${value} ${units(unitKey)}` : String(value);
  }

  function renderSourceBadge(source: EffectiveSource) {
    if (source.kind === 'site') {
      return <Badge variant='neutral'>{sim('sourceSite')}</Badge>;
    }
    if (source.kind === 'request') {
      return (
        <Badge variant='secondary' className='tabular-nums'>
          {sim('sourceRequest', { rank: source.phaseRank ?? 1 })}
        </Badge>
      );
    }
    return (
      <Badge variant='default' className='tabular-nums'>
        {sim('sourceResponse', { rank: source.phaseRank ?? 1 })}
      </Badge>
    );
  }

  function sourceText(source: EffectiveSource) {
    if (source.kind === 'site') return sim('sourceSite');
    if (source.kind === 'request') {
      return sim('sourceRequest', { rank: source.phaseRank ?? 1 });
    }
    return sim('sourceResponse', { rank: source.phaseRank ?? 1 });
  }

  const update = (patch: Partial<SimulatorInput>) =>
    onInputChange({ ...input, ...patch });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className='sm:max-w-3xl' data-testid='simulator-dialog'>
        <DialogHeader>
          <DialogTitle className='flex items-center gap-2'>
            <FlaskConical className='size-4 text-primary' aria-hidden='true' />
            {sim('title')}
          </DialogTitle>
          <DialogDescription>{sim('description')}</DialogDescription>
        </DialogHeader>

        <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
          <Field>
            <FieldLabel htmlFor={`${idPrefix}-sim-method`}>
              {c('method')}
            </FieldLabel>
            <Select
              value={input.method}
              onValueChange={(value) => update({ method: value })}
            >
              <SelectTrigger
                id={`${idPrefix}-sim-method`}
                data-testid='sim-method'
                className='w-full'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {HTTP_METHODS.map((method) => (
                  <SelectItem key={method} value={method}>
                    {method}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>

          <Field className='sm:col-span-2'>
            <FieldLabel htmlFor={`${idPrefix}-sim-path`}>
              {sim('path')}
            </FieldLabel>
            <Input
              id={`${idPrefix}-sim-path`}
              data-testid='sim-path'
              className='font-mono'
              value={input.path}
              placeholder='/v1/chat/completions'
              onChange={(event) => update({ path: event.target.value })}
            />
          </Field>

          <Field>
            <FieldLabel htmlFor={`${idPrefix}-sim-status`}>
              {c('status')}
            </FieldLabel>
            <Input
              id={`${idPrefix}-sim-status`}
              data-testid='sim-status'
              type='number'
              min={200}
              max={599}
              className='font-mono tabular-nums'
              value={input.status}
              placeholder='200'
              onChange={(event) => update({ status: event.target.value })}
            />
          </Field>

          <Field>
            <FieldLabel htmlFor={`${idPrefix}-sim-header-name`}>
              {c('header_name')}
            </FieldLabel>
            <Input
              id={`${idPrefix}-sim-header-name`}
              data-testid='sim-header-name'
              className='font-mono'
              value={input.header_name}
              placeholder='X-Stream'
              onChange={(event) => update({ header_name: event.target.value })}
            />
          </Field>

          <Field>
            <FieldLabel htmlFor={`${idPrefix}-sim-header-value`}>
              {c('header_value')}
            </FieldLabel>
            <Input
              id={`${idPrefix}-sim-header-value`}
              data-testid='sim-header-value'
              className='font-mono'
              value={input.header_value}
              placeholder='1'
              onChange={(event) => update({ header_value: event.target.value })}
            />
          </Field>

          <Field className='sm:col-span-2'>
            <FieldLabel htmlFor={`${idPrefix}-sim-content-type`}>
              {c('content_type')}
            </FieldLabel>
            <Input
              id={`${idPrefix}-sim-content-type`}
              data-testid='sim-content-type'
              className='font-mono'
              value={input.content_type}
              placeholder='text/event-stream'
              onChange={(event) => update({ content_type: event.target.value })}
            />
          </Field>
        </div>

        <div className='flex flex-wrap items-center gap-2 border-t border-dashed pt-3 text-xs'>
          <span className='font-medium text-muted-foreground'>
            {sim('matched')}
          </span>
          {result.matchedRequests.map((rank) => (
            <Badge
              key={`req-${rank}`}
              variant='secondary'
              className='tabular-nums'
            >
              {sim('sourceRequest', { rank })}
            </Badge>
          ))}
          {result.matchedResponses.map((rank) => (
            <Badge
              key={`res-${rank}`}
              variant='default'
              className='tabular-nums'
            >
              {sim('sourceResponse', { rank })}
            </Badge>
          ))}
          {!result.matchedRequests.length &&
            !result.matchedResponses.length && (
              <span className='text-muted-foreground'>
                {sim('noRuleMatch')}
              </span>
            )}
        </div>

        {result.entries.length > 0 ? (
          <DataTableFrame>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{sim('colParameter')}</TableHead>
                  <TableHead>{sim('colEffective')}</TableHead>
                  <TableHead>{sim('colSource')}</TableHead>
                  <TableHead>{sim('colOverridden')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {result.entries.map((entry) => (
                  <TableRow key={entry.key}>
                    <TableCell>
                      <div className='font-medium'>
                        {t(`fields.${entry.key}.label`)}
                      </div>
                      <div className='font-mono text-xs text-muted-foreground'>
                        {entry.key}
                      </div>
                    </TableCell>
                    <TableCell className='font-medium tabular-nums'>
                      {formatValue(entry.key, entry.effective.value)}
                    </TableCell>
                    <TableCell>{renderSourceBadge(entry.effective)}</TableCell>
                    <TableCell className='max-w-xs whitespace-normal text-xs text-muted-foreground'>
                      {entry.overridden.length > 0 ? (
                        <div className='flex flex-col gap-1'>
                          {entry.overridden.map((item, idx) => (
                            <span
                              key={`${entry.key}-${idx}`}
                              className='line-through'
                            >
                              {sourceText(item)} (
                              {formatValue(entry.key, item.value)})
                              {item.ignoredSamePhase
                                ? ` · ${sim('samePhaseIgnored')}`
                                : ''}
                            </span>
                          ))}
                        </div>
                      ) : (
                        '—'
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </DataTableFrame>
        ) : (
          <div className='rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground'>
            {sim('allInherited')}
          </div>
        )}

        <DialogFooter>
          <Button
            type='button'
            variant='outline'
            data-testid='sim-close'
            onClick={() => onOpenChange(false)}
          >
            {sim('close')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
