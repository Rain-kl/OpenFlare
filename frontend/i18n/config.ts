export const locales = ['en', 'zh-CN', 'ru'] as const;

export type AppLocale = (typeof locales)[number];

export const defaultLocale: AppLocale = 'en';

export const localeCookieName = 'NEXT_LOCALE';

export function isAppLocale(
  value: string | undefined | null,
): value is AppLocale {
  return value === 'zh-CN' || value === 'en' || value === 'ru';
}

/** Match a BCP 47 / browser tag to a supported locale, or return null if unsupported. */
export function matchSupportedLocale(input?: string | null): AppLocale | null {
  if (!input) return null;
  const tag = input.trim().replaceAll('_', '-');
  if (!tag) return null;

  const lower = tag.toLowerCase();
  if (lower.startsWith('zh')) {
    // zh-TW / zh-Hant etc. map to zh-CN until a dedicated locale exists
    return 'zh-CN';
  }
  if (lower === 'en' || lower.startsWith('en-')) {
    return 'en';
  }
  if (lower === 'ru' || lower.startsWith('ru-')) {
    return 'ru';
  }
  return null;
}

/** Normalize BCP 47 / browser tags into a supported app locale. */
export function normalizeLocale(input?: string | null): AppLocale {
  return matchSupportedLocale(input) ?? defaultLocale;
}

/** Pick the best locale from an Accept-Language style list. */
export function pickLocaleFromAcceptLanguage(
  header?: string | null,
): AppLocale {
  if (!header) return defaultLocale;

  const candidates = header
    .split(',')
    .map((part) => {
      const [tag, ...params] = part.trim().split(';');
      const qParam = params.find((p) => p.trim().startsWith('q='));
      const q = qParam ? Number.parseFloat(qParam.split('=')[1] ?? '1') : 1;
      return { tag: tag?.trim() ?? '', q: Number.isFinite(q) ? q : 0 };
    })
    .filter((c) => c.tag && c.q > 0)
    .sort((a, b) => b.q - a.q);

  for (const candidate of candidates) {
    const matched = matchSupportedLocale(candidate.tag);
    if (matched) {
      return matched;
    }
  }

  return defaultLocale;
}
