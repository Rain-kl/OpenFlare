'use client';

import { THEME_CONFIG } from './config';

/**
 * 获取存储的主题 ID
 */
export function getStoredThemeId(): string | null {
  if (typeof window === 'undefined') return null;
  try {
    return window.localStorage?.getItem(THEME_CONFIG.storageKey) ?? null;
  } catch {
    return null;
  }
}

/**
 * 保存主题 ID 到本地存储
 */
export function setStoredThemeId(themeId: string): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage?.setItem(THEME_CONFIG.storageKey, themeId);
  } catch {
    // Ignore storage write errors (e.g. private browsing quota).
  }
}

/**
 * 移除存储的主题 ID
 */
export function removeStoredThemeId(): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage?.removeItem(THEME_CONFIG.storageKey);
  } catch {
    // Ignore storage removal errors.
  }
}
