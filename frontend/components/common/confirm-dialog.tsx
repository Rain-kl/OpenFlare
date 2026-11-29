'use client';

import type { ReactNode } from 'react';
import { useTranslations } from 'next-intl';

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { cn } from '@/lib/utils';

export interface ConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  description?: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: 'destructive' | 'default';
  loading?: boolean;
  disabled?: boolean;
  onConfirm: () => void | Promise<void>;
  children?: ReactNode;
}

/**
 * Controlled confirmation AlertDialog with built-in loading state and i18n defaults.
 */
export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel,
  cancelLabel,
  tone = 'destructive',
  loading = false,
  disabled = false,
  onConfirm,
  children,
}: ConfirmDialogProps) {
  const t = useTranslations('common');
  const resolvedConfirm =
    confirmLabel ?? (tone === 'destructive' ? t('delete') : t('confirm'));
  const resolvedCancel = cancelLabel ?? t('cancel');

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          {description ? (
            <AlertDialogDescription>{description}</AlertDialogDescription>
          ) : null}
        </AlertDialogHeader>
        {children}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={loading}>
            {resolvedCancel}
          </AlertDialogCancel>
          <AlertDialogAction
            disabled={loading || disabled}
            onClick={(event) => {
              event.preventDefault();
              void onConfirm();
            }}
            className={cn(
              buttonVariants({
                variant: tone === 'destructive' ? 'destructive' : 'default',
                size: 'sm',
              }),
              'text-xs',
            )}
          >
            {loading ? (
              <Spinner aria-hidden='true' data-icon='inline-start' />
            ) : null}
            {resolvedConfirm}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
