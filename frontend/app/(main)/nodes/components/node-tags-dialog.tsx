'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ChevronDown, Pencil, Plus, Tags, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  SearchInput,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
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
import {
  NodeTagService,
  nodeTagQueryKey,
  type NodeTagItem,
  type NodeTagKind,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import { getErrorMessage } from './node-utils';

const TAG_COLORS: Record<string, string> = {
  blue: 'bg-blue-500',
  emerald: 'bg-emerald-500',
  amber: 'bg-amber-500',
  rose: 'bg-rose-500',
  violet: 'bg-violet-500',
  cyan: 'bg-cyan-500',
  indigo: 'bg-indigo-500',
  orange: 'bg-orange-500',
  teal: 'bg-teal-500',
  slate: 'bg-slate-500',
};

const newTag = {
  id: 0,
  name: '',
  slug: null as string | null,
  kind: 'ordinary' as NodeTagKind,
  color: 'blue',
  weight: '1',
  description: '',
};

export function NodeTagsDialog() {
  const t = useTranslations('nodes.tags');
  const common = useTranslations('common');
  const nodes = useTranslations('nodes');
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<typeof newTag | null>(null);
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('all');
  const [deleteTarget, setDeleteTarget] = useState<NodeTagItem | null>(null);
  const nameInput = useRef<HTMLInputElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const editingForm = draft !== null;

  useEffect(() => {
    if (!open || deleteTarget) return;
    (editingForm ? nameInput : searchInput).current?.focus();
  }, [open, editingForm, deleteTarget]);

  const tagsQuery = useQuery({
    queryKey: nodeTagQueryKey,
    queryFn: () => NodeTagService.list(),
    enabled: open,
  });
  const tags = tagsQuery.data ?? [];
  const term = search.trim().toLowerCase();
  const matches = tags.filter(
    (tag) =>
      (filter === 'all' || (tag.kind ?? 'ordinary') === filter) &&
      [tag.name, tag.slug, tag.description].some((value) =>
        value?.toLowerCase().includes(term),
      ),
  );
  const slug =
    draft?.slug ??
    draft?.name
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 64)
      .replace(/-+$/g, '') ??
    '';

  const invalidateTags = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: nodeTagQueryKey }),
      queryClient.invalidateQueries({ queryKey: ['openflare', 'nodes'] }),
    ]);

  const saveMutation = useMutation({
    mutationFn: (form: typeof newTag) => {
      const payload = {
        name: form.name.trim(),
        slug: form.slug?.trim().toLowerCase() ?? '',
        color: form.color,
        kind: form.kind,
        description: form.description.trim(),
        default_weight:
          form.kind === 'ordinary' && form.weight ? Number(form.weight) : 1,
      };
      return form.id
        ? NodeTagService.update(form.id, payload)
        : NodeTagService.create(payload);
    },
    onSuccess: async (_, form) => {
      await invalidateTags();
      if (!form.id) {
        setSearch('');
        setFilter((value) => (value === 'all' ? value : form.kind));
      }
      setDraft(null);
      toast.success(form.id ? t('updated') : t('created'));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: number) => NodeTagService.deleteById(id),
    onSuccess: async () => {
      await invalidateTags();
      setDeleteTarget(null);
      toast.success(t('deleted'));
    },
  });

  const startEdit = (item: NodeTagItem) => {
    saveMutation.reset();
    setDraft({
      id: item.id,
      name: item.name,
      slug: item.slug,
      kind: item.kind ?? 'ordinary',
      color: item.color || 'blue',
      weight: String(item.default_weight ?? 1),
      description: item.description ?? '',
    });
  };

  const clearFilters = () => {
    setSearch('');
    setFilter('all');
  };

  const openChanged = (nextOpen: boolean) => {
    if (!nextOpen && saveMutation.isPending) return;
    if (!nextOpen) {
      setDraft(null);
      clearFilters();
    }
    setOpen(nextOpen);
  };

  return (
    <>
      <Dialog open={open && !deleteTarget} onOpenChange={openChanged}>
        <DialogTrigger asChild>
          <Button variant='outline' size='sm'>
            <Tags data-icon='inline-start' />
            {nodes('manageTags')}
          </Button>
        </DialogTrigger>
        <DialogContent
          className='max-h-[90dvh] min-w-0 gap-4 overflow-y-auto p-4 sm:max-w-xl sm:p-6'
          onInteractOutside={(event) => {
            if (draft) event.preventDefault();
          }}
          onCloseAutoFocus={(event) => {
            if (deleteTarget) event.preventDefault();
          }}
        >
          <DialogHeader className='text-left'>
            <DialogTitle className='flex items-center gap-2 pr-6'>
              <Tags
                className='size-4 shrink-0 text-primary'
                aria-hidden='true'
              />
              {draft
                ? t(draft.id ? 'editHeading' : 'createHeading')
                : t('title')}
            </DialogTitle>
            <DialogDescription>
              {draft
                ? t(draft.kind === 'region' ? 'regionHint' : 'ordinaryHint')
                : t('description')}
            </DialogDescription>
          </DialogHeader>
          {draft ? (
            <form
              className='flex min-w-0 flex-col gap-4'
              onSubmit={(event) => {
                event.preventDefault();
                saveMutation.mutate({ ...draft, slug });
              }}
            >
              <fieldset
                disabled={saveMutation.isPending}
                className='grid gap-3'
              >
                <div className='grid gap-1.5'>
                  <Label htmlFor='node-tag-kind'>{t('kind')}</Label>
                  <Select
                    value={draft.kind}
                    disabled={Boolean(draft.id) || saveMutation.isPending}
                    onValueChange={(kind: NodeTagKind) =>
                      setDraft({ ...draft, kind })
                    }
                  >
                    <SelectTrigger id='node-tag-kind' className='w-full'>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value='ordinary'>
                        {t('kinds.ordinary')}
                      </SelectItem>
                      <SelectItem value='region'>
                        {t('kinds.region')}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className='grid items-start gap-3 sm:grid-cols-2'>
                  <div className='grid gap-1.5'>
                    <Label htmlFor='node-tag-name'>{t('name')}</Label>
                    <Input
                      ref={nameInput}
                      id='node-tag-name'
                      required
                      value={draft.name}
                      placeholder={t('namePlaceholder')}
                      onChange={(event) =>
                        setDraft({ ...draft, name: event.target.value })
                      }
                    />
                  </div>
                  <div className='grid gap-1.5'>
                    <Label htmlFor='node-tag-slug'>{t('slug')}</Label>
                    <Input
                      id='node-tag-slug'
                      required
                      maxLength={64}
                      aria-describedby='node-tag-slug-hint'
                      value={slug}
                      placeholder={t('slugPlaceholder')}
                      onChange={(event) =>
                        setDraft({ ...draft, slug: event.target.value })
                      }
                    />
                    <p
                      id='node-tag-slug-hint'
                      className='text-xs text-muted-foreground'
                    >
                      {t('slugHint')}
                    </p>
                  </div>
                </div>
                <details className='group rounded-md border border-dashed'>
                  <summary className='flex min-h-9 cursor-pointer list-none items-center gap-2 px-3 text-sm font-medium [&::-webkit-details-marker]:hidden'>
                    <ChevronDown
                      className='size-4 text-muted-foreground transition-transform group-open:rotate-180'
                      aria-hidden='true'
                    />
                    {t('options')}
                  </summary>
                  <div className='grid gap-3 px-3 pb-3 sm:grid-cols-2'>
                    <div className='grid gap-1.5'>
                      <Label htmlFor='node-tag-color'>{t('color')}</Label>
                      <Select
                        value={draft.color}
                        disabled={saveMutation.isPending}
                        onValueChange={(color) => setDraft({ ...draft, color })}
                      >
                        <SelectTrigger id='node-tag-color' className='w-full'>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {[
                            ...new Set([
                              ...Object.keys(TAG_COLORS),
                              draft.color,
                            ]),
                          ].map((color) => (
                            <SelectItem key={color} value={color}>
                              <span className='inline-flex items-center gap-2'>
                                <span
                                  aria-hidden='true'
                                  className={cn(
                                    'size-2 rounded-full',
                                    TAG_COLORS[color] ?? 'bg-muted-foreground',
                                  )}
                                />
                                {color}
                              </span>
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                    {draft.kind === 'ordinary' && (
                      <div className='grid gap-1.5'>
                        <Label htmlFor='node-tag-weight'>
                          {t('defaultWeight')}
                        </Label>
                        <Input
                          id='node-tag-weight'
                          type='number'
                          step='any'
                          min='0.01'
                          max='100'
                          value={draft.weight}
                          onInvalid={(event) => {
                            const options =
                              event.currentTarget.closest('details');
                            if (options) options.open = true;
                          }}
                          onChange={(event) =>
                            setDraft({ ...draft, weight: event.target.value })
                          }
                        />
                      </div>
                    )}
                    <div className='grid gap-1.5 sm:col-span-2'>
                      <Label htmlFor='node-tag-desc'>{t('descLabel')}</Label>
                      <Input
                        id='node-tag-desc'
                        value={draft.description}
                        placeholder={t('descPlaceholder')}
                        onChange={(event) =>
                          setDraft({
                            ...draft,
                            description: event.target.value,
                          })
                        }
                      />
                    </div>
                  </div>
                </details>
              </fieldset>
              {saveMutation.isError && (
                <ErrorInline
                  message={getErrorMessage(saveMutation.error, t('saveFailed'))}
                />
              )}
              <DialogFooter>
                <Button
                  type='button'
                  variant='outline'
                  disabled={saveMutation.isPending}
                  onClick={() => setDraft(null)}
                >
                  {common('cancel')}
                </Button>
                <Button type='submit' disabled={saveMutation.isPending}>
                  {draft.id ? t('saveEdit') : t('createHeading')}
                </Button>
              </DialogFooter>
            </form>
          ) : (
            <>
              <div className='flex flex-wrap items-center gap-2'>
                <SearchInput
                  ref={searchInput}
                  aria-label={t('search')}
                  placeholder={t('search')}
                  value={search}
                  onValueChange={setSearch}
                  containerClassName='basis-full sm:flex-1 sm:basis-40'
                />
                <Select value={filter} onValueChange={setFilter}>
                  <SelectTrigger aria-label={t('kind')}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value='all'>{t('allKinds')}</SelectItem>
                    <SelectItem value='ordinary'>
                      {t('kinds.ordinary')}
                    </SelectItem>
                    <SelectItem value='region'>{t('kinds.region')}</SelectItem>
                  </SelectContent>
                </Select>
                <Button
                  size='sm'
                  className='ml-auto'
                  onClick={() => {
                    saveMutation.reset();
                    setDraft(
                      filter === 'region'
                        ? { ...newTag, kind: 'region' }
                        : newTag,
                    );
                  }}
                >
                  <Plus data-icon='inline-start' />
                  {t('createHeading')}
                </Button>
              </div>
              {tagsQuery.isLoading ? (
                <LoadingStateWithBorder
                  icon={Tags}
                  description={t('loading')}
                />
              ) : tagsQuery.isError ? (
                <ErrorInline
                  message={getErrorMessage(tagsQuery.error, t('loadFailed'))}
                  onRetry={() => void tagsQuery.refetch()}
                />
              ) : matches.length ? (
                <DataTableFrame>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead className='w-full'>{t('name')}</TableHead>
                        <TableHead>{t('kind')}</TableHead>
                        <TableHead className='text-right'>
                          {t('defaultWeight')}
                        </TableHead>
                        <TableHead>
                          <span className='sr-only'>{t('actions')}</span>
                        </TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {matches.map((item) => (
                        <TableRow key={item.id}>
                          <TableCell className='max-w-0 whitespace-normal'>
                            <p className='flex items-start gap-2 font-medium wrap-anywhere'>
                              <span
                                aria-hidden='true'
                                title={item.color}
                                className={cn(
                                  'mt-1.5 size-2 shrink-0 rounded-full',
                                  TAG_COLORS[item.color] ??
                                    'bg-muted-foreground',
                                )}
                              />
                              {item.name}
                            </p>
                            <p className='font-mono text-xs wrap-anywhere text-muted-foreground'>
                              {item.slug}
                            </p>
                            {item.description && (
                              <p
                                className='truncate text-xs text-muted-foreground'
                                title={item.description}
                              >
                                {item.description}
                              </p>
                            )}
                          </TableCell>
                          <TableCell>
                            <Badge
                              variant={
                                item.kind === 'region' ? 'info' : 'outline'
                              }
                            >
                              {t(`kinds.${item.kind ?? 'ordinary'}`)}
                            </Badge>
                          </TableCell>
                          <TableCell className='text-right tabular-nums'>
                            {item.kind === 'region'
                              ? '—'
                              : `${item.default_weight.toFixed(2)}×`}
                          </TableCell>
                          <TableCell>
                            <ListActions>
                              <ListActionButton
                                icon={Pencil}
                                label={t('edit')}
                                onClick={() => startEdit(item)}
                              />
                              <ListActionButton
                                icon={Trash2}
                                label={t('delete')}
                                tone='destructive'
                                onClick={() => {
                                  deleteMutation.reset();
                                  setDeleteTarget(item);
                                }}
                              />
                            </ListActions>
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </DataTableFrame>
              ) : (
                <EmptyStateWithBorder
                  compact
                  icon={Tags}
                  description={t(tags.length ? 'emptyFilter' : 'empty')}
                  action={
                    tags.length ? (
                      <Button
                        variant='outline'
                        size='sm'
                        onClick={clearFilters}
                      >
                        {t('clearFilters')}
                      </Button>
                    ) : undefined
                  }
                />
              )}
            </>
          )}
        </DialogContent>
      </Dialog>

      {deleteTarget && (
        <ConfirmDialog
          open
          onOpenChange={(nextOpen) => {
            if (!nextOpen && !deleteMutation.isPending) setDeleteTarget(null);
          }}
          title={t('deleteTitle')}
          description={t('deleteDesc', { name: deleteTarget.name })}
          confirmLabel={t('confirmDelete')}
          loading={deleteMutation.isPending}
          onConfirm={() => deleteMutation.mutate(deleteTarget.id)}
        >
          {deleteMutation.isError && (
            <ErrorInline
              message={getErrorMessage(deleteMutation.error, t('deleteFailed'))}
            />
          )}
        </ConfirmDialog>
      )}
    </>
  );
}
