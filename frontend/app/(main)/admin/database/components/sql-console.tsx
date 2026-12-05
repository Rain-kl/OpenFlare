'use client';

import * as React from 'react';
import { useRef, useState } from 'react';
import { useTheme } from 'next-themes';
import CodeMirror from '@uiw/react-codemirror';
import { sql } from '@codemirror/lang-sql';
import { toast } from 'sonner';
import { useTranslations } from 'next-intl';
import { ArrowLeft, Play, RefreshCw, Terminal, Trash2 } from 'lucide-react';

import { Button } from '@/components/ui/button';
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
import type { ExecuteSQLResponse } from '@/lib/services/db-manage';
import { DbManageService } from '@/lib/services/db-manage';

/**
 * 格式化表格单元格内容
 */
const formatCellValue = (val: unknown): string => {
  if (val === null || val === undefined) return '-';
  if (typeof val === 'boolean') return val ? 'true' : 'false';
  if (typeof val === 'object') {
    try {
      return JSON.stringify(val);
    } catch {
      return '[Object]';
    }
  }
  return String(val);
};

interface SQLConsoleProps {
  dbType?: string; // "postgres" | "sqlite"
  onClose: () => void;
}

export function SQLConsole({ dbType, onClose }: SQLConsoleProps) {
  const t = useTranslations('admin.database.sql');
  const common = useTranslations('common');
  // SQL 控制台状态
  const [sqlQuery, setSqlQuery] = useState<string>('');
  const [executingSQL, setExecutingSQL] = useState<boolean>(false);
  const [sqlResult, setSqlResult] = useState<ExecuteSQLResponse | null>(null);
  const [sqlError, setSqlError] = useState<string | null>(null);

  // 拖拽与主题状态
  const containerRef = useRef<HTMLDivElement>(null);
  const [editorHeight, setEditorHeight] = useState<number>(240);
  const { resolvedTheme } = useTheme();
  const cmTheme = resolvedTheme === 'dark' ? 'dark' : 'light';

  const dragStart = useRef({ y: 0, height: 0 });
  const resizeEditor = (value: number) => {
    const containerHeight =
      containerRef.current?.getBoundingClientRect().height;
    if (containerHeight)
      setEditorHeight(Math.max(80, Math.min(containerHeight - 80, value)));
  };

  // 执行 SQL 查询
  const handleExecuteSQL = async () => {
    if (!sqlQuery.trim()) return;
    setExecutingSQL(true);
    setSqlResult(null);
    setSqlError(null);
    try {
      const result = await DbManageService.executeSQL(sqlQuery);
      setSqlResult(result);
      toast.success(t('sqlExecSuccess'));
    } catch (err) {
      setSqlError(err instanceof Error ? err.message : t('unknownExecError'));
      toast.error(t('sqlExecFailed'));
    } finally {
      setExecutingSQL(false);
    }
  };

  // Preset SQL 选择器
  const handlePresetSQLChange = (query: string) => {
    setSqlQuery(query);
  };

  const handleClose = () => {
    setSqlResult(null);
    setSqlError(null);
    onClose();
  };

  return (
    <div className='py-6 px-1 space-y-6 w-full'>
      {/* 顶部控制与标题 */}
      <div className='flex items-center justify-between pb-2'>
        <div className='flex items-center gap-3'>
          <Button
            variant='outline'
            size='icon'
            className='h-8 w-8'
            aria-label={common('close')}
            onClick={handleClose}
          >
            <ArrowLeft className='size-4' />
          </Button>
          <div className='flex items-center gap-2'>
            <Terminal className='size-5 text-primary' />
            <div>
              <h1 className='text-2xl font-semibold tracking-tight'>
                {t('sqlQueryTerminal')}
              </h1>
            </div>
          </div>
        </div>
        <div className='text-xs text-muted-foreground font-mono'>
          {t('connected', {
            database: dbType === 'postgres' ? 'PostgreSQL' : 'SQLite',
          })}
        </div>
      </div>

      {/* 类似于 VS Code 的单个整体编辑器+结果区域，固定高度，有分水岭拖拽调整大小 */}
      <div
        ref={containerRef}
        className='w-full border border-dashed bg-card rounded-lg overflow-hidden flex flex-col h-[calc(100vh-140px)] min-h-[500px]'
      >
        {/* 顶部编辑工具栏 */}
        <div className='flex items-center justify-between px-4 py-2 border-b bg-muted/40 shrink-0 gap-4 flex-wrap'>
          <div className='flex items-center gap-2'>
            <Terminal className='size-4 text-primary' />
            <span className='text-xs font-semibold'>{t('sqlEditor')}</span>
          </div>

          <div className='flex items-center gap-3 flex-wrap'>
            {/* 快速模板 */}
            <div className='flex items-center gap-1.5'>
              <span className='text-[11px] text-muted-foreground'>
                {t('quickTemplates')}
              </span>
              <Select onValueChange={handlePresetSQLChange}>
                <SelectTrigger
                  aria-label={t('selectPresetSQL')}
                  className='h-7 w-[180px] text-[11px] bg-background'
                >
                  <SelectValue placeholder={t('selectPresetSQL')} />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='SELECT * FROM users LIMIT 10;'>
                    {t('queryUsers')}
                  </SelectItem>
                  <SelectItem value='SELECT * FROM uploads LIMIT 10;'>
                    {t('queryFiles')}
                  </SelectItem>
                  <SelectItem value='SELECT * FROM task_executions ORDER BY created_at DESC LIMIT 10;'>
                    {t('queryTaskExecutions')}
                  </SelectItem>
                  <SelectItem value='SELECT sqlite_version();'>
                    {t('sqliteVersion')}
                  </SelectItem>
                  <SelectItem value='SELECT version();'>
                    {t('postgresVersion')}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>

            {/* 控制按钮 */}
            <div className='flex items-center gap-1.5'>
              <Button
                variant='ghost'
                size='icon'
                className='h-7 w-7 text-muted-foreground hover:text-foreground'
                onClick={() => setSqlQuery('')}
                aria-label={t('clearEditor')}
                title={t('clearEditor')}
              >
                <Trash2 className='size-3.5' />
              </Button>
              <Button
                size='sm'
                className='h-7 px-3 gap-1 text-[11px]'
                onClick={handleExecuteSQL}
                disabled={executingSQL || !sqlQuery.trim()}
              >
                <Play className='size-3' />
                {executingSQL ? t('running') : t('run')}
              </Button>
            </div>
          </div>
        </div>

        {/* 上半区：编辑器输入框 */}
        <div
          style={{ height: editorHeight }}
          className='w-full overflow-hidden relative min-h-[100px] bg-background'
        >
          <CodeMirror
            value={sqlQuery}
            height='100%'
            extensions={[sql()]}
            theme={cmTheme}
            onChange={(value) => setSqlQuery(value)}
            className='h-full text-xs font-mono'
            basicSetup={{
              lineNumbers: true,
              foldGutter: true,
              dropCursor: true,
              allowMultipleSelections: false,
              indentOnInput: true,
            }}
          />
        </div>

        {/* 拖动分割线 */}
        <div
          role='separator'
          tabIndex={0}
          aria-orientation='horizontal'
          aria-label={t('dragResize')}
          aria-valuetext={`${Math.round(editorHeight)}px`}
          onPointerDown={(event) => {
            dragStart.current = { y: event.clientY, height: editorHeight };
            event.currentTarget.setPointerCapture(event.pointerId);
          }}
          onPointerMove={(event) => {
            if (event.currentTarget.hasPointerCapture(event.pointerId)) {
              resizeEditor(
                dragStart.current.height + event.clientY - dragStart.current.y,
              );
            }
          }}
          onKeyDown={(event) => {
            if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
            event.preventDefault();
            resizeEditor(editorHeight + (event.key === 'ArrowUp' ? -16 : 16));
          }}
          className='h-1.5 touch-none bg-border/60 hover:bg-primary/50 cursor-row-resize transition-colors flex items-center justify-center shrink-0 select-none z-10 focus-visible:outline-2 focus-visible:outline-ring'
        >
          <div className='w-8 h-1 rounded bg-muted-foreground/30' />
        </div>

        {/* 下半区：查看结果 (可滑动查看) */}
        <div className='flex-1 min-h-[100px] flex flex-col overflow-hidden bg-muted/10'>
          {/* 结果栏工具提示 */}
          <div className='flex items-center justify-between px-4 py-1.5 border-b bg-muted/20 shrink-0 text-[11px] text-muted-foreground font-mono'>
            <span className='font-semibold'>{t('executionOutput')}</span>
            {sqlResult && (
              <span>
                {t('type')}: {sqlResult.type.toUpperCase()} | {t('duration')}:{' '}
                {sqlResult.execution_time_ms} ms
              </span>
            )}
          </div>

          {/* 滚动结果内容 */}
          <div className='flex-1 overflow-auto p-4 min-h-0'>
            {executingSQL && (
              <div className='flex flex-col items-center justify-center h-full py-10 space-y-2'>
                <RefreshCw className='size-5 text-primary animate-spin' />
                <span className='text-xs text-muted-foreground'>
                  {t('executingQuery')}
                </span>
              </div>
            )}

            {sqlError && (
              <div className='bg-destructive/10 border border-destructive/20 text-destructive font-mono text-xs p-4 rounded-lg overflow-auto h-full max-h-[300px]'>
                <p className='font-semibold mb-1'>{t('execErrorTitle')}</p>
                <pre className='whitespace-pre-wrap'>{sqlError}</pre>
              </div>
            )}

            {sqlResult && (
              <div className='h-full flex flex-col'>
                {sqlResult.type === 'select' &&
                  sqlResult.columns &&
                  sqlResult.columns.length > 0 && (
                    <div className='border rounded-md overflow-auto max-w-full max-h-full bg-background relative flex-1 min-h-0'>
                      <Table className='text-xs'>
                        <TableHeader className='bg-muted/40 font-semibold sticky top-0 z-10'>
                          <TableRow>
                            {sqlResult.columns.map((col) => (
                              <TableHead
                                key={col}
                                className='font-semibold text-foreground py-2'
                              >
                                {col}
                              </TableHead>
                            ))}
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {sqlResult.results && sqlResult.results.length > 0 ? (
                            sqlResult.results.map((row, rIndex) => (
                              <TableRow
                                key={rIndex}
                                className='hover:bg-muted/10'
                              >
                                {sqlResult.columns!.map((col) => (
                                  <TableCell
                                    key={col}
                                    className='font-mono py-1.5'
                                  >
                                    <span
                                      className='truncate max-w-[240px] block'
                                      title={formatCellValue(row[col])}
                                    >
                                      {formatCellValue(row[col])}
                                    </span>
                                  </TableCell>
                                ))}
                              </TableRow>
                            ))
                          ) : (
                            <TableRow>
                              <TableCell
                                colSpan={sqlResult.columns.length}
                                className='text-center py-10 text-muted-foreground'
                              >
                                {t('queryResultEmpty')}
                              </TableCell>
                            </TableRow>
                          )}
                        </TableBody>
                      </Table>
                    </div>
                  )}

                {sqlResult.type === 'exec' && (
                  <div className='bg-primary/5 border border-primary/10 text-primary-foreground font-mono text-xs p-6 rounded-lg text-center my-auto'>
                    <p className='text-foreground text-sm font-semibold'>
                      {t('sqlExecSuccessTitle')}
                    </p>
                    <p className='text-muted-foreground mt-2'>
                      {t('affectedRows', {
                        rows: sqlResult.affected_rows,
                        ms: sqlResult.execution_time_ms,
                      })}
                    </p>
                  </div>
                )}
              </div>
            )}

            {!executingSQL && !sqlResult && !sqlError && (
              <div className='flex flex-col items-center justify-center h-full py-10 text-muted-foreground opacity-60'>
                <Terminal className='size-8 mb-2' />
                <span className='text-xs'>{t('editorReady')}</span>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
