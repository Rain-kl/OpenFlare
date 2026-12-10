import defaultMdxComponents from 'fumadocs-ui/mdx';
import type { MDXComponents } from 'mdx/types';
import type { ComponentPropsWithoutRef } from 'react';
import { Mermaid } from './mdx/mermaid';

function DocsTable({ className, ...props }: ComponentPropsWithoutRef<'table'>) {
  return (
    <div
      className="docs-table-wrap prose-no-margin my-5 w-full max-w-full min-w-0 overflow-x-auto rounded-lg border border-dashed border-fd-border bg-fd-card/40"
      tabIndex={0}
    >
      <table
        className={className ? `docs-table ${className}` : 'docs-table'}
        {...props}
      />
    </div>
  );
}

export function getMdxComponents(components?: MDXComponents) {
  return {
    ...defaultMdxComponents,
    table: DocsTable,
    Mermaid,
    ...components,
  } satisfies MDXComponents;
}
