'use client';

import * as React from 'react';
import { useTranslations } from 'next-intl';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { AnimatePresence, motion } from 'motion/react';
import {
  Download,
  Eye,
  FileArchive,
  Loader2,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  FileImagePreview,
  FileMimeIcon,
  ListActionButton,
  ListActions,
  SearchInput,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import services, { formatFileSize } from '@/lib/services';
import type { Upload as UploadRecord } from '@/lib/services/upload/types';
import { formatDateTime } from '@/lib/utils';

export function FileList() {
  const uiText = useTranslations('runtime');

  const t = useTranslations('admin.files');
  const queryClient = useQueryClient();
  const [keyword, setKeyword] = React.useState('');
  const [debouncedKeyword, setDebouncedKeyword] = React.useState('');
  const [selectedIds, setSelectedIds] = React.useState<Set<string>>(new Set());
  const [deleteTarget, setDeleteTarget] = React.useState<UploadRecord | null>(
    null,
  );
  const [detailTarget, setDetailTarget] = React.useState<UploadRecord | null>(
    null,
  );
  const [page, setPage] = React.useState(1);
  const pageSize = 15; // 表格视图下 15 条更紧凑

  // 搜索防抖
  React.useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedKeyword(keyword);
      setPage(1);
    }, 400);
    return () => clearTimeout(timer);
  }, [keyword]);

  // 文件列表查询
  const listQuery = useQuery({
    queryKey: ['files', 'all', page, pageSize, debouncedKeyword],
    queryFn: () =>
      services.adminUpload.listUploads(
        page,
        pageSize,
        debouncedKeyword || undefined,
      ),
  });

  const storageDriverQuery = useQuery({
    queryKey: ['admin', 'storage-config', 'driver'],
    queryFn: async () => {
      const record =
        await services.adminSystemConfig.getSystemConfig('storage_config');
      const cfg = JSON.parse(record.value) as { driver?: string };
      return cfg.driver ?? 'local';
    },
  });

  const files = listQuery.data?.items ?? [];
  const total = listQuery.data?.total ?? 0;
  const totalPages = Math.ceil(total / pageSize);

  const isAllSelected =
    files.length > 0 && files.every((f) => selectedIds.has(f.id));
  const isSomeSelected =
    files.length > 0 &&
    files.some((f) => selectedIds.has(f.id)) &&
    !isAllSelected;

  const handleSelectAll = () => {
    if (isAllSelected) {
      setSelectedIds((prev) => {
        const next = new Set(prev);
        files.forEach((f) => next.delete(f.id));
        return next;
      });
    } else {
      setSelectedIds((prev) => {
        const next = new Set(prev);
        files.forEach((f) => next.add(f.id));
        return next;
      });
    }
  };

  // 删除单文件
  const deleteMutation = useMutation({
    mutationFn: (id: string) => services.adminUpload.deleteFile(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ['files', 'my'] });
      void queryClient.invalidateQueries({ queryKey: ['files', 'stats'] });
      toast.success(t('list.deleteSuccess'));
      setDeleteTarget(null);
    },
    onError: (err: Error) => toast.error(err.message || t('list.deleteFailed')),
  });

  // 批量 ZIP 下载
  const batchDownloadMutation = useMutation({
    mutationFn: (ids: string[]) => services.adminUpload.batchDownload(ids),
    onSuccess: (blob) => {
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = 'batch_download.zip';
      a.click();
      URL.revokeObjectURL(url);
      toast.success(t('list.batchDownloadSuccess'));
    },
    onError: () => toast.error(t('list.batchDownloadFailed')),
  });

  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const clearSelection = () => setSelectedIds(new Set());

  const selectAll = () => setSelectedIds(new Set(files.map((f) => f.id)));

  const handleDownload = (file: UploadRecord) => {
    const url = services.adminUpload.getDownloadUrl(file.id);
    const a = document.createElement('a');
    a.href = url;
    a.download = file.file_name;
    a.click();
  };

  return (
    <div className='space-y-6'>
      {/* 搜索栏 */}
      <div className='flex items-center gap-3'>
        <SearchInput
          containerClassName='flex-1 max-w-sm'
          className='h-8 text-xs rounded-lg focus-visible:ring-0'
          placeholder={t('list.searchPlaceholder')}
          value={keyword}
          onValueChange={setKeyword}
        />
        {files.length > 0 && (
          <Button
            size='sm'
            variant='ghost'
            className='text-xs h-8 border border-dashed text-muted-foreground'
            onClick={
              selectedIds.size === files.length ? clearSelection : selectAll
            }
          >
            {selectedIds.size === files.length
              ? t('list.deselectAll')
              : t('list.selectAll')}
          </Button>
        )}

        {/* 打包下载等批量操作 */}
        <div className='flex items-center gap-2 ml-auto shrink-0'>
          <AnimatePresence>
            {selectedIds.size > 0 && (
              <motion.div
                initial={{ opacity: 0, scale: 0.9 }}
                animate={{ opacity: 1, scale: 1 }}
                exit={{ opacity: 0, scale: 0.9 }}
                className='flex items-center gap-2'
              >
                <Badge variant='secondary' className='text-xs px-2.5'>
                  {t('list.selectedCount', { count: selectedIds.size })}
                </Badge>
                <Button
                  size='sm'
                  variant='outline'
                  className='border-dashed text-xs h-8'
                  onClick={() => batchDownloadMutation.mutate([...selectedIds])}
                  disabled={batchDownloadMutation.isPending}
                >
                  {batchDownloadMutation.isPending ? (
                    <Loader2 className='size-3.5 mr-1 animate-spin' />
                  ) : (
                    <FileArchive className='size-3.5 mr-1' />
                  )}
                  {t('list.batchDownload')}
                </Button>
                <Button
                  size='sm'
                  variant='ghost'
                  className='text-xs h-8 px-2'
                  onClick={clearSelection}
                >
                  <X className='size-3.5' />
                </Button>
              </motion.div>
            )}
          </AnimatePresence>
        </div>

        {total > 0 && (
          <span className='text-xs text-muted-foreground shrink-0'>
            {t('list.totalFiles', { count: total })}
          </span>
        )}
      </div>

      {/* 文件列表 Table */}
      {listQuery.isPending ? (
        <div className='flex items-center justify-center py-20'>
          <Loader2 className='size-6 animate-spin text-primary' />
        </div>
      ) : files.length === 0 ? (
        <EmptyStateWithBorder
          icon={Upload}
          title={debouncedKeyword ? t('list.noMatch') : t('list.noFiles')}
          description=''
          className='py-20'
        />
      ) : (
        <div className='border border-dashed rounded-xl bg-card overflow-hidden'>
          <Table>
            <TableHeader>
              <TableRow className='hover:bg-transparent border-dashed'>
                <TableHead className='w-[50px] pl-4 py-3'>
                  <Checkbox
                    checked={
                      isAllSelected ||
                      (isSomeSelected ? 'indeterminate' : false)
                    }
                    onCheckedChange={handleSelectAll}
                  />
                </TableHead>
                <TableHead className='w-[80px] py-3'>
                  {t('list.colPreview')}
                </TableHead>
                <TableHead className='w-[180px] py-3'>ID</TableHead>
                <TableHead className='py-3'>{t('list.colName')}</TableHead>
                <TableHead className='max-w-[200px] truncate py-3'>
                  {t('list.colPath')}
                </TableHead>
                <TableHead className='w-[100px] py-3'>
                  {t('list.colType')}
                </TableHead>
                <TableHead className='w-[125px] py-3'>
                  {t('list.colMime')}
                </TableHead>
                <TableHead className='w-[100px] py-3'>
                  {t('list.colSize')}
                </TableHead>
                <TableHead className='w-[150px] py-3'>
                  {t('list.colUploadedAt')}
                </TableHead>
                <TableHead className='w-[120px] text-center pr-4 py-3'>
                  {t('list.colActions')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {files.map((file) => {
                const isSelected = selectedIds.has(file.id);
                return (
                  <TableRow
                    key={file.id}
                    className={`border-dashed hover:bg-muted/30 transition-colors ${
                      isSelected ? 'bg-sky-500/5 hover:bg-sky-500/10' : ''
                    }`}
                  >
                    <TableCell className='pl-4 py-3'>
                      <Checkbox
                        checked={isSelected}
                        onCheckedChange={() => toggleSelect(file.id)}
                      />
                    </TableCell>
                    <TableCell className='py-3'>
                      <div className='flex items-center justify-center size-9 rounded-lg bg-muted/40 overflow-hidden border'>
                        {file.mime_type.startsWith('image/') ? (
                          <FileImagePreview
                            fileId={file.id}
                            alt={file.file_name}
                            quality='low'
                            variant='compact'
                            className='size-full object-cover'
                          />
                        ) : (
                          <FileMimeIcon
                            mimeType={file.mime_type}
                            className='size-4.5'
                          />
                        )}
                      </div>
                    </TableCell>
                    <TableCell className='py-3 font-mono text-[11px] text-muted-foreground select-all'>
                      {file.id}
                    </TableCell>
                    <TableCell
                      className='py-3 font-medium max-w-[180px] truncate text-xs'
                      title={file.file_name}
                    >
                      {file.file_name}
                    </TableCell>
                    <TableCell
                      className='py-3 font-mono text-[11px] max-w-[200px] truncate text-muted-foreground select-all'
                      title={file.file_path}
                    >
                      {file.file_path}
                    </TableCell>
                    <TableCell className='py-3'>
                      <Badge
                        variant='secondary'
                        className='text-[10px] py-0 px-1.5 font-normal rounded-md'
                      >
                        {file.type}
                      </Badge>
                    </TableCell>
                    <TableCell
                      className='py-3 text-[11px] text-muted-foreground truncate max-w-[125px]'
                      title={file.mime_type}
                    >
                      {file.mime_type}
                    </TableCell>
                    <TableCell className='py-3 text-xs'>
                      {formatFileSize(file.file_size)}
                    </TableCell>
                    <TableCell className='py-3 text-xs text-muted-foreground'>
                      {formatDateTime(file.created_at)}
                    </TableCell>
                    <TableCell className='py-3 text-center pr-4'>
                      <ListActions>
                        <ListActionButton
                          icon={Eye}
                          label={t('list.viewDetail')}
                          onClick={() => setDetailTarget(file)}
                        />
                        <ListActionButton
                          icon={Download}
                          label={t('list.download')}
                          onClick={() => handleDownload(file)}
                        />
                        <ListActionButton
                          icon={Trash2}
                          label={t('list.delete')}
                          tone='destructive'
                          onClick={() => setDeleteTarget(file)}
                        />
                      </ListActions>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {/* 分页 */}
      {totalPages > 1 && (
        <div className='flex items-center justify-center gap-2 pt-2'>
          <Button
            size='sm'
            variant='outline'
            className='border-dashed text-xs h-7 px-3'
            disabled={page <= 1}
            onClick={() => setPage((p) => p - 1)}
          >
            {t('list.prevPage')}
          </Button>
          <span className='text-xs text-muted-foreground'>
            {page} / {totalPages}
          </span>
          <Button
            size='sm'
            variant='outline'
            className='border-dashed text-xs h-7 px-3'
            disabled={page >= totalPages}
            onClick={() => setPage((p) => p + 1)}
          >
            {t('list.nextPage')}
          </Button>
        </div>
      )}

      {/* 详情查看 Sheet */}
      <Sheet
        open={!!detailTarget}
        onOpenChange={(open) => !open && setDetailTarget(null)}
      >
        <SheetContent className='w-full sm:max-w-md overflow-y-auto p-6'>
          <SheetHeader className='border-b pb-4 px-0'>
            <SheetTitle>{t('list.detailTitle')}</SheetTitle>
            <SheetDescription>{t('list.detailDesc')}</SheetDescription>
          </SheetHeader>

          {detailTarget && (
            <div className='space-y-6 py-4'>
              {/* 大图/格式预览 */}
              <div className='flex items-center justify-center h-48 rounded-xl bg-muted/30 border border-dashed overflow-hidden p-2'>
                {detailTarget.mime_type.startsWith('image/') ? (
                  <FileImagePreview
                    fileId={detailTarget.id}
                    alt={detailTarget.file_name}
                    quality='low'
                    className='max-h-full max-w-full object-contain rounded-lg'
                    fallbackClassName='min-h-32 w-full rounded-lg'
                  />
                ) : (
                  <div className='flex flex-col items-center gap-3'>
                    <FileMimeIcon
                      mimeType={detailTarget.mime_type}
                      className='size-14'
                    />
                    <span className='text-xs font-medium text-muted-foreground uppercase'>
                      {t('list.extensionFile', {
                        ext: detailTarget.extension,
                      })}
                    </span>
                  </div>
                )}
              </div>

              {/* 元数据列表 */}
              <div className='space-y-4 text-xs'>
                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailId')}
                  </span>
                  <span className='col-span-2 font-mono break-all select-all text-foreground/90'>
                    {detailTarget.id}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailName')}
                  </span>
                  <span className='col-span-2 break-all font-medium text-foreground/90'>
                    {detailTarget.file_name}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailPath')}
                  </span>
                  <span className='col-span-2 font-mono break-all select-all text-foreground/90'>
                    {detailTarget.file_path}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailSize')}
                  </span>
                  <span className='col-span-2 text-foreground/90'>
                    {formatFileSize(detailTarget.file_size)} (
                    {detailTarget.file_size.toLocaleString()} {t('list.bytes')})
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailMime')}
                  </span>
                  <span className='col-span-2 font-mono text-foreground/90'>
                    {detailTarget.mime_type}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailExtension')}
                  </span>
                  <span className='col-span-2 font-mono text-foreground/90'>
                    {detailTarget.extension}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {uiText('ui_fileHash')}
                  </span>
                  <span className='col-span-2 font-mono break-all select-all text-foreground/90'>
                    {detailTarget.hash}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailBizType')}
                  </span>
                  <span className='col-span-2'>
                    <Badge
                      variant='secondary'
                      className='text-[10px] py-0 px-2 rounded-md font-normal'
                    >
                      {detailTarget.type}
                    </Badge>
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailDriver')}
                  </span>
                  <span className='col-span-2 font-mono text-foreground/90'>
                    {storageDriverQuery.data ?? 'local'}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailUploaderId')}
                  </span>
                  <span className='col-span-2 font-mono text-foreground/90'>
                    {detailTarget.user_id}
                  </span>
                </div>

                <div className='grid grid-cols-3 gap-2 border-b border-dashed pb-2'>
                  <span className='text-muted-foreground font-medium'>
                    {t('list.detailUploadedAt')}
                  </span>
                  <span className='col-span-2 text-foreground/90'>
                    {formatDateTime(detailTarget.created_at)}
                  </span>
                </div>

                {detailTarget.metadata &&
                  Object.keys(detailTarget.metadata).length > 0 && (
                    <div className='space-y-1.5 pt-2'>
                      <span className='text-muted-foreground font-medium block'>
                        {t('list.detailMetadata')}
                      </span>
                      <pre className='p-3 bg-muted/40 border rounded-lg text-[10px] font-mono overflow-x-auto text-foreground/90 max-h-40 overflow-y-auto'>
                        {JSON.stringify(detailTarget.metadata, null, 2)}
                      </pre>
                    </div>
                  )}
              </div>
            </div>
          )}
        </SheetContent>
      </Sheet>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('list.deleteTitle')}
        description={t('list.deleteConfirm', {
          name: deleteTarget?.file_name ?? '',
        })}
        cancelLabel={t('list.cancel')}
        confirmLabel={t('list.confirmDelete')}
        tone='destructive'
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </div>
  );
}
