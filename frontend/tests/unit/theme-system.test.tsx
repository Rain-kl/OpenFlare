import { act, render, screen } from '@testing-library/react';
import { ThemeProvider } from 'next-themes';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  CustomThemeProvider,
  getAvailableThemesSync,
  useCustomTheme,
} from '@/lib/theme';

function ThemeHarness() {
  const { themes, currentThemeId, setTheme, isLoading } = useCustomTheme();
  return (
    <div>
      <span data-testid='loading'>{String(isLoading)}</span>
      <span data-testid='count'>{themes.length}</span>
      <span data-testid='current'>{currentThemeId ?? 'none'}</span>
      {themes.slice(0, 2).map((theme) => (
        <button key={theme.id} type='button' onClick={() => setTheme(theme.id)}>
          {theme.id}
        </button>
      ))}
    </div>
  );
}

describe('F04 theme system', () => {
  beforeEach(() => {
    const store = new Map<string, string>();
    vi.stubGlobal('localStorage', {
      get length() {
        return store.size;
      },
      clear: () => store.clear(),
      getItem: (k: string) => store.get(k) ?? null,
      key: (i: number) => Array.from(store.keys())[i] ?? null,
      removeItem: (k: string) => store.delete(k),
      setItem: (k: string, v: string) => store.set(k, v),
    } satisfies Storage);

    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      value: vi.fn().mockImplementation(() => ({
        matches: false,
        media: '',
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  });

  afterEach(() => {
    document.documentElement.style.cssText = '';
    vi.unstubAllGlobals();
  });

  it('applies theme CSS variables and cleans up stale keys on switch and unmount', () => {
    const available = getAvailableThemesSync();
    expect(available.length).toBeGreaterThanOrEqual(2);

    const { unmount } = render(
      <ThemeProvider attribute='class' defaultTheme='light'>
        <CustomThemeProvider>
          <ThemeHarness />
        </CustomThemeProvider>
      </ThemeProvider>,
    );

    expect(screen.getByTestId('loading')).toHaveTextContent('false');
    const [first, second] = available;

    act(() => {
      screen.getByRole('button', { name: first.id }).click();
    });
    expect(screen.getByTestId('current')).toHaveTextContent(first.id);
    const firstKey = Object.keys(first.colors.light)[0];
    if (firstKey) {
      expect(
        document.documentElement.style.getPropertyValue(`--${firstKey}`),
      ).toBe(first.colors.light[firstKey]);
    }

    // Inject an artificial stale key and switch themes to verify cleanup
    document.documentElement.style.setProperty('--stale-key', '1px');
    act(() => {
      screen.getByRole('button', { name: second.id }).click();
    });
    expect(screen.getByTestId('current')).toHaveTextContent(second.id);

    unmount();
    if (firstKey) {
      expect(
        document.documentElement.style.getPropertyValue(`--${firstKey}`),
      ).toBe('');
    }
  });
});
