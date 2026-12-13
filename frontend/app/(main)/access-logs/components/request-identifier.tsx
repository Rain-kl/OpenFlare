'use client';
import { Copy } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { copyTextToClipboard } from '@/lib/utils';

export function RequestIdentifier({ value }: { value: string }) {
  const t = useTranslations('requestDesk');
  return (
    <div className='inline-flex min-w-0 items-center gap-1'>
      <code className='text-xs break-all'>{value}</code>
      <Button
        size='icon'
        variant='ghost'
        className='size-6 shrink-0'
        aria-label={t('copy')}
        onClick={async () => {
          if (await copyTextToClipboard(value)) toast.success(t('copied'));
          else toast.error(t('copyFailed'));
        }}
      >
        <Copy className='size-3' />
      </Button>
    </div>
  );
}
