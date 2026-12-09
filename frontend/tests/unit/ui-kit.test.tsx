import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { ConfirmDialog, SearchInput } from '@/components/common';
import { CodeBlock } from '@/components/ui/code-block';

const messages = {
  common: {
    close: 'Close',
    cancel: 'Cancel',
    delete: 'Delete',
  },
  docs: {
    copied: 'Copied',
  },
};

function renderWithIntl(ui: ReactNode) {
  return render(
    <NextIntlClientProvider locale='en' messages={messages}>
      {ui}
    </NextIntlClientProvider>,
  );
}

describe('Project UI component library', () => {
  it('updates and clears SearchInput value through user interaction', async () => {
    const user = userEvent.setup();
    const onValueChange = vi.fn();
    const onClear = vi.fn();

    const { rerender } = renderWithIntl(
      <SearchInput
        value=''
        onValueChange={onValueChange}
        onClear={onClear}
        placeholder='Filter items'
      />,
    );

    const input = screen.getByPlaceholderText('Filter items');
    await user.type(input, 'edge');
    expect(onValueChange).toHaveBeenCalled();
    expect(
      screen.queryByRole('button', { name: 'Close' }),
    ).not.toBeInTheDocument();

    rerender(
      <NextIntlClientProvider locale='en' messages={messages}>
        <SearchInput
          value='edge'
          onValueChange={onValueChange}
          onClear={onClear}
          placeholder='Filter items'
        />
      </NextIntlClientProvider>,
    );

    await user.click(screen.getByRole('button', { name: 'Close' }));
    expect(onValueChange).toHaveBeenLastCalledWith('');
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it('handles ConfirmDialog confirmation and loading state', async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    const onOpenChange = vi.fn();

    const { rerender } = renderWithIntl(
      <ConfirmDialog
        open
        onOpenChange={onOpenChange}
        title='Delete certificate?'
        description='This action cannot be undone.'
        onConfirm={onConfirm}
      />,
    );

    await user.click(screen.getByRole('button', { name: 'Delete' }));
    expect(onConfirm).toHaveBeenCalledTimes(1);

    rerender(
      <NextIntlClientProvider locale='en' messages={messages}>
        <ConfirmDialog
          open
          loading
          onOpenChange={onOpenChange}
          title='Delete certificate?'
          onConfirm={onConfirm}
        />
      </NextIntlClientProvider>,
    );

    expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled();
  });

  it('copies CodeBlock contents safely without throwing when clipboard fails', async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockRejectedValue(new Error('denied'));
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    renderWithIntl(<CodeBlock code='pnpm test' language='bash' />);

    await user.click(screen.getByRole('button', { name: 'Copied' }));
    expect(writeText).toHaveBeenCalledWith('pnpm test');
  });
});
