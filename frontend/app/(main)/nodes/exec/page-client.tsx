'use client';

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  Loader2,
  Play,
  RefreshCw,
  Square,
  Terminal,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorDisplay,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { usePublicConfig } from '@/hooks/use-public-config';
import type { ExecTask, ExecTaskResult } from '@/lib/services/openflare';
import { ExecService, NodeService } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import { NodeMultiSelector } from '../components/node-multi-selector';
import { getErrorMessage } from '../components/node-utils';
import { ExecHistoryList } from './components/exec-history-list';
import { ExecResultCard } from './components/exec-result-card';

const execStatusQueryKey = ['openflare', 'exec-status'];
const execTasksQueryKey = ['openflare', 'exec-tasks'];
const TIMEOUT_OPTIONS = [30, 60, 120, 300, 600];

export function NodeExecPageClient() {
  const t = useTranslations('nodeExec');
  const tc = useTranslations('common');
  const queryClient = useQueryClient();
  const { config: publicConfig, loading: publicConfigLoading } =
    usePublicConfig();
  const isDemoMode = publicConfig?.demo_mode === 'true';

  const [command, setCommand] = useState('');
  const [selectedNodes, setSelectedNodes] = useState<string[]>([]);
  const [timeoutSeconds, setTimeoutSeconds] = useState<number>(60);
  const [selectorOpen, setSelectorOpen] = useState(true);

  const [activeTaskId, setActiveTaskId] = useState<string | null>(null);
  const [activeCommand, setActiveCommand] = useState<string>('');
  const [results, setResults] = useState<ExecTaskResult[]>([]);
  const [polling, setPolling] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<ExecTask | null>(null);

  const pollIntervalRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const pollTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearPolling = useCallback(() => {
    if (pollIntervalRef.current) {
      clearInterval(pollIntervalRef.current);
      pollIntervalRef.current = null;
    }
    if (pollTimeoutRef.current) {
      clearTimeout(pollTimeoutRef.current);
      pollTimeoutRef.current = null;
    }
    setPolling(false);
  }, []);

  useEffect(() => clearPolling, [clearPolling]);

  const statusQuery = useQuery({
    queryKey: execStatusQueryKey,
    queryFn: () => ExecService.getStatus(),
    enabled: !publicConfigLoading && !isDemoMode,
  });

  const isWebShellEnabled =
    !publicConfigLoading &&
    !isDemoMode &&
    statusQuery.data?.enabled === true &&
    !statusQuery.data?.demo_mode;

  const nodesQuery = useQuery({
    queryKey: ['openflare', 'nodes', 'all'],
    queryFn: () => NodeService.listNodes(),
    enabled: isWebShellEnabled,
  });

  const historyQuery = useQuery({
    queryKey: execTasksQueryKey,
    queryFn: () => ExecService.listTasks(20),
    enabled: isWebShellEnabled,
  });

  const pollTask = useCallback(
    async (taskId: string) => {
      try {
        const task = await ExecService.getTask(taskId);
        setResults(task.results ?? []);
        const allFinished =
          (task.results ?? []).length > 0 &&
          (task.results ?? []).every(
            (item) => item.finished_at !== null || item.exit_code !== null,
          );
        if (allFinished) {
          clearPolling();
          toast.success(t('toast.allCompleted'));
          await queryClient.invalidateQueries({ queryKey: execTasksQueryKey });
        }
      } catch (err) {
        clearPolling();
        toast.error(getErrorMessage(err, t('toast.pollFailed')));
      }
    },
    [clearPolling, queryClient, t],
  );

  const startPolling = useCallback(
    (taskId: string, timeoutSec: number) => {
      clearPolling();
      setPolling(true);
      void pollTask(taskId);

      pollIntervalRef.current = setInterval(() => {
        void pollTask(taskId);
      }, 2000);

      pollTimeoutRef.current = setTimeout(
        () => {
          clearPolling();
          toast.warning(t('toast.pollTimeout'));
          void queryClient.invalidateQueries({ queryKey: execTasksQueryKey });
        },
        (timeoutSec + 15) * 1000,
      );
    },
    [clearPolling, pollTask, queryClient, t],
  );

  const runMutation = useMutation({
    mutationFn: () =>
      ExecService.runCommand({
        // Preserve raw shell whitespace and newlines.
        command,
        clients: selectedNodes,
        timeout_seconds: timeoutSeconds,
      }),
    onSuccess: async (resp) => {
      setActiveTaskId(resp.task_id);
      setActiveCommand(resp.command);
      setResults(resp.results ?? []);
      toast.success(t('toast.dispatched'));
      await queryClient.invalidateQueries({ queryKey: execTasksQueryKey });

      const hasPending = (resp.results ?? []).some(
        (item) => item.finished_at === null && item.exit_code === null,
      );
      if (hasPending) {
        startPolling(resp.task_id, timeoutSeconds);
      }
    },
    onError: (err) => toast.error(getErrorMessage(err, t('toast.failed'))),
  });

  const deleteMutation = useMutation({
    mutationFn: (taskId: string) => ExecService.deleteTask(taskId),
    onSuccess: async (_, taskId) => {
      toast.success(t('toast.deleted'));
      if (activeTaskId === taskId) {
        clearPolling();
        setActiveTaskId(null);
        setActiveCommand('');
        setResults([]);
      }
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: execTasksQueryKey });
    },
    onError: (err) => toast.error(getErrorMessage(err, t('toast.failed'))),
  });

  const handleExecute = () => {
    if (!command.trim()) {
      toast.error(t('errors.emptyCommand'));
      return;
    }
    if (selectedNodes.length === 0) {
      toast.error(t('errors.noNodes'));
      return;
    }
    clearPolling();
    runMutation.mutate();
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (
      (event.ctrlKey || event.metaKey) &&
      event.key === 'Enter' &&
      !event.nativeEvent.isComposing
    ) {
      event.preventDefault();
      if (!runMutation.isPending) {
        handleExecute();
      }
    }
  };

  const handleSelectHistory = (task: ExecTask) => {
    clearPolling();
    setActiveTaskId(task.task_id);
    setActiveCommand(task.command);
    setResults(task.results ?? []);
    const hasPending = (task.results ?? []).some(
      (item) => item.finished_at === null && item.exit_code === null,
    );
    if (hasPending) {
      startPolling(task.task_id, 60);
    }
  };

  if (publicConfigLoading || (!isDemoMode && statusQuery.isLoading)) {
    return (
      <PageContainer>
        <PageHeader icon={Terminal} title={t('title')} />
        <LoadingStateWithBorder icon={Terminal} description={t('loading')} />
      </PageContainer>
    );
  }

  if (!isDemoMode && statusQuery.isError && !statusQuery.data) {
    return (
      <PageContainer>
        <PageHeader icon={Terminal} title={t('title')} />
        <ErrorDisplay
          error={statusQuery.error}
          onRetry={() => void statusQuery.refetch()}
        />
      </PageContainer>
    );
  }

  if (!isWebShellEnabled) {
    const showDemoModeNote = isDemoMode || statusQuery.data?.demo_mode === true;
    return (
      <PageContainer>
        <PageHeader icon={Terminal} title={t('title')} />
        <EmptyStateWithBorder
          icon={Terminal}
          title={t('disabled.title')}
          description={t('disabled.description')}
          action={
            <div className='flex w-full max-w-lg flex-col items-center gap-3'>
              <div className='flex w-full flex-col gap-2 rounded-lg border border-dashed bg-background px-4 py-3 text-left'>
                <p className='text-xs font-medium text-foreground'>
                  {t('disabled.howToEnableTitle')}
                </p>
                <ul
                  role='list'
                  className='flex flex-col gap-1.5 text-xs text-muted-foreground'
                >
                  <li className='flex flex-wrap items-baseline gap-1.5'>
                    <span>{t('disabled.yamlLabel')}</span>
                    <code className='rounded bg-muted px-1.5 py-0.5 font-mono text-foreground'>
                      enable_webshell: true
                    </code>
                  </li>
                  <li className='flex flex-wrap items-baseline gap-1.5'>
                    <span>{t('disabled.envLabel')}</span>
                    <code className='rounded bg-muted px-1.5 py-0.5 font-mono text-foreground'>
                      ENABLE_WEBSHELL=true
                    </code>
                  </li>
                </ul>
                <p className='text-xs text-muted-foreground'>
                  {t('disabled.restartNote')}
                </p>
                {showDemoModeNote ? (
                  <p className='border-t border-dashed pt-2 text-xs text-warning'>
                    {t('disabled.demoModeNote')}
                  </p>
                ) : null}
              </div>
              {!isDemoMode ? (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={statusQuery.isFetching}
                  onClick={() => void statusQuery.refetch()}
                >
                  <RefreshCw
                    className={cn(
                      'size-3.5',
                      statusQuery.isFetching && 'animate-spin',
                    )}
                  />
                  {t('disabled.recheck')}
                </Button>
              ) : null}
            </div>
          }
        />
      </PageContainer>
    );
  }

  const nodes = nodesQuery.data ?? [];
  const history = historyQuery.data ?? [];
  const completedCount = results.filter(
    (item) => item.finished_at !== null || item.exit_code !== null,
  ).length;

  return (
    <PageContainer>
      <PageHeader
        icon={Terminal}
        title={t('title')}
        description={t('description')}
        actions={
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => {
              void nodesQuery.refetch();
              void historyQuery.refetch();
            }}
          >
            <RefreshCw className='size-3.5' />
            {t('refresh')}
          </Button>
        }
      />

      <Card>
        <CardHeader className='pb-3'>
          <CardTitle className='text-base font-semibold'>
            {t('composer.title')}
          </CardTitle>
          <CardDescription>{t('composer.description')}</CardDescription>
        </CardHeader>
        <CardContent className='space-y-4'>
          <div className='space-y-2'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <Label htmlFor='remote-exec-command'>
                {t('composer.commandLabel')}
              </Label>
              <span className='text-xs text-muted-foreground'>
                {t('composer.shortcutHint')}
              </span>
            </div>
            <Textarea
              id='remote-exec-command'
              value={command}
              onChange={(e) => setCommand(e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder={t('composer.commandPlaceholder')}
              rows={4}
              className='font-mono text-xs leading-6'
            />
          </div>

          <Collapsible open={selectorOpen} onOpenChange={setSelectorOpen}>
            <div className='rounded-lg border border-dashed p-3'>
              <CollapsibleTrigger asChild>
                <button
                  type='button'
                  className='flex w-full items-center justify-between text-sm font-medium text-foreground'
                >
                  <span>
                    {t('composer.selectNodes', { count: selectedNodes.length })}
                  </span>
                  <ChevronDown
                    className={cn(
                      'size-4 text-muted-foreground transition-transform',
                      selectorOpen && 'rotate-180',
                    )}
                  />
                </button>
              </CollapsibleTrigger>
              <CollapsibleContent className='pt-3'>
                <NodeMultiSelector
                  nodes={nodes}
                  value={selectedNodes}
                  onChange={setSelectedNodes}
                />
              </CollapsibleContent>
            </div>
          </Collapsible>

          <div className='flex flex-wrap items-center justify-between gap-3'>
            <div className='flex items-center gap-2'>
              <Label htmlFor='remote-exec-timeout' className='text-xs'>
                {t('composer.timeout')}
              </Label>
              <Select
                value={String(timeoutSeconds)}
                onValueChange={(value) => setTimeoutSeconds(Number(value))}
              >
                <SelectTrigger
                  id='remote-exec-timeout'
                  className='h-8 w-28 text-xs'
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {TIMEOUT_OPTIONS.map((sec) => (
                    <SelectItem key={sec} value={String(sec)}>
                      {sec}s
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <Button
              type='button'
              disabled={runMutation.isPending}
              onClick={handleExecute}
            >
              {runMutation.isPending ? (
                <Loader2 className='size-4 animate-spin' />
              ) : (
                <Play className='size-4' />
              )}
              {runMutation.isPending
                ? t('composer.executing')
                : t('composer.execute')}
            </Button>
          </div>
        </CardContent>
      </Card>

      {activeTaskId ? (
        <section className='space-y-4'>
          <div className='flex flex-wrap items-center justify-between gap-3'>
            <div className='min-w-0 space-y-1'>
              <div className='flex flex-wrap items-center gap-2'>
                <h2 className='text-base font-semibold tracking-tight'>
                  {t('result.sectionTitle')}
                </h2>
                <Badge variant='secondary' className='font-mono text-xs'>
                  {completedCount} / {results.length}
                </Badge>
                {polling ? (
                  <Badge variant='outline' className='gap-1 text-xs'>
                    <Loader2 className='size-3 animate-spin' />
                    {t('result.polling')}
                  </Badge>
                ) : null}
              </div>
              <p className='truncate font-mono text-xs text-muted-foreground'>
                {activeCommand}
              </p>
            </div>

            {polling ? (
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={clearPolling}
              >
                <Square className='size-3' />
                {t('result.stopPolling')}
              </Button>
            ) : null}
          </div>

          <div className='grid grid-cols-1 gap-4 lg:grid-cols-2'>
            {results.map((item) => (
              <ExecResultCard
                key={`${item.task_id}-${item.client}`}
                result={item}
              />
            ))}
          </div>
        </section>
      ) : null}

      <ExecHistoryList
        tasks={history}
        selectedTaskId={activeTaskId}
        onSelect={handleSelectHistory}
        onDelete={setDeleteTarget}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => (!open ? setDeleteTarget(null) : undefined)}
        title={t('deleteDialog.title')}
        description={t('deleteDialog.description')}
        confirmLabel={t('deleteDialog.confirm')}
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) {
            deleteMutation.mutate(deleteTarget.task_id);
          }
        }}
      />
    </PageContainer>
  );
}
