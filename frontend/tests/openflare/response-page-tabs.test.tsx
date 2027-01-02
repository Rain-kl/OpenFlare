import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, describe, expect, it } from 'vitest';

import { ErrorPageTab } from '@/app/(main)/responses/components/error-page-tab';
import { OfflinePageTab } from '@/app/(main)/responses/components/offline-page-tab';
import {
  KEY_ENABLED,
  KEY_HTML,
  KEY_SW_ENABLED,
  KEY_SW_HTML,
} from '@/app/(main)/responses/components/shared';
import messages from '@/messages/zh-CN.json';

function withProviders(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return (
    <QueryClientProvider client={client}>
      <NextIntlClientProvider locale='zh-CN' messages={messages}>
        {ui}
      </NextIntlClientProvider>
    </QueryClientProvider>
  );
}

afterEach(() => {
  cleanup();
});

describe('ErrorPageTab and OfflinePageTab preview rendering', () => {
  it('renders saved error page HTML and enabled state on the very first render before effects', () => {
    const html = renderToStaticMarkup(
      withProviders(
        <ErrorPageTab
          optionMap={{
            [KEY_ENABLED]: 'false',
            [KEY_HTML]: '<h1>Custom 502</h1>',
          }}
        />,
      ),
    );
    expect(html).toContain('Custom 502');
    expect(html).toContain('aria-checked="false"');
  });

  it('renders saved offline page HTML and enabled state on the very first render before effects', () => {
    const html = renderToStaticMarkup(
      withProviders(
        <OfflinePageTab
          optionMap={{
            [KEY_SW_ENABLED]: 'true',
            [KEY_SW_HTML]: '<h1>Custom Offline</h1>',
          }}
        />,
      ),
    );
    expect(html).toContain('Custom Offline');
    expect(html).toContain('aria-checked="true"');
  });

  it('mounts a fresh iframe when error or offline preview HTML changes', () => {
    const { container, rerender } = render(
      withProviders(<ErrorPageTab optionMap={{ [KEY_HTML]: '<h1>V1</h1>' }} />),
    );
    const firstFrame = container.querySelector('iframe') as HTMLIFrameElement;
    expect(firstFrame.getAttribute('srcdoc')).toBe('<h1>V1</h1>');

    rerender(
      withProviders(<ErrorPageTab optionMap={{ [KEY_HTML]: '<h1>V2</h1>' }} />),
    );
    const secondFrame = container.querySelector('iframe') as HTMLIFrameElement;
    expect(secondFrame.getAttribute('srcdoc')).toBe('<h1>V2</h1>');
    expect(secondFrame).not.toBe(firstFrame);
  });
});
