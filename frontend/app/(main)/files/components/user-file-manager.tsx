'use client';

import * as React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronLeft,
  ChevronRight,
  Download,
  Globe,
  Loader2,
  Lock,
  Plus,
  Trash2,
  Upload,
} from 'lucide-react';
import { toast } from 'sonner';
import { useTranslations } from 'next-intl';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  FileImagePreview,
  FileMimeIcon,
  ListActionButton,
  ListActions,
  SearchInput,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent } from '@/components/ui/card';
import services, { formatFileSize } from '@/lib/services';
import type { Upload as UploadRecord } from '@/lib/services/upload/types';
import { formatDateTime } from '@/lib/utils';

export function UserFileManager() {
  const queryClient = useQueryClient();
  const t = useTranslations('files');
  const [keyword, setKeyword] = React.useState('');
  const [debouncedKeyword, setDebouncedKeyword] = React.useState('');
  const [page, setPage] = React.useState(1);
  const [uploading, setUploading] = React.useState(false);
  const [deleteTarget, setDeleteTarget] = React.useState<UploadRecord | null>(
    null,
  );
  const [uploadAccessMode, setUploadAccessMode] = React.useState<number>(0); // 默认私有
  const fileInputRef = React.useRef<HTMLInputElement>(null);
  const pageSize = 12; // 每页 12 个卡片更均衡（3x4 或 4x3 布局）

  // 搜索防抖
  React.useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedKeyword(keyword);
      setPage(1);
    }, 400);
    return () => clearTimeout(timer);
  }, [keyword]);

  // 我的文件列表查询
  const { data, error, isPending, refetch } = useQuery({
    queryKey: ['user-files', page, pageSize, debouncedKeyword],
    queryFn: () =>
      services.upload.listMyUploads(
        page,
        pageSize,
        debouncedKeyword || undefined,
      ),
  });

  const files = data?.items ?? [];
  const total = data?.total ?? 0;
  const totalPages = Math.ceil(total / pageSize);

  // 上传文件 Mutation
  const uploadMutation = useMutation({
    mutationFn: async (file: File) => {
      return services.upload.uploadFile(
        file,
        'generic',
        undefined,
        uploadAccessMode,
      );
    },
    onMutate: () => {
      setUploading(true);
    },
    onSuccess: () => {
      toast.success(t('uploadSuccess'));
      void queryClient.invalidateQueries({ queryKey: ['user-files'] });
    },
    onError: (err: Error) => {
      toast.error(err.message || t('uploadFailed'));
    },
    onSettled: () => {
      setUploading(false);
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
    },
  });

  // 删除文件 Mutation
  const deleteMutation = useMutation({
    mutationFn: (id: string) => services.upload.deleteMyFile(id),
    onSuccess: () => {
      toast.success(t('deleteSuccess'));
      void queryClient.invalidateQueries({ queryKey: ['user-files'] });
      setDeleteTarget(null);
    },
    onError: (err: Error) => {
      toast.error(err.message || t('deleteFailed'));
    },
  });

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (file) {
      uploadMutation.mutate(file);
    }
  };

  const triggerUploadClick = () => {
    fileInputRef.current?.click();
  };

  const handleDownload = (file: UploadRecord) => {
    const url = services.upload.getDownloadUrl(file.id);
    const a = document.createElement('a');
    a.href = url;
    a.download = file.file_name;
    a.click();
  };

  return (
    <div className='flex w-full flex-col gap-6'>
      {/* 操作栏：搜索、权限选择、上传按钮 */}
      <div className='flex flex-col sm:flex-row items-stretch sm:items-center justify-between gap-4'>
        <SearchInput
          containerClassName='flex-1 max-w-md'
          className='h-9'
          placeholder={t('searchPlaceholder')}
          value={keyword}
          onValueChange={setKeyword}
        />

        <div className='flex items-center gap-3 self-end sm:self-auto'>
          {/* 上传权限设置 */}
          <div className='flex items-center gap-1.5 border border-dashed rounded-lg p-1 bg-muted/40 h-9 text-xs'>
            <Button
              type='button'
              variant={uploadAccessMode === 0 ? 'secondary' : 'ghost'}
              size='sm'
              className='h-7 px-2.5 text-xs font-normal'
              onClick={() => setUploadAccessMode(0)}
            >
              <Lock className='mr-1 size-3 text-warning' />
              {t('private')}
            </Button>
            <Button
              type='button'
              variant={uploadAccessMode === 1 ? 'secondary' : 'ghost'}
              size='sm'
              className='h-7 px-2.5 text-xs font-normal'
              onClick={() => setUploadAccessMode(1)}
            >
              <Globe className='mr-1 size-3 text-info' />
              {t('public')}
            </Button>
          </div>

          <input
            type='file'
            ref={fileInputRef}
            onChange={handleFileChange}
            className='hidden'
            disabled={uploading}
          />
          <Button
            onClick={triggerUploadClick}
            disabled={uploading}
            className='h-9 gap-1.5 text-xs font-medium'
          >
            {uploading ? (
              <Loader2 className='size-3.5 animate-spin' />
            ) : (
              <Plus className='size-3.5' />
            )}
            {uploading ? t('uploading') : t('uploadFile')}
          </Button>
        </div>
      </div>

      {/* 文件展示区 */}
      {isPending ? (
        <LoadingStateWithBorder />
      ) : error ? (
        <ErrorInline error={error} onRetry={() => void refetch()} />
      ) : files.length === 0 ? (
        <EmptyStateWithBorder
          icon={Upload}
          title={t('noFiles')}
          description={
            debouncedKeyword ? t('noMatchingFiles') : t('uploadFirstFile')
          }
          className='py-16'
          action={
            !debouncedKeyword ? (
              <Button
                type='button'
                onClick={triggerUploadClick}
                disabled={uploading}
                size='sm'
                className='text-xs'
              >
                {t('selectFileUpload')}
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className='grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 gap-4'>
          {files.map((file) => (
            <Card
              key={file.id}
              className='group hover:bg-muted/20 transition-colors overflow-hidden relative flex flex-col h-full'
            >
              {/* 文件预览/图标区 */}
              <div className='h-36 bg-muted/30 border-b border-dashed relative flex items-center justify-center overflow-hidden p-2 group-hover:bg-muted/10 transition-colors'>
                {file.mime_type.startsWith('image/') ? (
                  <FileImagePreview
                    fileId={file.id}
                    alt={file.file_name}
                    quality='medium'
                    className='max-h-full max-w-full object-contain rounded-md transition-transform duration-350 group-hover:scale-103'
                    fallbackClassName='min-h-full w-full rounded-md'
                  />
                ) : (
                  <FileMimeIcon mimeType={file.mime_type} className='size-10' />
                )}

                {/* 访问权限 Badge */}
                <div className='absolute top-2 right-2'>
                  {file.access_mode === 0 ? (
                    <Badge
                      variant='warning'
                      className='text-[10px] gap-1 px-1.5 py-0 rounded-md font-normal'
                    >
                      <Lock className='size-2.5' />
                      {t('private')}
                    </Badge>
                  ) : (
                    <Badge
                      variant='info'
                      className='text-[10px] gap-1 px-1.5 py-0 rounded-md font-normal'
                    >
                      <Globe className='size-2.5' />
                      {t('public')}
                    </Badge>
                  )}
                </div>
              </div>

              {/* 文件详情区 */}
              <CardContent className='p-4 flex-1 flex flex-col justify-between gap-3'>
                <div className='space-y-1'>
                  <h4
                    className='font-semibold text-xs text-foreground truncate select-all'
                    title={file.file_name}
                  >
                    {file.file_name}
                  </h4>
                  <div className='flex items-center justify-between text-[10px] text-muted-foreground font-mono'>
                    <span>{formatFileSize(file.file_size)}</span>
                    <span
                      className='truncate max-w-[120px]'
                      title={file.mime_type}
                    >
                      {file.mime_type}
                    </span>
                  </div>
                </div>

                <div className='flex items-center justify-between pt-1 border-t border-dashed'>
                  <span className='text-[9px] text-muted-foreground/80'>
                    {formatDateTime(file.created_at)}
                  </span>

                  <ListActions align='end'>
                    <ListActionButton
                      icon={Download}
                      label={t('downloadFile')}
                      onClick={() => handleDownload(file)}
                    />
                    <ListActionButton
                      icon={Trash2}
                      label={t('deleteFile')}
                      tone='destructive'
                      onClick={() => setDeleteTarget(file)}
                    />
                  </ListActions>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      {/* 分页 */}
      {totalPages > 1 && (
        <div className='flex items-center justify-center gap-2 pt-4'>
          <Button
            size='sm'
            variant='outline'
            className='border-dashed text-xs h-8 px-3'
            disabled={page <= 1}
            onClick={() => setPage((p) => p - 1)}
          >
            <ChevronLeft className='mr-1 size-3.5' />
            {t('prevPage')}
          </Button>
          <span className='text-xs text-muted-foreground font-medium px-2'>
            {page} / {totalPages}
          </span>
          <Button
            size='sm'
            variant='outline'
            className='border-dashed text-xs h-8 px-3'
            disabled={page >= totalPages}
            onClick={() => setPage((p) => p + 1)}
          >
            {t('nextPage')}
            <ChevronRight className='ml-1 size-3.5' />
          </Button>
        </div>
      )}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('confirmDeleteFile')}
        description={t('confirmDeleteFileDesc', {
          name: deleteTarget?.file_name || '',
        })}
        cancelLabel={t('cancel')}
        confirmLabel={t('confirmDelete')}
        tone='destructive'
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </div>
  );
}
