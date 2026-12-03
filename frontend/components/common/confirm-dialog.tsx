'use client';

import type { ReactElement, ReactNode } from 'react';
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
  AlertDialogTrigger,
} from '@/components/ui/alert-dialog';
import { Spinner } from '@/components/ui/spinner';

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
  trigger?: ReactElement;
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
  trigger,
}: ConfirmDialogProps) {
  const t = useTranslations('common');
  const resolvedConfirm =
    confirmLabel ?? (tone === 'destructive' ? t('delete') : t('confirm'));
  const resolvedCancel = cancelLabel ?? t('cancel');

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      {trigger && <AlertDialogTrigger asChild>{trigger}</AlertDialogTrigger>}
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
            variant={tone}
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
