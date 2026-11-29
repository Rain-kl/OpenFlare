import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { LegalPageLayout } from '@/components/docs/legal-page-layout';
import { buildDocsMarkdown } from '@/components/docs/markdown-export';
import { copyTextToClipboard } from '@/lib/utils';

const messages = {
  runtime: {
    back_to_home_d66f4359: 'Back to Home',
    sections_fcb2696e: 'sections',
    last_updated_a83cd480: 'Last updated: ',
    last_updated_value0_87a896df: 'Last updated: {value0}',
    copied_8f6f8d97: 'Copied',
    copy_markdown_f9c71ee4: 'Copy Markdown',
    table_of_contents_52daa71e: 'Table of Contents',
    questions_about_this_content_feb7d44a: 'Questions about this content?',
    contact_support_4cac90c8: 'Contact Support',
  },
};

describe('F08 docs layout and Markdown export', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('serializes documentation sections, lists, and tables into clean Markdown', () => {
    const root = document.createElement('div');
    root.innerHTML = `
      <div data-docs-description>Overview with <code>inline</code> and <a href="/docs">link</a>.</div>
      <div data-docs-section>
        <h2>1. Authentication</h2>
        <div data-docs-content>
          <p>Use <strong>Bearer</strong> tokens.</p>
          <ul>
            <li>Header: <code>Authorization</code></li>
            <li>Scheme: <em>Bearer</em></li>
          </ul>
          <table>
            <tr><th>Field</th><th>Type</th></tr>
            <tr><td>data</td><td>object</td></tr>
          </table>
        </div>
      </div>
    `;

    const md = buildDocsMarkdown({
      contentRoot: root,
      title: 'API Docs',
      lastUpdatedLabel: 'Last updated: 2026-06-07',
      hasDescription: true,
    });

    expect(md).toContain('# API Docs');
    expect(md).toContain('Overview with `inline` and [link](/docs).');
    expect(md).toContain('## 1. Authentication');
    expect(md).toContain('Use **Bearer** tokens.');
    expect(md).toContain('- Header: `Authorization`');
    expect(md).toContain('| Field | Type |\n| --- | --- |\n| data | object |');
  });

  it('copies Markdown in LegalPageLayout and safely handles clipboard errors', async () => {
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );

    const user = userEvent.setup();
    const writeText = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined);
    render(
      <NextIntlClientProvider locale='en' messages={messages}>
        <LegalPageLayout
          title='Privacy Policy'
          lastUpdated='2026-06-07'
          description={<span>Summary text</span>}
          sections={[
            {
              value: 'intro',
              title: '1. Introduction',
              content: <p>First section body.</p>,
            },
          ]}
        />
      </NextIntlClientProvider>,
    );

    await user.click(screen.getByRole('button', { name: 'Copy Markdown' }));
    expect(writeText).toHaveBeenCalledTimes(1);
    expect(writeText.mock.calls[0]?.[0]).toContain('# Privacy Policy');
    expect(await screen.findByText('Copied')).toBeInTheDocument();

    expect(await copyTextToClipboard('')).toBe(false);
  });
});
