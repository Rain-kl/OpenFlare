import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { describe, expect, it, vi } from 'vitest';

import { ErrorDisplay, ErrorInline } from '@/components/common';

const messages = {
  runtime: {
    retry_b8784c8d: 'Retry',
  },
};

describe('Unified state feedback components', () => {
  it('renders inline and display error states and fires retry callbacks', async () => {
    const user = userEvent.setup();
    const onInlineRetry = vi.fn();
    const onDisplayRetry = vi.fn();

    render(
      <NextIntlClientProvider locale='en' messages={messages}>
        <ErrorInline message='Request timed out' onRetry={onInlineRetry} />
        <ErrorDisplay
          title='Service unavailable'
          message='Backend unreachable'
          onRetry={onDisplayRetry}
        />
      </NextIntlClientProvider>,
    );

    expect(screen.getByRole('alert')).toHaveTextContent('Request timed out');
    const retryButtons = screen.getAllByRole('button', { name: 'Retry' });
    await user.click(retryButtons[0]);
    await user.click(retryButtons[1]);

    expect(onInlineRetry).toHaveBeenCalledTimes(1);
    expect(onDisplayRetry).toHaveBeenCalledTimes(1);
  });
});
