import themesData from './themes.json';
import type { Theme } from './types';

/**
 * 同步读取预生成的可用主题列表
 */
export function getAvailableThemesSync(): Theme[] {
  return themesData as Theme[];
}

/**
 * 异步获取所有可用主题（兼容历史调用）
 */
export async function getAvailableThemes(): Promise<Theme[]> {
  return getAvailableThemesSync();
}
