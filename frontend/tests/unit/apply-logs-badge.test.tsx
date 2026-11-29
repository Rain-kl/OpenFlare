import { render, screen } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { describe, expect, it } from 'vitest';

import { ApplyResultBadge } from '@/app/(main)/apply-logs/components/apply-result-badge';
import en from '@/messages/en.json';

describe('ApplyResultBadge', () => {
  it('renders semantic status tones with dot indicator and without literal colors', () => {
    const { container } = render(
      <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
        <div>
          <ApplyResultBadge result='success' />
          <ApplyResultBadge result='warning' />
          <ApplyResultBadge result='error' />
        </div>
      </NextIntlClientProvider>,
    );

    expect(screen.getByText(en.applyLogs.success)).toBeInTheDocument();
    expect(screen.getByText(en.applyLogs.warning)).toBeInTheDocument();
    expect(screen.getByText(en.applyLogs.failed)).toBeInTheDocument();
    expect(container.innerHTML).not.toContain('emerald-');
    expect(container.innerHTML).not.toContain('amber-');
    expect(container.innerHTML).toContain('bg-success');
    expect(container.innerHTML).toContain('bg-warning');
    expect(container.innerHTML).toContain('bg-destructive');
  });
});
