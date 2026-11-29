'use client';

import * as React from 'react';
import { Check, Copy } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';

interface CodeBlockProps extends React.HTMLAttributes<HTMLDivElement> {
  code: string;
  language?: string;
  showLineNumbers?: boolean;
  copyLabel?: string;
}

export function CodeBlock({
  code,
  language = 'bash',
  copyLabel,
  className,
  ...props
}: CodeBlockProps) {
  const t = useTranslations('docs');
  const [hasCopied, setHasCopied] = React.useState(false);
  const timerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null);

  React.useEffect(() => {
    return () => {
      if (timerRef.current) {
        clearTimeout(timerRef.current);
      }
    };
  }, []);

  const onCopy = async () => {
    try {
      if (!navigator.clipboard?.writeText) {
        return;
      }
      await navigator.clipboard.writeText(code);
      setHasCopied(true);
      if (timerRef.current) {
        clearTimeout(timerRef.current);
      }
      timerRef.current = setTimeout(() => setHasCopied(false), 2000);
    } catch {
      // Clipboard API may reject in non-secure contexts or denied permissions.
    }
  };

  return (
    <div
      className={cn(
        'relative my-4 overflow-hidden rounded-xl border border-dashed bg-muted/40',
        className,
      )}
      {...props}
    >
      <div className='flex items-center justify-between border-b border-dashed bg-muted/60 px-4 py-2'>
        <span className='font-mono text-[11px] uppercase tracking-wider text-muted-foreground'>
          {language}
        </span>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          onClick={onCopy}
          aria-label={copyLabel ?? t('copied')}
          className='size-7 text-muted-foreground hover:text-foreground'
        >
          {hasCopied ? (
            <Check className='size-3.5 text-success' />
          ) : (
            <Copy className='size-3.5' />
          )}
        </Button>
      </div>
      <div className='overflow-x-auto bg-transparent p-4'>
        <pre className='m-0 whitespace-pre-wrap break-all border-0 bg-transparent p-0 font-mono text-xs leading-relaxed text-foreground shadow-none'>
          <code
            className={cn(
              'm-0 border-0 bg-transparent p-0 font-mono shadow-none',
              language && `language-${language}`,
            )}
          >
            {code}
          </code>
        </pre>
      </div>
    </div>
  );
}
