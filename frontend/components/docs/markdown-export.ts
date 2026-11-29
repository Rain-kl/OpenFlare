function convertInlineNodes(nodes: ChildNode[]): string {
  return nodes
    .map((node) => {
      if (node.nodeType === Node.TEXT_NODE) {
        return node.textContent || '';
      }
      if (node.nodeType !== Node.ELEMENT_NODE) {
        return '';
      }
      const element = node as HTMLElement;
      const tagName = element.tagName.toLowerCase();
      if (tagName === 'code') {
        return `\`${element.textContent?.trim() || ''}\``;
      }
      if (tagName === 'strong' || tagName === 'b') {
        return `**${convertInlineNodes(Array.from(element.childNodes))}**`;
      }
      if (tagName === 'em' || tagName === 'i') {
        return `*${convertInlineNodes(Array.from(element.childNodes))}*`;
      }
      if (tagName === 'a') {
        const text =
          convertInlineNodes(Array.from(element.childNodes)) ||
          element.textContent ||
          '';
        const href = element.getAttribute('href') || '';
        return href ? `[${text}](${href})` : text;
      }
      if (tagName === 'br') {
        return '\n';
      }
      return convertInlineNodes(Array.from(element.childNodes));
    })
    .join('');
}

function convertList(
  list: HTMLOListElement | HTMLUListElement,
  indentLevel: number,
): string {
  const isOrdered = list.tagName.toLowerCase() === 'ol';
  const items = Array.from(list.children).filter(
    (child) => child.tagName.toLowerCase() === 'li',
  );
  return items
    .map((item, index) => {
      const prefix = isOrdered ? `${index + 1}. ` : '- ';
      const indent = '  '.repeat(indentLevel);
      const inlineNodes: ChildNode[] = [];
      const itemElement = item as HTMLElement;
      const nestedLists: HTMLElement[] = [];

      for (const child of Array.from(itemElement.childNodes)) {
        if (child.nodeType === Node.ELEMENT_NODE) {
          const childElement = child as HTMLElement;
          const childTag = childElement.tagName.toLowerCase();
          if (childTag === 'ul' || childTag === 'ol') {
            nestedLists.push(childElement);
            continue;
          }
        }
        inlineNodes.push(child);
      }

      const baseLine = `${indent}${prefix}${convertInlineNodes(inlineNodes).replace(/\s+/g, ' ').trim()}`;
      const nestedMarkdown = nestedLists.map((nested) =>
        convertList(
          nested as HTMLOListElement | HTMLUListElement,
          indentLevel + 1,
        ),
      );
      return [baseLine, ...nestedMarkdown].filter(Boolean).join('\n');
    })
    .join('\n');
}

function convertTable(table: HTMLTableElement): string {
  const rows = Array.from(table.querySelectorAll('tr')).map((row) =>
    Array.from(row.querySelectorAll('th,td')).map((cell) =>
      (cell.textContent || '').trim(),
    ),
  );
  if (!rows.length) return '';
  const header = rows[0];
  const body = rows.slice(1);
  const headerLine = `| ${header.join(' | ')} |`;
  const separatorLine = `| ${header.map(() => '---').join(' | ')} |`;
  const bodyLines = body.map((row) => `| ${row.join(' | ')} |`);
  return [headerLine, separatorLine, ...bodyLines].join('\n');
}

function convertBlockNode(node: HTMLElement, indentLevel: number): string {
  const tagName = node.tagName.toLowerCase();
  if (tagName === 'h3') return `### ${node.textContent?.trim() || ''}`;
  if (tagName === 'h4') return `#### ${node.textContent?.trim() || ''}`;
  if (tagName === 'p') {
    return convertInlineNodes(Array.from(node.childNodes)).trim();
  }
  if (tagName === 'ul' || tagName === 'ol') {
    return convertList(
      node as HTMLOListElement | HTMLUListElement,
      indentLevel,
    );
  }
  if (tagName === 'pre') {
    const code = node.textContent || '';
    return `\`\`\`\n${code.trim()}\n\`\`\``;
  }
  if (tagName === 'table') return convertTable(node as HTMLTableElement);
  if (tagName === 'div') {
    if (node.querySelector('table,ul,ol,pre')) {
      return Array.from(node.children)
        .map((child) => convertBlockNode(child as HTMLElement, indentLevel))
        .filter(Boolean)
        .join('\n\n');
    }
    return convertInlineNodes(Array.from(node.childNodes)).trim();
  }
  return convertInlineNodes(Array.from(node.childNodes)).trim();
}

export interface BuildDocsMarkdownOptions {
  contentRoot: HTMLElement;
  title: string;
  lastUpdatedLabel: string;
  hasDescription: boolean;
}

/**
 * Serializes rendered documentation sections inside a LegalPageLayout container to Markdown.
 */
export function buildDocsMarkdown({
  contentRoot,
  title,
  lastUpdatedLabel,
  hasDescription,
}: BuildDocsMarkdownOptions): string {
  const lines: string[] = [`# ${title}`, '', lastUpdatedLabel];

  if (hasDescription) {
    const descriptionElement = contentRoot.querySelector(
      '[data-docs-description]',
    );
    if (descriptionElement) {
      const descriptionText = convertInlineNodes(
        Array.from(descriptionElement.childNodes),
      ).trim();
      if (descriptionText) {
        lines.push('', descriptionText);
      }
    }
  }
  lines.push('');

  const sectionNodes = Array.from(
    contentRoot.querySelectorAll('[data-docs-section]'),
  ) as HTMLElement[];

  for (const section of sectionNodes) {
    const heading = section.querySelector('h2');
    if (heading?.textContent) {
      lines.push(`## ${heading.textContent.trim()}`, '');
    }
    const prose = section.querySelector('[data-docs-content]');
    if (prose) {
      const blocks = Array.from(prose.children)
        .map((child) => convertBlockNode(child as HTMLElement, 0))
        .filter(Boolean);
      if (blocks.length) {
        lines.push(blocks.join('\n\n'), '');
      }
    }
  }

  return `${lines
    .join('\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim()}\n`;
}
