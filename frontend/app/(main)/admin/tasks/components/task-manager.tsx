'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import { Switch } from '@/components/ui/switch';
import { Spinner } from '@/components/ui/spinner';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Calendar as CalendarIcon, Info, Layers, Play } from 'lucide-react';

import type { DispatchTaskRequest, TaskMeta } from '@/lib/services/admin';
import services from '@/lib/services';
import { buildTaskPayload } from '@/lib/task-param-utils';
import {
  EmptyStateWithBorder,
  ErrorInline,
  KeyValueGrid,
  LoadingStateWithBorder,
  StatusBadge,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { cn } from '@/lib/utils';

import { format } from 'date-fns';
import { Calendar } from '@/components/ui/calendar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';

const LOG_DATABASE_LABEL_KEYS: Record<string, string> = {
  postgres: 'dbPostgresPrimary',
  sqlite: 'dbSqlitePrimary',
  clickhouse: 'dbClickhouse',
};

function DatePickerWithTime({
  date,
  setDate,
}: {
  date: Date | undefined;
  setDate: (date: Date | undefined) => void;
}) {
  const t = useTranslations('admin.tasks');
  const timeString = date ? format(date, 'HH:mm:ss') : '';

  const handleDateSelect = (newDate: Date | undefined) => {
    if (!newDate) {
      setDate(undefined);
      return;
    }

    const updated = new Date(newDate);

    if (date) {
      updated.setHours(date.getHours());
      updated.setMinutes(date.getMinutes());
      updated.setSeconds(date.getSeconds());
    } else {
      updated.setHours(0, 0, 0, 0);
    }

    setDate(updated);
  };

  const handleTimeChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const newTime = e.target.value;
    if (!newTime) return;

    if (date) {
      const [hours, minutes, seconds] = newTime.split(':').map(Number);
      const updated = new Date(date);
      updated.setHours(hours || 0);
      updated.setMinutes(minutes || 0);
      updated.setSeconds(seconds || 0);
      setDate(updated);
    } else {
      const today = new Date();
      const [hours, minutes, seconds] = newTime.split(':').map(Number);
      today.setHours(hours || 0);
      today.setMinutes(minutes || 0);
      today.setSeconds(seconds || 0);
      setDate(today);
    }
  };

  return (
    <div className='flex items-center gap-2'>
      <div className='flex-1'>
        <Popover>
          <PopoverTrigger asChild>
            <Button
              variant={'outline'}
              className={cn(
                'w-full justify-start text-left font-normal text-xs h-8',
                !date && 'text-muted-foreground',
              )}
            >
              <CalendarIcon className='mr-1 size-3' />
              {date ? (
                format(date, 'yyyy-MM-dd')
              ) : (
                <span>{t('selectDate')}</span>
              )}
            </Button>
          </PopoverTrigger>
          <PopoverContent className='w-auto p-0' align='start'>
            <Calendar
              mode='single'
              selected={date}
              onSelect={handleDateSelect}
            />
          </PopoverContent>
        </Popover>
      </div>
      <div className='w-[120px]'>
        <Input
          type='time'
          step='1'
          value={timeString}
          onChange={handleTimeChange}
          className='text-xs font-mono'
        />
      </div>
    </div>
  );
}

export function TaskManager() {
  const t = useTranslations('admin.tasks');
  const common = useTranslations('common');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [taskTypes, setTaskTypes] = useState<TaskMeta[]>([]);

  const [dispatching, setDispatching] = useState(false);
  const [selectedTaskType, setSelectedTaskType] = useState<string | null>(null);
  const [dialogOpen, setDialogOpen] = useState(false);
  const dispatchTrigger = useRef<HTMLButtonElement>(null);

  const [startTime, setStartTime] = useState<Date | undefined>(undefined);
  const [endTime, setEndTime] = useState<Date | undefined>(undefined);
  const [userId, setUserId] = useState('');
  const [paramValues, setParamValues] = useState<Record<string, string>>({});

  const fetchTaskTypes = useCallback(async () => {
    try {
      setLoading(true);
      setError(null);
      const data = await services.adminTask.getTaskTypes();
      setTaskTypes(data);
    } catch (err) {
      setError(
        err instanceof Error ? err : new Error(t('loadTaskTypesFailed')),
      );
    } finally {
      setLoading(false);
    }
  }, [t]);

  const selectedTask = taskTypes.find((task) => task.type === selectedTaskType);
  const isLogDbSwitch = selectedTaskType === 'of_log_db_switch';
  const logDbQuery = useQuery({
    queryKey: ['admin', 'log-database-status'],
    queryFn: () => services.adminStatus.getLogDatabaseStatus(),
    enabled: dialogOpen && isLogDbSwitch,
    staleTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const loadingLogDb = isLogDbSwitch && logDbQuery.isFetching;
  const logDbStatus = logDbQuery.isSuccess ? logDbQuery.data : undefined;
  const availableLogDbTargets = logDbStatus?.available_targets ?? [];
  const activeDatabase = logDbStatus?.active_database ?? '';
  const activeDatabaseKey = LOG_DATABASE_LABEL_KEYS[activeDatabase];
  const migrating = logDbStatus?.migration === 'migrating';
  const retentionDays = logDbStatus?.retention_days;
  const retentionSummary = [
    ['postgres', 'PG'],
    ['sqlite', 'SQLite'],
    ['clickhouse', 'CH'],
  ]
    .filter(([key]) => retentionDays?.[key] != null)
    .map(([key, label]) => `${label} ${retentionDays?.[key]}`)
    .join(' / ');

  useEffect(() => {
    void fetchTaskTypes();
  }, [fetchTaskTypes]);

  useEffect(() => {
    setParamValues({});
  }, [selectedTask]);

  const handleDispatch = async () => {
    if (!selectedTaskType) return;

    try {
      setDispatching(true);

      const params: DispatchTaskRequest = {
        task_type: selectedTaskType,
      };

      if (selectedTask?.supports_time) {
        if (startTime) params.start_time = startTime.toISOString();
        if (endTime) params.end_time = endTime.toISOString();
      }

      if (selectedTask?.type === 'user_gamification') {
        if (userId) params.user_id = userId;
      }

      // Handle dynamic parameters — type coercion (number vs string) is
      // centralised in buildTaskPayload; do not inline it here.
      if (selectedTask?.params && selectedTask.params.length > 0) {
        const { payload, error } = buildTaskPayload(
          selectedTask.params,
          paramValues,
        );
        if (error) {
          toast.error(error);
          setDispatching(false);
          return;
        }
        params.payload = payload ?? undefined;
      }

      const taskID = await services.adminTask.dispatchTask(params);

      toast.success(t('dispatchSuccess'), {
        description: t('dispatchSuccessDesc', {
          name: selectedTask?.name || selectedTaskType,
          taskId: taskID,
        }),
      });
      setDialogOpen(false);

      setStartTime(undefined);
      setEndTime(undefined);
      setUserId('');
      setParamValues({});
    } catch (err) {
      toast.error(t('dispatchFailed'), {
        description: err instanceof Error ? err.message : t('unknownError'),
      });
    } finally {
      setDispatching(false);
    }
  };

  return (
    <>
      {error ? (
        <div className='p-8 border border-dashed rounded-xl bg-card'>
          <ErrorInline
            error={error}
            onRetry={fetchTaskTypes}
            className='justify-center'
          />
        </div>
      ) : loading && taskTypes.length === 0 ? (
        <LoadingStateWithBorder
          icon={Layers}
          description={t('loadingTaskTypes')}
        />
      ) : taskTypes.length === 0 ? (
        <EmptyStateWithBorder icon={Layers} description={t('noTaskTypes')} />
      ) : (
        <div className='grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-4'>
          {taskTypes.map((task) => (
            <Card key={task.type} className='min-w-0 gap-4 p-4'>
              <div className='space-y-2'>
                <div className='flex items-start justify-between gap-2'>
                  <h2 className='min-w-0 text-sm font-semibold leading-snug wrap-anywhere'>
                    {task.name}
                  </h2>
                  <Badge
                    variant='secondary'
                    className='shrink-0 font-mono text-[10px]'
                  >
                    {task.queue}
                  </Badge>
                </div>
                <p className='line-clamp-2 text-xs leading-relaxed text-muted-foreground'>
                  {task.description}
                </p>
              </div>
              <div className='flex flex-wrap gap-1.5'>
                <Badge
                  variant='outline'
                  className='h-auto max-w-full shrink whitespace-normal font-mono text-[10px] text-muted-foreground wrap-anywhere'
                >
                  {t('taskType')}
                  {task.type}
                </Badge>
                <Badge
                  variant='outline'
                  className='font-mono text-[10px] text-muted-foreground'
                >
                  {t('taskRetry')}
                  {task.max_retry}
                </Badge>
              </div>
              <Button
                className='mt-auto w-full'
                variant='secondary'
                size='sm'
                onClick={(event) => {
                  dispatchTrigger.current = event.currentTarget;
                  setSelectedTaskType(task.type);
                  setDialogOpen(true);
                }}
              >
                <Play aria-hidden='true' className='size-3' />
                {t('executeNow')}
              </Button>
            </Card>
          ))}
        </div>
      )}

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent
          className='sm:max-w-lg md:max-w-lg'
          onCloseAutoFocus={(event) => {
            if (dispatchTrigger.current?.isConnected) {
              event.preventDefault();
              dispatchTrigger.current.focus();
            }
          }}
        >
          <DialogHeader>
            <DialogTitle>
              {isLogDbSwitch && selectedTask
                ? selectedTask.name
                : t('dispatchTask')}
            </DialogTitle>
            <DialogDescription>
              {(isLogDbSwitch && selectedTask?.description) ||
                t('dispatchTaskDesc')}
            </DialogDescription>
          </DialogHeader>

          <div className='grid gap-4 py-2'>
            {selectedTask && !isLogDbSwitch && (
              <div className='grid gap-2'>
                <p className='text-sm font-medium'>{t('executeTask')}</p>
                <div className='flex min-w-0 items-center gap-3 rounded-lg bg-muted/50 p-3'>
                  <Layers
                    aria-hidden='true'
                    className='size-4 shrink-0 text-muted-foreground'
                  />
                  <div className='flex min-w-0 flex-col'>
                    <span className='text-sm font-medium wrap-anywhere'>
                      {selectedTask.name}
                    </span>
                    <span className='font-mono text-xs text-muted-foreground wrap-anywhere'>
                      {selectedTask.type}
                    </span>
                  </div>
                </div>
              </div>
            )}

            {isLogDbSwitch &&
              (loadingLogDb ? (
                <p
                  role='status'
                  className='flex items-center gap-2 text-xs text-muted-foreground'
                >
                  <Spinner className='size-3' />
                  {common('loading')}
                </p>
              ) : logDbStatus ? (
                <KeyValueGrid
                  dashed={false}
                  className='gap-0 rounded-lg border border-dashed bg-muted/20'
                  items={[
                    {
                      label: t('logPrimaryDb'),
                      value: activeDatabaseKey
                        ? t(activeDatabaseKey)
                        : activeDatabase,
                    },
                    {
                      label: t('migrationStatus'),
                      value: (
                        <StatusBadge tone={migrating ? 'warning' : 'neutral'}>
                          {t(migrating ? 'migrating' : 'idle')}
                        </StatusBadge>
                      ),
                    },
                    {
                      label: t('retentionDays'),
                      value: retentionSummary || '—',
                      mono: true,
                      fullWidth: true,
                    },
                  ]}
                />
              ) : (
                logDbQuery.isError && (
                  <ErrorInline
                    message={t('logDbStatusUnavailable')}
                    onRetry={() => void logDbQuery.refetch()}
                  />
                )
              ))}

            {(() => {
              const targetTask = selectedTask;
              if (targetTask?.supports_time) {
                return (
                  <>
                    <div className='grid gap-2'>
                      <Label>{t('startTime')}</Label>
                      <DatePickerWithTime
                        date={startTime}
                        setDate={setStartTime}
                      />
                      <p className='text-xs text-muted-foreground'>
                        {t('startTimeDesc')}
                      </p>
                    </div>
                    <div className='grid gap-2'>
                      <Label>{t('endTime')}</Label>
                      <DatePickerWithTime date={endTime} setDate={setEndTime} />
                      <p className='text-xs text-muted-foreground'>
                        {t('endTimeDesc')}
                      </p>
                    </div>
                  </>
                );
              }
              return null;
            })()}

            {(() => {
              const targetTask = selectedTask;
              if (
                !targetTask ||
                !targetTask.params ||
                targetTask.params.length === 0
              ) {
                return null;
              }
              return (
                <div className='space-y-4'>
                  {targetTask.params.map((param) => {
                    const isSwitchTarget =
                      param.name === 'target' && isLogDbSwitch;
                    return (
                      <div key={param.name} className='grid gap-2'>
                        <Label
                          htmlFor={`param-${param.name}`}
                          className='flex items-center gap-1'
                        >
                          {param.label}
                          {param.required && (
                            <span className='text-destructive font-bold'>
                              *
                            </span>
                          )}
                        </Label>
                        {param.type === 'text' ? (
                          <Textarea
                            id={`param-${param.name}`}
                            placeholder={param.placeholder}
                            className='text-xs min-h-[80px]'
                            value={paramValues[param.name] || ''}
                            onChange={(e) =>
                              setParamValues((prev) => ({
                                ...prev,
                                [param.name]: e.target.value,
                              }))
                            }
                          />
                        ) : param.type === 'boolean' ? (
                          <div className='flex items-center gap-2 pt-1 h-9'>
                            <Switch
                              id={`param-${param.name}`}
                              checked={paramValues[param.name] === 'true'}
                              onCheckedChange={(checked) =>
                                setParamValues((prev) => ({
                                  ...prev,
                                  [param.name]: checked ? 'true' : 'false',
                                }))
                              }
                            />
                            <span className='text-xs text-muted-foreground'>
                              {paramValues[param.name] === 'true'
                                ? t('paramOn')
                                : t('paramOff')}
                            </span>
                          </div>
                        ) : isSwitchTarget &&
                          (loadingLogDb || availableLogDbTargets.length > 0) ? (
                          <Select
                            value={paramValues[param.name] || ''}
                            onValueChange={(value) =>
                              setParamValues((prev) => ({
                                ...prev,
                                [param.name]: value,
                              }))
                            }
                            disabled={dispatching || loadingLogDb}
                          >
                            <SelectTrigger
                              id={`param-${param.name}`}
                              className='w-full text-xs'
                              size='sm'
                            >
                              <SelectValue placeholder={t('selectLogDb')} />
                            </SelectTrigger>
                            <SelectContent>
                              {availableLogDbTargets.map((target) => (
                                <SelectItem key={target} value={target}>
                                  {LOG_DATABASE_LABEL_KEYS[target]
                                    ? t(LOG_DATABASE_LABEL_KEYS[target])
                                    : target}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        ) : (
                          <Input
                            id={`param-${param.name}`}
                            type={param.type === 'number' ? 'number' : 'text'}
                            placeholder={param.placeholder}
                            className='text-xs'
                            value={paramValues[param.name] || ''}
                            onChange={(e) =>
                              setParamValues((prev) => ({
                                ...prev,
                                [param.name]: e.target.value,
                              }))
                            }
                          />
                        )}
                        {param.description && (
                          <p className='text-[10px] text-muted-foreground'>
                            {param.description}
                          </p>
                        )}
                      </div>
                    );
                  })}
                </div>
              );
            })()}

            {(() => {
              const targetTask = selectedTask;
              const hasTime = targetTask?.supports_time;
              const hasParams =
                targetTask?.params && targetTask.params.length > 0;
              if (!hasTime && !hasParams) {
                return (
                  <div className='flex items-center gap-2 text-sm text-muted-foreground bg-muted/50 p-3 rounded-md border border-dashed'>
                    <Info className='h-4 w-4' />
                    <span>{t('noParamsHint')}</span>
                  </div>
                );
              }
              return null;
            })()}
          </div>

          <DialogFooter>
            <Button
              variant='ghost'
              onClick={() => setDialogOpen(false)}
              disabled={dispatching}
              className='h-8 text-xs'
            >
              {t('cancel')}
            </Button>
            <Button
              onClick={handleDispatch}
              disabled={dispatching || loadingLogDb}
              className='h-8 text-xs'
            >
              {dispatching ? (
                <Spinner className='size-3' />
              ) : (
                <Play className='size-3' />
              )}
              {dispatching ? t('dispatching') : t('start')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
