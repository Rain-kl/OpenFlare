import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { describe, expect, it, vi } from 'vitest';

import {
  EmptyInline,
  EmptyStateWithBorder,
  ErrorDisplay,
  ErrorInline,
  LoadingStateWithBorder,
} from '@/components/common';

const messages = {
  runtime: {
    no_data_497c8569: 'No data available',
    loading_d04fcbda: 'Loading',
    fetching_data_9ac5e428: 'Fetching data',
    load_failed_d1d04482: 'Load failed',
    retry_b8784c8d: 'Retry',
    an_unknown_error_occurred_please_try_again_79a9f98a: 'Unknown error',
    unknown_error_e83a8ca8: 'Unknown error',
    view_error_details_9e7e4e37: 'Details',
  },
};

describe('Unified state feedback components', () => {
  it('renders bordered empty and loading states with default i18n copy', () => {
    render(
      <NextIntlClientProvider locale='en' messages={messages}>
        <EmptyStateWithBorder
          title='Empty list'
          description='Try adding one.'
        />
        <EmptyInline />
        <LoadingStateWithBorder />
      </NextIntlClientProvider>,
    );

    expect(screen.getByText('Empty list')).toBeInTheDocument();
    expect(screen.getByText('No data available')).toBeInTheDocument();
    expect(screen.getByText('Loading')).toBeInTheDocument();
  });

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
