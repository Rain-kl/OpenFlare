import { Check, ChevronsUpDown } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  Command,
  CommandEmpty,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';

export function CertificateDomainPicker({
  id,
  domain,
  domains,
  disabled,
  onSelect,
}: {
  id: string;
  domain: string;
  domains: string[];
  disabled: boolean;
  onSelect: (domain: string) => void;
}) {
  const t = useTranslations('certificates');
  const [open, setOpen] = useState(false);

  return (
    <Popover open={open && !disabled} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type='button'
          variant='outline'
          disabled={disabled}
          aria-labelledby={`${id}-label ${id}-value`}
          className='w-full justify-between'
          title={domain || undefined}
        >
          <span id={`${id}-value`} className='truncate'>
            {domain || t('selectDnsDomain')}
          </span>
          <ChevronsUpDown aria-hidden='true' className='size-4 shrink-0' />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align='start'
        aria-label={t('dnsDomain')}
        className='w-[var(--radix-popover-trigger-width)] p-0'
      >
        <Command label={t('searchDnsDomains')}>
          <CommandInput placeholder={t('searchDnsDomains')} />
          <CommandList className='max-h-56'>
            <CommandEmpty>{t('noMatchingDnsDomains')}</CommandEmpty>
            {domains.map((name) => (
              <CommandItem
                key={name}
                value={name}
                onSelect={() => {
                  onSelect(name);
                  setOpen(false);
                }}
              >
                <span className='min-w-0 flex-1 [overflow-wrap:anywhere]'>
                  {name}
                </span>
                {name === domain && (
                  <Check aria-hidden='true' className='shrink-0' />
                )}
              </CommandItem>
            ))}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
