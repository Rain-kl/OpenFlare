#!/usr/bin/env node
/**
 * 生成 THIRD_PARTY_LICENSES.md。
 *
 * 只统计随发布产物分发的第三方组件，输出不含时间戳，可重复生成：
 *   - Go   ：go list -deps，真正编译进 cmd/server 与 cmd/openflare 的模块
 *   - Rust ：cargo metadata 从各组件二进制入口沿 normal / build 依赖遍历（排除 dev-dependencies
 *            与非发布平台依赖）
 *   - npm  ：frontend 生产依赖闭包（pnpm list --prod --depth Infinity）
 *
 * 许可证文本从本地依赖缓存（$GOMODCACHE / ~/.cargo/registry / node_modules）读取，缓存缺失时
 * 自动 cargo fetch 补齐；仍无法解析的组件会保留在清单中并告警，进程以退出码 2 结束。
 *
 * 用法：
 *   node tools/license/gen-third-party-licenses.mjs           # 写入
 *   node tools/license/gen-third-party-licenses.mjs --check   # 仅校验是否最新
 */

import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import zlib from 'node:zlib';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const OUTPUT = path.join(ROOT, 'THIRD_PARTY_LICENSES.md');
const CHECK = process.argv.includes('--check');

const GO_TARGETS = ['./cmd/server/...', './cmd/openflare/...'];
const NPM_PROJECT = 'frontend';

/** 许可证文件名（区分大小写地读取，但按名称模式匹配）。 */
const LICENSE_FILE_PATTERN = /^(licen[cs]e|copying|unlicense|copyright)([-._].*)?$/i;
const MAX_LICENSE_BYTES = 256 * 1024;

/** 可从许可证正文中提取版权声明的许可证（其余许可证的正文不含逐包版权行）。 */
const COPYRIGHT_BEARING = new Set([
  'MIT', 'MIT-0', 'ISC', '0BSD', 'BSD-2-Clause', 'BSD-3-Clause', 'BSD-4-Clause',
  'Zlib', 'Unlicense', 'CC0-1.0', 'BlueOak-1.0.0', 'Apache-1.1',
]);

/**
 * 许可证指纹表，顺序即优先级（AGPL/LGPL 先于 GPL，BSD-4/3 先于 2，MIT-0 先于 MIT）。
 * 匹配前正文已做小写化与空白折叠。
 *
 * titleOnly 标记的许可证只匹配文件开头的标题：MPL-2.0 正文会把 GPL/AGPL 列为二级许可证，
 * 全文匹配会把 MPL 误判成 AGPL；BSD-3、MIT 的判别短语位于正文中段，若只在开头匹配又会
 * 被误判成 BSD-2、MIT-0。
 */
const SIGNATURES = [
  { id: 'AGPL-3.0-only', titleOnly: true, test: (t) => t.includes('gnu affero general public license') },
  { id: 'LGPL-3.0-only', titleOnly: true, test: (t) => t.includes('gnu lesser general public license') && t.includes('version 3') },
  { id: 'LGPL-2.1-only', titleOnly: true, test: (t) => t.includes('gnu lesser general public license') && t.includes('version 2.1') },
  { id: 'GPL-3.0-only', titleOnly: true, test: (t) => t.includes('gnu general public license') && t.includes('version 3') },
  { id: 'GPL-2.0-only', titleOnly: true, test: (t) => t.includes('gnu general public license') && t.includes('version 2') },
  { id: 'MPL-2.0', titleOnly: true, test: (t) => t.includes('mozilla public license') && t.includes('2.0') },
  { id: 'Apache-2.0', test: (t) => t.includes('apache license') && t.includes('version 2.0') },
  { id: 'Apache-1.1', test: (t) => t.includes('apache software license') && t.includes('version 1.1') },
  { id: 'EPL-2.0', test: (t) => t.includes('eclipse public license') && t.includes('v 2.0') },
  { id: 'CDDL-1.0', test: (t) => t.includes('common development and distribution license') },
  { id: 'BSL-1.0', test: (t) => t.includes('boost software license') && t.includes('version 1.0') },
  { id: 'OFL-1.1', test: (t) => t.includes('sil open font license') && t.includes('version 1.1') },
  { id: 'CC-BY-4.0', test: (t) => t.includes('creative commons attribution 4.0') },
  { id: 'CC0-1.0', test: (t) => t.includes('cc0 1.0 universal') },
  { id: 'Unlicense', test: (t) => t.includes('this is free and unencumbered software released into the public domain') },
  // Unicode License 正文同样含 "Permission is hereby granted, free of charge"，须先于 MIT 判定。
  { id: 'Unicode-3.0', test: (t) => t.includes('unicode license v3') || t.includes('unicode, inc. license') },
  { id: 'Zlib', test: (t) => t.includes('altered source versions must be plainly marked') },
  { id: 'Artistic-2.0', test: (t) => t.includes('the artistic license 2.0') },
  { id: 'Python-2.0', test: (t) => t.includes('python software foundation license') },
  { id: 'BlueOak-1.0.0', test: (t) => t.includes('blue oak model license') },
  { id: 'BSD-4-Clause', test: (t) => t.includes('all advertising materials mentioning features or use of this software') },
  { id: 'BSD-3-Clause', test: (t) => t.includes('redistributions of source code must retain') && t.includes('neither the name of') },
  { id: 'BSD-2-Clause', test: (t) => t.includes('redistributions of source code must retain') && t.includes('redistributions in binary form') },
  { id: 'ISC', test: (t) => t.includes('permission to use, copy, modify, and/or distribute this software') && t.includes('provided that the above copyright notice') },
  { id: '0BSD', test: (t) => t.includes('permission to use, copy, modify, and/or distribute this software') },
  { id: 'MIT-0', test: (t) => t.includes('permission is hereby granted, free of charge') && !t.includes('the above copyright notice and this permission notice shall be included') },
  { id: 'MIT', test: (t) => t.includes('permission is hereby granted, free of charge') },
];

// ---------------------------------------------------------------------------
// 通用工具
// ---------------------------------------------------------------------------

function run(cmd, args, cwd) {
  return execFileSync(cmd, args, { cwd, encoding: 'utf8', maxBuffer: 256 * 1024 * 1024, stdio: ['ignore', 'pipe', 'pipe'] });
}

function normalize(text) {
  return text.toLowerCase().replace(/\s+/g, ' ');
}

function detectLicense(text) {
  const normalized = normalize(text);
  const head = normalized.slice(0, 400);
  for (const signature of SIGNATURES) {
    if (signature.titleOnly && signature.test(head)) return signature.id;
  }
  for (const signature of SIGNATURES) {
    if (!signature.titleOnly && signature.test(normalized)) return signature.id;
  }
  return null;
}

/** 读取目录下所有许可证文本文件（非递归，忽略 NOTICE）。 */
function readLicenseTexts(dir) {
  let entries;
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {
    return [];
  }
  const texts = [];
  for (const entry of entries) {
    if (!entry.isFile() || !LICENSE_FILE_PATTERN.test(entry.name)) continue;
    const file = path.join(dir, entry.name);
    const stat = fs.statSync(file);
    if (stat.size === 0 || stat.size > MAX_LICENSE_BYTES) continue;
    const content = fs.readFileSync(file, 'utf8');
    if (content.includes('\u0000')) continue;
    texts.push({ file: entry.name, content: content.trim() });
  }
  return texts.sort((a, b) => a.file.localeCompare(b.file, 'en'));
}

function readNotice(dir) {
  for (const name of ['NOTICE', 'NOTICE.md', 'NOTICE.txt']) {
    const file = path.join(dir, name);
    if (fs.existsSync(file) && fs.statSync(file).size <= MAX_LICENSE_BYTES) {
      return fs.readFileSync(file, 'utf8').trim();
    }
  }
  return null;
}

/** 把声明的许可证表达式拆成单个 SPDX 标识符，例如 "MIT OR Apache-2.0" -> [MIT, Apache-2.0]。 */
function splitExpression(expression) {
  if (!expression) return [];
  return expression
    .split(/\s+(?:OR|AND)\s+/i)
    .map((part) => part.replace(/\s+WITH\s+.*$/i, '').trim())
    .filter(Boolean);
}

/**
 * 归一化各生态的许可证写法为 SPDX 表达式：
 * "(MIT OR Apache-2.0)" 去括号，"MIT/Apache-2.0" 视为二选一，"MPL-2.0+" 去掉过时的 + 后缀。
 */
function normalizeExpression(raw) {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const joiner = /\s+AND\s+/i.test(trimmed) ? ' AND ' : ' OR ';
  const parts = trimmed
    .split(/\s+(?:OR|AND)\s+|\s*\/\s*/i)
    .map((part) => part.trim().replace(/^\(+/, '').replace(/\)+$/, '').replace(/\+$/, '').trim())
    .filter(Boolean);
  if (parts.length === 0) return null;
  return [...new Set(parts)].join(joiner);
}

// ---------------------------------------------------------------------------
// Go
// ---------------------------------------------------------------------------

function escapeGoModulePath(modulePath) {
  return modulePath.replace(/[A-Z]/g, (char) => `!${char.toLowerCase()}`);
}

function collectGo() {
  const goMod = fs.readFileSync(path.join(ROOT, 'go.mod'), 'utf8');
  const selfPath = /^module\s+(\S+)/m.exec(goMod)?.[1];
  const goModCache = run('go', ['env', 'GOMODCACHE'], ROOT).trim();

  const output = run(
    'go',
    ['list', '-deps', '-f', '{{with .Module}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}', ...GO_TARGETS],
    ROOT,
  );

  const modules = new Map();
  for (const line of output.split('\n')) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const [modulePath, version, dir] = trimmed.split('|');
    if (!modulePath || !version || modulePath === selfPath) continue;
    const resolvedDir = dir || path.join(goModCache, `${escapeGoModulePath(modulePath)}@${version}`);
    if (!modules.has(modulePath)) modules.set(modulePath, { modulePath, version, dir: resolvedDir });
  }

  const records = [];
  for (const { modulePath, version, dir } of modules.values()) {
    const texts = readLicenseTexts(dir);
    const detected = texts.map((text) => ({ ...text, id: detectLicense(text.content) }));
    const license = detected.find((text) => text.id)?.id ?? null;
    records.push({
      ecosystem: 'go',
      name: modulePath,
      version,
      license: license ?? 'NOASSERTION',
      texts: detected,
      notice: detected.some((text) => text.id === 'Apache-2.0') ? readNotice(dir) : null,
    });
  }
  return records.sort((a, b) => a.name.localeCompare(b.name, 'en'));
}

// ---------------------------------------------------------------------------
// Rust
// ---------------------------------------------------------------------------

/**
 * 发布目标平台。Rust 组件随 Docker 镜像与 Linux 压缩包分发，按该平台解析依赖图，
 * 可排除仅在其它平台启用的依赖，使清单与发行产物一致。
 */
const RUST_SHIP_TARGET = 'x86_64-unknown-linux-gnu';

/**
 * components/* 下的 Cargo 清单。components/shared/* 是库 crate，不产出发布二进制，
 * 其依赖已包含在引用它的组件的依赖图中。
 */
function findCargoManifests() {
  const componentsDir = path.join(ROOT, 'components');
  return fs
    .readdirSync(componentsDir, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && entry.name !== 'target' && entry.name !== 'shared')
    .map((entry) => path.join(componentsDir, entry.name, 'Cargo.toml'))
    .filter((manifest) => fs.existsSync(manifest))
    .sort();
}

/** 读取目录下的普通文件（仅 crate 根目录，用于取 Cargo.toml 与许可证）。 */
function readDirFiles(dir) {
  const files = new Map();
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (!entry.isFile()) continue;
    const file = path.join(dir, entry.name);
    if (fs.statSync(file).size > MAX_LICENSE_BYTES) continue;
    files.set(entry.name, fs.readFileSync(file, 'utf8'));
  }
  return files;
}

/** 解出 .crate 归档（gzip + ustar）中 crate 根目录下的普通文件。 */
function readCrateArchive(archive) {
  const files = new Map();
  const tar = zlib.gunzipSync(fs.readFileSync(archive));
  let offset = 0;
  while (offset + 512 <= tar.length) {
    const header = tar.subarray(offset, offset + 512);
    if (header.every((byte) => byte === 0)) break;
    const name = header.subarray(0, 100).toString('utf8').replace(/\0.*$/, '');
    const prefix = header.subarray(345, 500).toString('utf8').replace(/\0.*$/, '');
    const size = parseInt(header.subarray(124, 136).toString('utf8').replace(/\0.*$/, '').trim() || '0', 8);
    const type = String.fromCharCode(header[156]);
    offset += 512;
    const body = tar.subarray(offset, offset + size);
    offset += Math.ceil(size / 512) * 512;
    if (type !== '0' && type !== '\0') continue;
    const fullPath = prefix ? `${prefix}/${name}` : name;
    // 只取 crate 根目录下的文件（形如 name-version/FILE）。
    const parts = fullPath.split('/');
    if (parts.length === 2 && size > 0 && size <= MAX_LICENSE_BYTES) {
      files.set(parts[1], body.toString('utf8'));
    }
  }
  return files;
}

/**
 * 读取 crate 源码文件：优先已解包的 registry/src，其次未解包的 registry/cache/*.crate。
 * 返回 crate 根目录下的文件名 -> 内容。
 */
function readCrateFiles({ name, version, source }) {
  if (!source?.startsWith('registry+')) return null;
  const registryRoot = path.join(os.homedir(), '.cargo', 'registry');
  for (const kind of ['src', 'cache']) {
    const root = path.join(registryRoot, kind);
    if (!fs.existsSync(root)) continue;
    for (const registry of fs.readdirSync(root)) {
      if (kind === 'src') {
        const dir = path.join(root, registry, `${name}-${version}`);
        if (fs.existsSync(dir)) return readDirFiles(dir);
      } else {
        const archive = path.join(root, registry, `${name}-${version}.crate`);
        if (fs.existsSync(archive)) return readCrateArchive(archive);
      }
    }
  }
  return null;
}

/** 拉取缺失的 crate；cargo fetch 默认按宿主平台解析，因此显式指定发布目标。 */
function cargoFetch(manifestPath) {
  try {
    run('cargo', ['fetch', '--locked', '--target', RUST_SHIP_TARGET, '--manifest-path', manifestPath], ROOT);
    return true;
  } catch (error) {
    console.warn(`warn: cargo fetch 失败（${path.relative(ROOT, manifestPath)}）：${error.message.split('\n')[0]}`);
    return false;
  }
}

/**
 * 从各组件的二进制入口沿 normal / build 依赖遍历，得到真正随产物分发的 crate。
 * 使用 cargo metadata 而非 Cargo.lock，可排除 dev-dependencies 与非发布平台的依赖。
 */
function collectRust() {
  const manifests = findCargoManifests();
  const shipped = new Map();

  for (const manifest of manifests) {
    let metadata;
    try {
      metadata = JSON.parse(
        run('cargo', ['metadata', '--format-version', '1', '--locked', '--filter-platform', RUST_SHIP_TARGET, '--manifest-path', manifest], ROOT),
      );
    } catch (error) {
      console.warn(`warn: cargo metadata 失败（${path.relative(ROOT, manifest)}）：${error.message.split('\n')[0]}`);
      continue;
    }
    const entryIds = metadata.packages.filter((pkg) => pkg.targets?.some((target) => target.kind?.includes('bin'))).map((pkg) => pkg.id);
    if (entryIds.length === 0) continue; // 纯库 crate，不产出发布二进制

    const byId = new Map(metadata.packages.map((pkg) => [pkg.id, pkg]));
    const nodes = new Map(metadata.resolve.nodes.map((node) => [node.id, node]));
    const stack = [...entryIds];
    const seen = new Set();
    while (stack.length > 0) {
      const id = stack.pop();
      if (seen.has(id)) continue;
      seen.add(id);
      for (const dependency of nodes.get(id)?.deps ?? []) {
        const kinds = (dependency.dep_kinds ?? []).map((kind) => kind.kind ?? 'normal');
        if (kinds.some((kind) => kind === 'normal' || kind === 'build')) stack.push(dependency.pkg);
      }
    }
    for (const id of seen) {
      const pkg = byId.get(id);
      if (!pkg) continue;
      // [patch.crates-io] makes an upstream crate look like a local path
      // package (source=null). Libraries under a component's vendor tree
      // are still third-party code and must retain attribution in releases.
      const manifest = path.relative(ROOT, pkg.manifest_path).split(path.sep).join('/');
      const vendored = /^components\/[^/]+\/vendor\/.+\/Cargo\.toml$/.test(manifest);
      if (!pkg.source && !vendored) continue;
      shipped.set(`${pkg.name}@${pkg.version}`, pkg);
    }
  }

  const sorted = [...shipped.values()].sort((a, b) => a.name.localeCompare(b.name, 'en'));
  const resolveFiles = (pkg) => {
    const dir = path.dirname(pkg.manifest_path);
    return fs.existsSync(dir) ? readDirFiles(dir) : readCrateFiles(pkg);
  };
  const files = new Map(sorted.map((pkg) => [pkg, resolveFiles(pkg)]));

  if ([...files.values()].some((entry) => !entry)) {
    for (const manifest of manifests) {
      if (!cargoFetch(manifest)) continue;
      for (const pkg of sorted) if (!files.get(pkg)) files.set(pkg, resolveFiles(pkg));
    }
  }

  const records = [];
  for (const pkg of sorted) {
    const crateFiles = files.get(pkg);
    const texts = crateFiles
      ? [...crateFiles.entries()]
          .filter(([file]) => LICENSE_FILE_PATTERN.test(file))
          .map(([file, content]) => ({ file, content: content.trim() }))
          .sort((a, b) => a.file.localeCompare(b.file, 'en'))
      : [];
    if (crateFiles && pkg.license_file) {
      const licenseFile = path.basename(pkg.license_file);
      if (crateFiles.has(licenseFile)) texts.push({ file: licenseFile, content: crateFiles.get(licenseFile).trim() });
    }
    const detected = texts.map((text) => ({ ...text, id: detectLicense(text.content) }));
    const license = normalizeExpression(pkg.license) ?? detected.find((text) => text.id)?.id ?? 'NOASSERTION';
    records.push({
      ecosystem: 'rust',
      name: pkg.name,
      version: pkg.version,
      license,
      texts: detected,
      notice: splitExpression(license).includes('Apache-2.0') ? crateFiles?.get('NOTICE')?.trim() ?? null : null,
      missing: !crateFiles,
    });
  }
  return records;
}

// ---------------------------------------------------------------------------
// npm
// ---------------------------------------------------------------------------

function collectNpm() {
  const projectDir = path.join(ROOT, NPM_PROJECT);
  const output = run('pnpm', ['list', '--prod', '--depth', 'Infinity', '--json'], projectDir);
  const tree = JSON.parse(output);

  const packages = new Map();
  const walk = (node) => {
    for (const [name, dependency] of Object.entries(node.dependencies ?? {})) {
      if (dependency.path) packages.set(`${name}@${dependency.version}`, { name, version: dependency.version, dir: dependency.path });
      walk(dependency);
    }
  };
  for (const node of tree) walk(node);

  const records = [];
  for (const pkg of [...packages.values()].sort((a, b) => a.name.localeCompare(b.name, 'en'))) {
    if (!fs.existsSync(path.join(pkg.dir, 'package.json'))) continue; // 未安装的平台专属可选依赖
    const manifest = JSON.parse(fs.readFileSync(path.join(pkg.dir, 'package.json'), 'utf8'));
    // 前端随 Linux 镜像分发，跳过仅面向其它操作系统的原生包（如 @img/sharp-darwin-arm64），
    // 否则清单会随生成机器的操作系统变化。
    if (Array.isArray(manifest.os) && !manifest.os.includes('linux')) continue;
    const declared =
      (typeof manifest.license === 'string' ? manifest.license : manifest.license?.type) ??
      (Array.isArray(manifest.licenses) ? manifest.licenses.map((item) => item.type).filter(Boolean).join(' OR ') : null);
    const texts = readLicenseTexts(pkg.dir).map((text) => ({ ...text, id: detectLicense(text.content) }));
    const license = normalizeExpression(declared) ?? texts.find((text) => text.id)?.id ?? 'NOASSERTION';
    records.push({
      ecosystem: 'npm',
      name: pkg.name,
      version: pkg.version,
      license,
      texts,
      notice: splitExpression(license).includes('Apache-2.0') ? readNotice(pkg.dir) : null,
    });
  }
  return records;
}

// ---------------------------------------------------------------------------
// 渲染
// ---------------------------------------------------------------------------

const ECOSYSTEMS = [
  { key: 'go', title: 'Go modules', firstColumn: 'Module' },
  { key: 'rust', title: 'Rust crates', firstColumn: 'Crate' },
  { key: 'npm', title: 'npm packages', firstColumn: 'Package' },
];

function renderTable(records, firstColumn) {
  const rows = records.map((record) => `| \`${record.name}\` | ${record.version} | ${record.license} |`);
  return [`| ${firstColumn} | Version | License |`, '| :--- | :--- | :--- |', ...rows].join('\n');
}

/** 收集附录数据：按 SPDX 标识符归并许可证全文、版权声明与 NOTICE。 */
function buildAppendix(records) {
  const licenses = new Map();
  const ensure = (id) => {
    if (!licenses.has(id)) licenses.set(id, { id, texts: new Map(), copyrights: new Set(), notices: new Map(), packages: 0 });
    return licenses.get(id);
  };

  for (const record of records) {
    const ids = splitExpression(record.license);
    for (const id of ids) ensure(id).packages += 1;

    for (const text of record.texts) {
      // 识别不出正文类型时，单许可证组件的许可证文件即归属其声明的许可证。
      const id = text.id ?? (ids.length === 1 ? ids[0] : null);
      if (!id) continue;
      const entry = ensure(id);
      const existing = entry.texts.get(text.content);
      if (existing) existing.count += 1;
      else entry.texts.set(text.content, { content: text.content, count: 1 });
      if (COPYRIGHT_BEARING.has(id)) {
        for (const line of extractCopyrights(text.content)) entry.copyrights.add(line);
      }
    }

    if (record.notice) {
      const apache = licenses.get('Apache-2.0');
      if (apache) {
        const existing = apache.notices.get(record.notice);
        if (existing) existing.packages.push(record.name);
        else apache.notices.set(record.notice, { content: record.notice, packages: [record.name] });
      }
    }
  }
  return licenses;
}

function extractCopyrights(content) {
  const lines = [];
  for (const raw of content.split('\n')) {
    const line = raw.replace(/^[\s/*#-]+/, '').replace(/[\s*/-]+$/, '').trim();
    if (!line || line.length > 200) continue;
    if (!/^copyright\b/i.test(line) && !/\(c\)\s*\d{4}/i.test(line)) continue;
    // 跳过未填写的模板占位符，如 "Copyright (c) [year] [fullname]"。
    if (/\[[^\]]*\]/.test(line)) continue;
    lines.push(line);
  }
  return lines;
}

function pickRepresentativeText(texts) {
  return [...texts.values()].sort((a, b) => b.count - a.count || b.content.length - a.content.length)[0]?.content ?? null;
}

function render(records) {
  const appendix = buildAppendix(records);
  const lines = [];

  lines.push('# Third-Party Licenses');
  lines.push('');
  lines.push('<!-- Generated by tools/license/gen-third-party-licenses.mjs. Do not edit by hand. Regenerate with: make third-party-licenses -->');
  lines.push('');
  lines.push('This file lists the third-party software components distributed with OpenFlare release artifacts, together with their licenses.');
  lines.push('OpenFlare itself is licensed under AGPL-3.0-only (see `LICENSE`); attribution for upstream derivative works is recorded in `NOTICE`.');
  lines.push('');
  lines.push('Scope:');
  lines.push('');
  lines.push('- **Go modules**: modules compiled into `openflare-server` and the `openflare` CLI, as reported by `go list -deps`.');
  lines.push(
    `- **Rust crates**: normal and build dependencies reachable from the binary entry points of \`openflare-edge\`, \`openflare-dns\`, \`openflare-compute\`, \`openflared\` and \`openflare-relay\`, resolved for \`${RUST_SHIP_TARGET}\`. Dev-dependencies, dependencies used only on non-release platforms, and path crates from this repository are excluded.`,
  );
  lines.push('- **npm packages**: the production dependency closure of `frontend`, excluding devDependencies and the documentation site.');
  lines.push('');
  lines.push('Not covered: build toolchains, the Go standard library, software shipped by the operating system or the container base image, and dependencies used only for development or testing.');
  lines.push('');

  const totals = ECOSYSTEMS.map(({ key, title }) => ({ title, count: records.filter((r) => r.ecosystem === key).length }));
  lines.push(`${records.length.toLocaleString('en-US')} third-party components in total: ${totals.map((t) => `${t.count} ${t.title}`).join(', ')}.`);
  lines.push('');

  lines.push('## License distribution');
  lines.push('');
  lines.push('Components offering a choice of licenses (such as `MIT OR Apache-2.0`) are counted once under each license, so the totals below exceed the component count.');
  lines.push('');
  lines.push('| License | Components |');
  lines.push('| :--- | ---: |');
  const distribution = [...appendix.values()]
    .map((entry) => ({ id: entry.id, count: entry.packages }))
    .sort((a, b) => b.count - a.count || a.id.localeCompare(b.id, 'en'));
  for (const item of distribution) lines.push(`| ${item.id} | ${item.count} |`);
  lines.push('');

  for (const { key, title, firstColumn } of ECOSYSTEMS) {
    const subset = records.filter((record) => record.ecosystem === key);
    if (subset.length === 0) continue;
    lines.push(`## ${title}`);
    lines.push('');
    lines.push(renderTable(subset, firstColumn));
    lines.push('');
  }

  lines.push('## License texts');
  lines.push('');
  lines.push('Each license text is reproduced once. Per-component copyright attribution appears under "Copyright notices" below and in the original license file of each component.');
  lines.push('');

  for (const entry of [...appendix.values()].sort((a, b) => a.id.localeCompare(b.id, 'en'))) {
    lines.push(`### ${entry.id}`);
    lines.push('');
    lines.push(`Applies to ${entry.packages} component${entry.packages === 1 ? '' : 's'}.`);
    lines.push('');

    const copyrights = [...entry.copyrights].sort((a, b) => a.localeCompare(b, 'en'));
    if (copyrights.length > 0) {
      lines.push('Copyright notices:');
      lines.push('');
      for (const line of copyrights.slice(0, 400)) lines.push(`- ${line}`);
      if (copyrights.length > 400) {
        lines.push(`- Remaining ${copyrights.length - 400} notices omitted; see the original license file of each component.`);
      }
      lines.push('');
    }

    const text = pickRepresentativeText(entry.texts);
    if (text) {
      lines.push('```text');
      lines.push(text);
      lines.push('```');
      lines.push('');
    } else {
      lines.push('The full text of this license is not shipped with the component sources. See the SPDX license list: https://spdx.org/licenses/');
      lines.push('');
    }

    if (entry.notices.size > 0) {
      lines.push('#### NOTICE');
      lines.push('');
      for (const notice of [...entry.notices.values()].sort((a, b) => a.packages[0].localeCompare(b.packages[0], 'en'))) {
        lines.push(`Components: ${notice.packages.map((name) => `\`${name}\``).join(', ')}`);
        lines.push('');
        lines.push('```text');
        lines.push(notice.content);
        lines.push('```');
        lines.push('');
      }
    }
  }

  return `${lines.join('\n').replace(/\n{3,}/g, '\n\n').trimEnd()}\n`;
}

// ---------------------------------------------------------------------------
// 主流程
// ---------------------------------------------------------------------------

let records;
try {
  records = [...collectGo(), ...collectRust(), ...collectNpm()];
} catch (error) {
  console.error(`生成失败：${error.message.split('\n')[0]}`);
  console.error('请确认已安装 go、cargo 与 pnpm，并在 frontend 目录执行过 pnpm install。');
  process.exit(1);
}
const content = render(records);

const unresolved = records.filter((record) => record.license === 'NOASSERTION' || record.missing);
for (const record of unresolved) {
  const reason = record.license === 'NOASSERTION' ? '无法识别许可证' : '本地缓存中缺少源码';
  console.warn(`warn: ${record.ecosystem} ${record.name}@${record.version} — ${reason}`);
}

if (CHECK) {
  const current = fs.existsSync(OUTPUT) ? fs.readFileSync(OUTPUT, 'utf8') : '';
  if (current !== content) {
    console.error('THIRD_PARTY_LICENSES.md 已过期，请运行 make third-party-licenses 重新生成。');
    process.exit(1);
  }
  console.log('THIRD_PARTY_LICENSES.md 已是最新。');
} else {
  fs.writeFileSync(OUTPUT, content);
  console.log(`已写入 ${path.relative(ROOT, OUTPUT)}：${records.length} 个第三方组件。`);
}

if (unresolved.length > 0) process.exitCode = 2;
