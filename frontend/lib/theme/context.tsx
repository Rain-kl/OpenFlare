'use client';

import { useTheme as useNextTheme } from 'next-themes';
import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { getAvailableThemesSync } from './parser';
import { getStoredThemeId, setStoredThemeId } from './storage';
import type { Theme } from './types';

interface ThemeContextValue {
  themes: Theme[];
  currentTheme: Theme | null;
  currentThemeId: string | null;
  setTheme: (themeId: string) => void;
  isLoading: boolean;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

export function useCustomTheme() {
  const context = useContext(ThemeContext);
  if (!context) {
    throw new Error('useCustomTheme must be used within CustomThemeProvider');
  }
  return context;
}

export function useOptionalCustomTheme() {
  return useContext(ThemeContext);
}

/**
 * 管理用户选择的界面外观主题（配色方案），独立于明暗模式
 */
export function CustomThemeProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  const themes = useMemo(() => getAvailableThemesSync(), []);
  const [currentThemeId, setCurrentThemeId] = useState<string | null>(null);
  const [mounted, setMounted] = useState(false);
  const { resolvedTheme } = useNextTheme();
  const appliedKeysRef = useRef<string[]>([]);

  useEffect(() => {
    setCurrentThemeId(getStoredThemeId());
    setMounted(true);
  }, []);

  const clearAppliedThemeColors = useCallback(() => {
    if (typeof document === 'undefined') return;
    const root = document.documentElement;
    for (const key of appliedKeysRef.current) {
      root.style.removeProperty(`--${key}`);
    }
    appliedKeysRef.current = [];
  }, []);

  const applyThemeColors = useCallback(
    (theme: Theme, isDark: boolean) => {
      if (typeof document === 'undefined') return;

      clearAppliedThemeColors();
      const root = document.documentElement;
      const colors = isDark ? theme.colors.dark : theme.colors.light;
      const nextKeys: string[] = [];

      for (const [key, value] of Object.entries(colors)) {
        root.style.setProperty(`--${key}`, value);
        nextKeys.push(key);
      }
      appliedKeysRef.current = nextKeys;
    },
    [clearAppliedThemeColors],
  );

  useEffect(() => {
    if (!mounted || !currentThemeId || themes.length === 0) return;

    const theme = themes.find((t) => t.id === currentThemeId);
    if (!theme) return;

    applyThemeColors(theme, resolvedTheme === 'dark');
  }, [currentThemeId, resolvedTheme, themes, mounted, applyThemeColors]);

  useEffect(() => clearAppliedThemeColors, [clearAppliedThemeColors]);

  const setTheme = useCallback(
    (themeId: string) => {
      const theme = themes.find((t) => t.id === themeId);
      if (!theme) return;

      setCurrentThemeId(themeId);
      setStoredThemeId(themeId);
      applyThemeColors(theme, resolvedTheme === 'dark');
    },
    [themes, resolvedTheme, applyThemeColors],
  );

  const currentTheme = useMemo(
    () => themes.find((t) => t.id === currentThemeId) || null,
    [themes, currentThemeId],
  );

  const value = useMemo<ThemeContextValue>(
    () => ({
      themes,
      currentTheme,
      currentThemeId,
      setTheme,
      isLoading: !mounted,
    }),
    [themes, currentTheme, currentThemeId, setTheme, mounted],
  );

  return (
    <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
  );
}
