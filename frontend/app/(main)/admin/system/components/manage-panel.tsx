'use client';

import { useTranslations } from 'next-intl';
import { useState } from 'react';
import { toast } from 'sonner';
import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Layers, ListRestart, LucideIcon, Trash2 } from 'lucide-react';
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { ScrollArea, ScrollBar } from '@/components/ui/scroll-area';

interface ManagePageProps<T> {
  title: string;
  icon?: LucideIcon;
  data: T[];
  loading: boolean;
  error: Error | null;
  onReload: () => void;

  /** 获取初始编辑数据 */
  getInitialEditData: (item: T) => Partial<T>;
  onSave: (item: T, editData: Partial<T>) => Promise<void>;
  onDelete?: (item: T) => Promise<void>;

  /** 渲染表格 (Config-Driven) */
  columns: {
    header: string;
    cell: (item: T) => React.ReactNode;
    width?: string;
    align?: 'left' | 'center' | 'right';
    className?: string;
  }[];

  /** 渲染详情 */
  renderDetail: (props: {
    selected: T | null;
    hovered: T | null;
    editData: Partial<T>;
    onEditDataChange: (field: keyof T, value: T[keyof T]) => void;
    onSave: () => void;
    saving: boolean;
  }) => React.ReactNode;

  /** 空状态图标 */
  emptyIcon?: LucideIcon;
  emptyDescription?: string;
  loadingDescription?: string;
  getId: (item: T) => string | number;
  headerExtra?: React.ReactNode;
}

export function ManagePage<T>({
  title,
  icon: Icon,
  data,
  loading,
  error,
  onReload,
  getInitialEditData,
  onSave,
  onDelete,
  columns,
  renderDetail,
  emptyIcon = Layers,
  emptyDescription = undefined,
  loadingDescription = undefined,
  getId,
  headerExtra,
}: ManagePageProps<T>) {
  const rt = useTranslations('runtime');
  emptyDescription ??= rt('no_data_497c8569');
  loadingDescription ??= rt('loading_d04fcbda');

  /** 悬停状态 */
  const [hoveredItem, setHoveredItem] = useState<T | null>(null);
  const [selectedItem, setSelectedItem] = useState<T | null>(null);
  const [editData, setEditData] = useState<Partial<T>>({});
  const [saving, setSaving] = useState(false);
  const [deletingItem, setDeletingItem] = useState<T | null>(null);

  /** 悬停处理 */
  const handleHover = (item: T | null) => {
    setHoveredItem(item);
  };

  /** 选择处理 */
  const handleSelect = (item: T) => {
    const itemId = getId(item);
    const selectedId = selectedItem ? getId(selectedItem) : null;

    if (itemId === selectedId) {
      setSelectedItem(null);
      setEditData({});
    } else {
      setSelectedItem(item);
      setEditData(getInitialEditData(item));
    }
    setHoveredItem(null);
  };

  /** 编辑数据处理 */
  const handleEditDataChange = (field: keyof T, value: T[keyof T]) => {
    setEditData((prev) => ({
      ...prev,
      [field]: value,
    }));
  };

  /** 保存处理 */
  const handleSave = async () => {
    if (!selectedItem) return;

    try {
      setSaving(true);
      await onSave(selectedItem, editData);
      toast.success(rt('saved_e05ddf99'));
    } catch (error) {
      toast.error(rt('save_failed_6309a3bb'), {
        description:
          error instanceof Error ? error.message : rt('unknown_error_13a46616'),
      });
    } finally {
      setSaving(false);
    }
  };

  /** 删除处理 */
  const handleDeleteClick = (item: T) => {
    setDeletingItem(item);
  };

  const handleConfirmDelete = async () => {
    if (!deletingItem || !onDelete) return;
    try {
      await onDelete(deletingItem);
      toast.success(rt('deleted_5223f91b'));
      setDeletingItem(null);
      // 如果删除的是当前选中的项，清除选中状态
      if (selectedItem && getId(selectedItem) === getId(deletingItem)) {
        setSelectedItem(null);
        setEditData({});
      }
    } catch (error) {
      toast.error(rt('delete_failed_c228558c'), {
        description:
          error instanceof Error ? error.message : rt('unknown_error_13a46616'),
      });
    }
  };

  /** 渲染内容 */
  const renderContent = () => {
    if (loading && (!data || data.length === 0)) {
      return (
        <LoadingStateWithBorder
          icon={ListRestart}
          description={loadingDescription}
        />
      );
    }

    if (error) {
      return (
        <div className='p-8 border border-dashed rounded-lg'>
          <ErrorInline
            error={error}
            onRetry={onReload}
            className='justify-center'
          />
        </div>
      );
    }

    if (!data || data.length === 0) {
      return (
        <EmptyStateWithBorder icon={emptyIcon} description={emptyDescription} />
      );
    }

    return (
      <ManageTable
        data={data}
        columns={columns}
        selected={selectedItem}
        hovered={hoveredItem}
        onSelect={handleSelect}
        onHover={handleHover}
        onDelete={onDelete ? handleDeleteClick : undefined}
        getId={getId}
      />
    );
  };

  return (
    <PageContainer className='space-y-6'>
      <PageHeader icon={Icon} title={title} actions={headerExtra} />

      <div className='space-y-6'>
        <div>
          <div className='mb-4'>
            <div className='font-semibold'>
              {rt('configuration_list_53052147')}
            </div>
          </div>
          {renderContent()}
        </div>

        <div>
          {renderDetail({
            selected: selectedItem,
            hovered: hoveredItem,
            editData,
            onEditDataChange: handleEditDataChange,
            onSave: handleSave,
            saving,
          })}
        </div>
      </div>

      <ConfirmDialog
        open={Boolean(deletingItem)}
        onOpenChange={(open) => !open && setDeletingItem(null)}
        title={rt('confirm_delete_2d61cf17')}
        description={rt('this_cannot_be_undone_this_will_permanently_8c896756')}
        cancelLabel={rt('cancel_2cd0f3be')}
        confirmLabel={rt('confirm_delete_a3ea3c17')}
        tone='destructive'
        onConfirm={handleConfirmDelete}
      />
    </PageContainer>
  );
}

/** 详情面板 props */
interface ManageDetailPanelProps {
  title?: string;
  isEmpty: boolean;
  emptyDescription?: string;
  onSave?: () => void;
  saving?: boolean;
  children: React.ReactNode;
}

/** 详情面板 */
export function ManageDetailPanel({
  title = undefined,
  isEmpty,
  emptyDescription = undefined,
  onSave,
  saving = false,
  children,
}: ManageDetailPanelProps) {
  const rt = useTranslations('runtime');
  title ??= rt('configuration_info_7f69a860');
  emptyDescription ??= rt('select_a_configuration_to_view_details_ec4949ab');

  if (isEmpty) {
    return (
      <div className='space-y-4'>
        <div className='font-semibold mb-4'>{title}</div>
        <EmptyStateWithBorder icon={Layers} description={emptyDescription} />
      </div>
    );
  }

  return (
    <div className='space-y-4 sticky top-6'>
      <div>
        <div className='flex items-center justify-between mb-4'>
          <div className='font-semibold'>{title}</div>
          {onSave && (
            <Button
              onClick={onSave}
              disabled={saving}
              size='sm'
              className='px-3 h-7 text-xs'
            >
              {saving ? (
                <>
                  <Spinner /> {rt('updating_e1d9dd03')}
                </>
              ) : (
                rt('update_3055a035')
              )}
            </Button>
          )}
        </div>
        {children}
      </div>
    </div>
  );
}

/** 表格面板 */
export function ManageTable<T>({
  data,
  columns,
  selected,
  hovered,
  onSelect,
  onHover,
  onDelete,
  getId,
}: {
  data: T[];
  columns: {
    header: string;
    cell: (item: T) => React.ReactNode;
    width?: string;
    align?: 'left' | 'center' | 'right';
    className?: string;
  }[];
  selected: T | null;
  hovered: T | null;
  onSelect: (item: T) => void;
  onHover: (item: T | null) => void;
  onDelete?: (item: T) => void;
  getId: (item: T) => string | number;
}) {
  const rt = useTranslations('runtime');
  const tc = useTranslations('common');

  return (
    <div className='border border-dashed shadow-none rounded-lg overflow-hidden'>
      <ScrollArea className='w-full'>
        <div className='relative w-full'>
          <table className='w-full caption-bottom text-sm'>
            <TableHeader>
              <TableRow className='border-b border-dashed'>
                {columns.map((col, index) => (
                  <TableHead
                    key={index}
                    className={`whitespace-nowrap ${col.align === 'center' ? 'text-center' : col.align === 'right' ? 'text-right' : ''} ${col.className || ''}`}
                    style={col.width ? { width: col.width } : undefined}
                  >
                    {col.header}
                  </TableHead>
                ))}
                {onDelete && (
                  <TableHead className='whitespace-nowrap text-center w-[120px]'>
                    {rt('actions_ed31fbb4')}
                  </TableHead>
                )}
              </TableRow>
            </TableHeader>
            <TableBody className='animate-in fade-in duration-200'>
              {data.map((item) => {
                const id = getId(item);
                const isSelected = selected && getId(selected) === id;
                const isHovered = hovered && getId(hovered) === id;

                return (
                  <TableRow
                    key={id}
                    className={`border-b border-dashed cursor-pointer transition-colors ${
                      isSelected
                        ? 'bg-primary/5 hover:bg-primary/10'
                        : isHovered
                          ? 'bg-muted/50 hover:bg-muted/50'
                          : 'hover:bg-muted/30'
                    }`}
                    onMouseEnter={() => onHover(item)}
                    onMouseLeave={() => onHover(null)}
                    onClick={() => onSelect(item)}
                  >
                    {columns.map((col, index) => (
                      <TableCell
                        key={index}
                        className={`text-xs py-1 ${col.align === 'center' ? 'text-center' : col.align === 'right' ? 'text-right' : ''} ${col.className || ''}`}
                      >
                        {col.cell(item)}
                      </TableCell>
                    ))}
                    {onDelete && (
                      <TableCell
                        className='text-xs py-1 text-center'
                        onClick={(e) => e.stopPropagation()}
                      >
                        <ListActions>
                          <ListActionButton
                            icon={Trash2}
                            label={tc('delete')}
                            tone='destructive'
                            onClick={() => onDelete(item)}
                          />
                        </ListActions>
                      </TableCell>
                    )}
                  </TableRow>
                );
              })}
            </TableBody>
          </table>
        </div>
        <ScrollBar orientation='horizontal' />
      </ScrollArea>
    </div>
  );
}
