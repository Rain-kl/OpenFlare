'use client';

import {
  AlertTriangle,
  ArrowRight,
  ChevronDown,
  FlaskConical,
  Plus,
  Sparkles,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Progress } from '@/components/ui/progress';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import type {
  PerformanceRule,
  PerformanceSettings,
  SitePerformancePolicies,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import {
  buildPresetRules,
  type IndexedRule,
  MAX_RULES,
  moveRuleWithinPhase,
  type SimulatorInput,
  splitRulesByPhase,
} from './rule-helpers';
import { RuleRow } from './rule-row';
import { RuleSimulatorDialog } from './rule-simulator-dialog';

export {
  getFirstRuleErrorTarget,
  invalidRule,
  validateRuleDetails,
} from './rule-helpers';

type Props = {
  id: string;
  schema: SitePerformancePolicies;
  baseSettings: PerformanceSettings;
  rules: PerformanceRule[];
  error?: number;
  onChange: (next: PerformanceRule[]) => void;
};

export function ConditionalRules({
  id,
  schema,
  baseSettings,
  rules,
  error,
  onChange,
}: Props) {
  const c = useTranslations('performancePolicies.conditions');

  const [openIndex, setOpenIndex] = useState<number>();
  const [simulatorOpen, setSimulatorOpen] = useState(false);
  const [simInput, setSimInput] = useState<SimulatorInput>({
    method: 'POST',
    path: '/v1/chat/completions',
    header_name: '',
    header_value: '',
    content_type: 'text/event-stream',
    status: '200',
  });

  const rulesRef = useRef(rules);
  useEffect(() => {
    rulesRef.current = rules;
  }, [rules]);

  const { request: requestRules, response: responseRules } =
    splitRulesByPhase(rules);
  const baseCount = Object.values(baseSettings).filter(
    (value) => value !== undefined && value !== '',
  ).length;
  const quotaFull = rules.length >= MAX_RULES;
  const quotaPercent = Math.min(100, (rules.length / MAX_RULES) * 100);
  const allRuleParameters = schema.rule_parameters ?? schema.parameters;

  function appendRules(nextItems: PerformanceRule[]) {
    if (rules.length + nextItems.length > MAX_RULES) return;
    const startIndex = rules.length;
    onChange([...rules, ...nextItems]);
    setOpenIndex(startIndex);
  }

  function applyPreset(kind: 'stream' | 'llm') {
    const additions = buildPresetRules(kind);
    if (rules.length + additions.length > MAX_RULES) {
      toast.error(c('presetOverflow', { max: MAX_RULES }));
      return;
    }
    appendRules(additions);
    toast.success(
      c(kind === 'llm' ? 'presetAppliedLlm' : 'presetAppliedStream'),
    );
  }

  function moveRule(index: number, offset: -1 | 1) {
    const moved = moveRuleWithinPhase(rules, index, offset);
    if (!moved) return;
    onChange(moved.next);
    if (openIndex === index) setOpenIndex(moved.movedTo);
    else if (openIndex === moved.movedTo) setOpenIndex(index);
  }

  function duplicateRule(index: number) {
    if (quotaFull) return;
    const source = rules[index];
    if (!source) return;
    const next = rules.slice();
    next.splice(index + 1, 0, {
      phase: source.phase,
      match: { ...source.match },
      settings: { ...source.settings },
    });
    onChange(next);
    setOpenIndex(index + 1);
  }

  function removeRule(index: number) {
    const removed = rules[index];
    if (!removed) return;
    const wasExpanded = openIndex === index;
    onChange(rules.filter((_, i) => i !== index));
    if (wasExpanded) setOpenIndex(undefined);
    else if (openIndex !== undefined && openIndex > index) {
      setOpenIndex(openIndex - 1);
    }

    toast.success(c('removedDraft'), {
      duration: 8000,
      action: {
        label: c('undo'),
        onClick: () => {
          const current = rulesRef.current;
          if (current.length >= MAX_RULES) return;
          const restoreIndex = Math.min(index, current.length);
          const restored = current.slice();
          restored.splice(restoreIndex, 0, removed);
          onChange(restored);
          if (wasExpanded) setOpenIndex(restoreIndex);
        },
      },
    });
  }

  function scrollToId(targetId: string) {
    document
      .getElementById(targetId)
      ?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
  }

  function renderLane(phase: 'request' | 'response', items: IndexedRule[]) {
    const isResponse = phase === 'response';
    const addButton = (
      <Button
        type='button'
        size='sm'
        variant='outline'
        data-testid={`add-${phase}`}
        disabled={quotaFull}
        onClick={() => appendRules([{ phase, match: {}, settings: {} }])}
      >
        <Plus data-icon='inline-start' aria-hidden='true' />
        {c(`add_${phase}`)}
      </Button>
    );

    return (
      <div
        id={`${id}-lane-${phase}`}
        className={cn(
          'overflow-hidden rounded-lg border border-dashed',
          isResponse ? 'border-primary/35' : 'border-border',
        )}
      >
        <div
          className={cn(
            'flex flex-wrap items-center justify-between gap-3 border-b border-dashed px-4 py-3',
            isResponse
              ? 'border-primary/30 bg-primary/5'
              : 'border-border bg-muted/40',
          )}
        >
          <div className='flex min-w-0 flex-col gap-1'>
            <div className='flex flex-wrap items-center gap-2'>
              <Badge variant={isResponse ? 'default' : 'secondary'}>
                {c(isResponse ? 'laneResponseTitle' : 'laneRequestTitle')}
              </Badge>
              <span className='text-xs text-muted-foreground tabular-nums'>
                {c('laneCount', { count: items.length })}
              </span>
            </div>
            <p className='text-xs text-muted-foreground'>
              {c(isResponse ? 'laneResponseDesc' : 'laneRequestDesc')}
            </p>
          </div>
          {quotaFull ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <span className='inline-flex'>{addButton}</span>
              </TooltipTrigger>
              <TooltipContent className='text-xs'>
                {c('limitReached', { max: MAX_RULES })}
              </TooltipContent>
            </Tooltip>
          ) : (
            addButton
          )}
        </div>

        <div className='flex flex-col'>
          {items.length > 0 ? (
            items.map((item) => (
              <RuleRow
                key={`rule-${item.index}`}
                id={id}
                item={item}
                phaseLength={items.length}
                schema={schema}
                expanded={error === item.index || openIndex === item.index}
                showSubmitErrors={error === item.index}
                quotaFull={quotaFull}
                onToggleExpand={() =>
                  setOpenIndex(
                    error === item.index || openIndex === item.index
                      ? undefined
                      : item.index,
                  )
                }
                onReplace={(next) => {
                  onChange(
                    rules.map((current, i) =>
                      i === item.index ? next : current,
                    ),
                  );
                  setOpenIndex(item.index);
                }}
                onMove={(offset) => moveRule(item.index, offset)}
                onDuplicate={() => duplicateRule(item.index)}
                onDelete={() => removeRule(item.index)}
              />
            ))
          ) : (
            <div className='px-4 py-5 text-xs text-muted-foreground'>
              {c(isResponse ? 'laneResponseEmpty' : 'laneRequestEmpty')}
            </div>
          )}
        </div>
      </div>
    );
  }

  return (
    <Card id={`${id}-rules-card`}>
      <CardHeader className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex flex-wrap items-center gap-3'>
          <CardTitle className='text-base'>{c('title')}</CardTitle>
          <div className='flex items-center gap-2 text-xs text-muted-foreground'>
            <span className='tabular-nums'>
              {c('quota', { count: rules.length, max: MAX_RULES })}
            </span>
            <Progress value={quotaPercent} className='h-1.5 w-16' />
          </div>
        </div>

        <div className='flex flex-wrap items-center gap-2'>
          <Button
            type='button'
            size='sm'
            variant='outline'
            data-testid='open-simulator'
            onClick={() => setSimulatorOpen(true)}
          >
            <FlaskConical data-icon='inline-start' aria-hidden='true' />
            {c('simulator.open')}
          </Button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type='button'
                size='sm'
                variant='dashed'
                data-testid='preset-menu'
                disabled={quotaFull}
              >
                <Sparkles data-icon='inline-start' aria-hidden='true' />
                {c('insertPreset')}
                <ChevronDown data-icon='inline-end' aria-hidden='true' />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align='end' className='w-72'>
              <DropdownMenuItem
                data-testid='preset-menu-stream'
                disabled={rules.length + 1 > MAX_RULES}
                className='flex flex-col items-start gap-0.5 py-2'
                onClick={() => applyPreset('stream')}
              >
                <span className='text-xs font-medium'>{c('stream')}</span>
                <span className='text-xs text-muted-foreground'>
                  {c('streamShortDesc')}
                </span>
              </DropdownMenuItem>
              <DropdownMenuItem
                data-testid='preset-menu-llm'
                disabled={rules.length + 2 > MAX_RULES}
                className='flex flex-col items-start gap-0.5 py-2'
                onClick={() => applyPreset('llm')}
              >
                <span className='text-xs font-medium'>{c('llm')}</span>
                <span className='text-xs text-muted-foreground'>
                  {c('llmShortDesc')}
                </span>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </CardHeader>

      <CardContent className='flex flex-col gap-4'>
        {rules.length > 0 && (
          <Alert className='border-dashed border-warning/40 bg-warning/10 text-warning'>
            <AlertTriangle aria-hidden='true' />
            <AlertDescription className='text-xs text-warning'>
              {c('v2Notice')}
            </AlertDescription>
          </Alert>
        )}

        <div className='flex items-stretch gap-2 overflow-x-auto pb-1'>
          <button
            type='button'
            className='flex min-w-36 flex-1 flex-col gap-0.5 rounded-lg border border-dashed bg-muted/30 px-3 py-2 text-left transition-colors hover:bg-accent/50'
            onClick={() => scrollToId(`${id}-base-section`)}
          >
            <span className='text-xs font-semibold'>{c('pipelineNode')}</span>
            <span className='text-xs text-muted-foreground'>
              {c('pipelineNodeDesc')}
            </span>
          </button>
          <ArrowRight
            className='size-4 shrink-0 self-center text-muted-foreground'
            aria-hidden='true'
          />
          <button
            type='button'
            className='flex min-w-36 flex-1 flex-col gap-0.5 rounded-lg border border-dashed bg-muted/30 px-3 py-2 text-left transition-colors hover:bg-accent/50'
            onClick={() => scrollToId(`${id}-base-section`)}
          >
            <span className='flex items-center justify-between gap-2 text-xs font-semibold'>
              <span>{c('pipelineSiteBase')}</span>
              <span className='tabular-nums text-muted-foreground'>
                {baseCount}
              </span>
            </span>
            <span className='text-xs text-muted-foreground'>
              {c('pipelineSiteBaseDesc')}
            </span>
          </button>
          <ArrowRight
            className='size-4 shrink-0 self-center text-muted-foreground'
            aria-hidden='true'
          />
          <button
            type='button'
            className='flex min-w-36 flex-1 flex-col gap-0.5 rounded-lg border border-dashed border-border bg-muted/50 px-3 py-2 text-left transition-colors hover:bg-accent/60'
            onClick={() => scrollToId(`${id}-lane-request`)}
          >
            <span className='flex items-center justify-between gap-2 text-xs font-semibold'>
              <span>{c('pipelineRequest')}</span>
              <span className='tabular-nums text-muted-foreground'>
                {requestRules.length}
              </span>
            </span>
            <span className='text-xs text-muted-foreground'>
              {c('pipelineRequestDesc')}
            </span>
          </button>
          <ArrowRight
            className='size-4 shrink-0 self-center text-muted-foreground'
            aria-hidden='true'
          />
          <button
            type='button'
            className='flex min-w-36 flex-1 flex-col gap-0.5 rounded-lg border border-dashed border-primary/40 bg-primary/5 px-3 py-2 text-left transition-colors hover:bg-primary/10'
            onClick={() => scrollToId(`${id}-lane-response`)}
          >
            <span className='flex items-center justify-between gap-2 text-xs font-semibold text-primary'>
              <span>{c('pipelineResponse')}</span>
              <span className='tabular-nums'>{responseRules.length}</span>
            </span>
            <span className='text-xs text-muted-foreground'>
              {c('pipelineResponseDesc')}
            </span>
          </button>
        </div>

        {!rules.length && (
          <div className='grid gap-3 md:grid-cols-2'>
            <button
              type='button'
              data-testid='preset-llm'
              className='flex flex-col gap-1.5 rounded-lg border border-dashed bg-muted/20 p-4 text-left transition-colors hover:border-primary/40 hover:bg-primary/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
              onClick={() => applyPreset('llm')}
            >
              <span className='flex w-full items-center justify-between gap-2'>
                <span className='text-sm font-semibold'>{c('llm')}</span>
                <Badge variant='outline' className='border-dashed'>
                  {c('llmBadge')}
                </Badge>
              </span>
              <span className='text-xs text-muted-foreground'>
                {c('llmShortDesc')}
              </span>
            </button>
            <button
              type='button'
              data-testid='preset-stream'
              className='flex flex-col gap-1.5 rounded-lg border border-dashed bg-muted/20 p-4 text-left transition-colors hover:border-primary/40 hover:bg-primary/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
              onClick={() => applyPreset('stream')}
            >
              <span className='flex w-full items-center justify-between gap-2'>
                <span className='text-sm font-semibold'>{c('stream')}</span>
                <Badge variant='outline' className='border-dashed'>
                  {c('streamBadge')}
                </Badge>
              </span>
              <span className='text-xs text-muted-foreground'>
                {c('streamShortDesc')}
              </span>
            </button>
          </div>
        )}

        {renderLane('request', requestRules)}
        {renderLane('response', responseRules)}
      </CardContent>

      <RuleSimulatorDialog
        open={simulatorOpen}
        onOpenChange={setSimulatorOpen}
        idPrefix={id}
        baseSettings={baseSettings}
        rules={rules}
        parameters={allRuleParameters}
        input={simInput}
        onInputChange={setSimInput}
      />
    </Card>
  );
}
