'use client';

import * as React from 'react';
import { Check, Copy, Info, Loader2, Shield } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { Sensitive } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import type { CreateTokenResponse } from '@/lib/services/user';
import { copyTextToClipboard } from '@/lib/utils';

interface CreateTokenDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  isAdmin: boolean;
  isPending: boolean;
  onSubmit: (payload: { name: string; isAdmin: boolean }) => void;
}

export function CreateTokenDialog({
  open,
  onOpenChange,
  isAdmin,
  isPending,
  onSubmit,
}: CreateTokenDialogProps) {
  const tCommon = useTranslations('common');
  const ta = useTranslations('settings.accessToken');
  const [tokenName, setTokenName] = React.useState('');
  const [tokenIsAdmin, setTokenIsAdmin] = React.useState(false);

  const handleOpenChange = (nextOpen: boolean) => {
    if (!nextOpen) {
      setTokenName('');
      setTokenIsAdmin(false);
    }
    onOpenChange(nextOpen);
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = tokenName.trim();
    if (!trimmed) {
      toast.error(ta('nameRequired'));
      return;
    }
    onSubmit({ name: trimmed, isAdmin: tokenIsAdmin });
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className='sm:max-w-[425px]'>
        <form onSubmit={handleSubmit}>
          <DialogHeader>
            <DialogTitle className='text-base font-semibold'>
              {ta('generate')}
            </DialogTitle>
            <DialogDescription className='text-xs text-muted-foreground'>
              {ta('createDesc')}
            </DialogDescription>
          </DialogHeader>
          <div className='space-y-4 py-4'>
            <div className='space-y-2'>
              <Label htmlFor='token-name' className='text-xs font-semibold'>
                {ta('name')}
              </Label>
              <Input
                id='token-name'
                placeholder={ta('namePlaceholder')}
                value={tokenName}
                onChange={(e) => setTokenName(e.target.value)}
                disabled={isPending}
                className='rounded-xl border border-dashed focus:border-primary focus:ring-0 focus-visible:ring-0'
              />
            </div>
            {isAdmin ? (
              <div className='flex items-center justify-between rounded-xl border border-dashed bg-muted/5 p-3'>
                <div className='space-y-0.5'>
                  <Label
                    htmlFor='token-admin'
                    className='flex items-center gap-1.5 text-xs font-semibold'
                  >
                    <Shield className='size-3.5 text-destructive' />
                    {ta('adminPermission')}
                  </Label>
                  <p className='text-[11px] leading-normal text-muted-foreground'>
                    {ta('adminHint')}
                  </p>
                </div>
                <Switch
                  id='token-admin'
                  checked={tokenIsAdmin}
                  onCheckedChange={setTokenIsAdmin}
                  disabled={isPending}
                />
              </div>
            ) : null}
          </div>
          <DialogFooter className='gap-2'>
            <Button
              type='button'
              variant='dashed'
              onClick={() => handleOpenChange(false)}
              disabled={isPending}
              className='h-9 rounded-xl text-xs'
            >
              {tCommon('cancel')}
            </Button>
            <Button type='submit' disabled={isPending} variant='secondary'>
              {isPending ? (
                <>
                  <Loader2 className='mr-1.5 size-3.5 animate-spin' />
                  {ta('generating')}
                </>
              ) : (
                ta('generateAction')
              )}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

interface ViewTokenDialogProps {
  token: CreateTokenResponse | null;
  onClose: () => void;
}

export function ViewTokenDialog({ token, onClose }: ViewTokenDialogProps) {
  const ta = useTranslations('settings.accessToken');
  const [hasCopied, setHasCopied] = React.useState(false);
  const copyTimerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null);

  React.useEffect(() => {
    return () => {
      if (copyTimerRef.current) {
        clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const handleCopy = async (text: string) => {
    const copied = await copyTextToClipboard(text);
    if (!copied) {
      toast.error(ta('copyFailed'));
      return;
    }
    setHasCopied(true);
    toast.success(ta('copySuccess'));
    if (copyTimerRef.current) {
      clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = setTimeout(() => setHasCopied(false), 2000);
  };

  return (
    <Dialog open={Boolean(token)} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className='sm:max-w-[500px]'>
        <DialogHeader>
          <DialogTitle className='flex items-center gap-1.5 text-base font-bold text-foreground'>
            <Check className='size-5 rounded-full border border-success p-0.5 text-success' />
            {ta('readyTitle')}
          </DialogTitle>
        </DialogHeader>

        {token ? (
          <div className='space-y-4 py-2'>
            <div className='flex items-center gap-2 rounded-xl border border-dashed border-primary/30 bg-primary/5 p-3'>
              <Sensitive className='flex-1 break-all font-mono text-xs font-semibold leading-relaxed text-primary'>
                {token.token}
              </Sensitive>
              <Button
                type='button'
                size='icon'
                variant='dashed'
                aria-label={ta('copySuccess')}
                className='size-8 shrink-0 rounded-lg text-primary transition-colors hover:border-primary/30 hover:bg-primary/10'
                onClick={() => void handleCopy(token.token)}
              >
                {hasCopied ? (
                  <Check className='size-3.5 text-success' />
                ) : (
                  <Copy className='size-3.5' />
                )}
              </Button>
            </div>

            <div className='flex gap-3 rounded-xl border border-dashed border-destructive/30 bg-destructive/5 p-4 text-xs leading-relaxed text-destructive'>
              <Info className='mt-0.5 size-4 shrink-0' />
              <div className='space-y-1'>
                <span className='font-bold'>{ta('importantTitle')}</span>
                <p className='text-muted-foreground'>{ta('readyBody')}</p>
              </div>
            </div>
          </div>
        ) : null}

        <DialogFooter>
          <Button type='button' onClick={onClose} className='w-full rounded-xl'>
            {ta('savedConfirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
