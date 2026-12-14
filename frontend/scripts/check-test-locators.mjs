import { readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const frontendRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const baselinePath = resolve(
  frontendRoot,
  'scripts/test-locators-baseline.json',
);

const byRoleRe = /^(?:get|find|query)(?:All)?ByRole$/;
const directDisplayLocatorRe =
  /^(?:get|find|query)(?:All)?By(?:LabelText|PlaceholderText|Title|AltText)$/;
const byTextRe = /^(?:get|find|query)(?:All)?ByText$/;
const interactionObjectRe = /^(?:user|userEvent|fireEvent)$/;

function getCalleeName(expression) {
  if (ts.isIdentifier(expression)) return expression.text;
  if (ts.isPropertyAccessExpression(expression)) return expression.name.text;
  return null;
}

function isInteractionCall(node) {
  if (!ts.isCallExpression(node)) return false;
  if (!ts.isPropertyAccessExpression(node.expression)) return false;
  const receiver = node.expression.expression;
  if (ts.isIdentifier(receiver) && interactionObjectRe.test(receiver.text)) {
    return true;
  }
  return false;
}

function hasNameProperty(optionNode) {
  if (!ts.isObjectLiteralExpression(optionNode)) return false;
  return optionNode.properties.some((prop) => {
    if (
      ts.isPropertyAssignment(prop) ||
      ts.isShorthandPropertyAssignment(prop)
    ) {
      const key = prop.name;
      return (
        (ts.isIdentifier(key) || ts.isStringLiteral(key)) && key.text === 'name'
      );
    }
    return false;
  });
}

function collectTestFiles(dir, out = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (
      entry.name.startsWith('.') ||
      ['node_modules', '.next', 'out', 'dist', 'coverage', 'messages'].includes(
        entry.name,
      )
    ) {
      continue;
    }
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      collectTestFiles(full, out);
    } else if (/\.(?:test|spec)\.tsx?$/.test(entry.name)) {
      out.push(full);
    }
  }
  return out;
}

function findViolations(filePath) {
  const source = readFileSync(filePath, 'utf8');
  const ast = ts.createSourceFile(
    filePath,
    source,
    ts.ScriptTarget.Latest,
    true,
  );
  const violations = [];

  function lineOf(node) {
    return ast.getLineAndCharacterOfPosition(node.getStart(ast)).line + 1;
  }

  function visit(node, inInteractionArg = false) {
    if (ts.isCallExpression(node)) {
      const callee = getCalleeName(node.expression);
      if (callee && byRoleRe.test(callee)) {
        const optionsArg = node.arguments[1];
        if (optionsArg && hasNameProperty(optionsArg)) {
          violations.push({
            line: lineOf(node),
            kind: `${callee}(..., { name })`,
          });
        }
      } else if (callee && directDisplayLocatorRe.test(callee)) {
        violations.push({
          line: lineOf(node),
          kind: callee,
        });
      } else if (callee && byTextRe.test(callee) && inInteractionArg) {
        violations.push({
          line: lineOf(node),
          kind: `${callee} (interactive target)`,
        });
      }

      if (isInteractionCall(node)) {
        visit(node.expression, false);
        for (const arg of node.arguments) {
          visit(arg, true);
        }
        return;
      }

      if (
        callee === 'closest' &&
        ts.isPropertyAccessExpression(node.expression)
      ) {
        visit(node.expression.expression, true);
        for (const arg of node.arguments) {
          visit(arg, inInteractionArg);
        }
        return;
      }
    }

    ts.forEachChild(node, (child) => visit(child, inInteractionArg));
  }

  visit(ast, false);
  return violations;
}

const args = new Set(process.argv.slice(2));
const strict = args.has('--strict');
const writeBaseline = args.has('--write-baseline');

const files = collectTestFiles(frontendRoot).sort();
const currentCounts = {};
const strictFindings = [];

for (const file of files) {
  const rel = relative(frontendRoot, file).replaceAll('\\', '/');
  const found = findViolations(file);
  if (found.length > 0) {
    currentCounts[rel] = found.length;
    strictFindings.push({ rel, found });
  }
}

if (writeBaseline) {
  writeFileSync(baselinePath, `${JSON.stringify(currentCounts, null, 2)}\n`);
  console.log(
    `Wrote test locator baseline (${Object.keys(currentCounts).length} files)`,
  );
  process.exit(0);
}

if (strict) {
  if (strictFindings.length > 0) {
    for (const { rel, found } of strictFindings) {
      for (const item of found) {
        console.error(`${rel}:${item.line} ${item.kind}`);
      }
    }
    process.exit(1);
  }
  console.log(`Test locator strict check passed (${files.length} files)`);
  process.exit(0);
}

const baseline = JSON.parse(readFileSync(baselinePath, 'utf8'));
const regressions = [];

for (const { rel, found } of strictFindings) {
  const allowed = baseline[rel] ?? 0;
  if (found.length > allowed) {
    regressions.push({ rel, count: found.length, allowed, found });
  }
}

if (regressions.length > 0) {
  console.error(
    'Tests must locate components by data-testid or structural attributes, not display names:',
  );
  for (const item of regressions) {
    console.error(
      `  ${item.rel}: found ${item.count} display-name locator(s), allowed ${item.allowed}`,
    );
    for (const v of item.found) {
      console.error(`    line ${v.line}: ${v.kind}`);
    }
  }
  process.exit(1);
}

console.log(
  `Test locator check passed (${files.length} test files checked; ${Object.keys(baseline).length} legacy files ratcheted)`,
);
