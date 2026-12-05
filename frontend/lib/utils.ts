import { type ClassValue, clsx } from 'clsx';
import { twMerge } from 'tailwind-merge';

export { formatDateTime } from '@/i18n/format';

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

/**
 * 验证并净化重定向目标 URL，防止 Open Redirect 和 XSS 攻击。
 * 只允许以单个斜杠 "/" 开头的相对路径，拒绝 "//"、协议、反斜杠、控制字符等编码变体。
 */
export function safeRedirectTarget(
  url: string | null | undefined,
  fallback = '/',
): string {
  if (!url) return fallback;

  // 1. 拒绝包含控制字符、空白字符或反斜杠的 URL
  if (/[\u0000-\u001F\u007F-\u009F\s\\]/.test(url)) {
    return fallback;
  }

  // 2. 必须以单个 '/' 开头，且不能以 '//' 开头
  if (!url.startsWith('/') || url.startsWith('//')) {
    return fallback;
  }

  // 3. 递归 URL 解码并检测潜在的绕过载荷
  try {
    let decoded = url;
    let prev = '';
    let attempts = 0;
    while (decoded !== prev && decoded.includes('%') && attempts < 3) {
      prev = decoded;
      decoded = decodeURIComponent(decoded);
      attempts++;
    }

    // 检查解码后的内容是否包含控制字符、空白字符或反斜杠
    if (/[\u0000-\u001F\u007F-\u009F\s\\]/.test(decoded)) {
      return fallback;
    }

    // 检查解码后的内容是否以单个 '/' 开头，且不能以 '//' 开头
    if (!decoded.startsWith('/') || decoded.startsWith('//')) {
      return fallback;
    }

    // 提取路径部分（即问号 ? 或井号 # 之前的内容），确保其中不含冒号（防止 scheme）、双斜杠或反斜杠
    const pathPart = decoded.split(/[?#]/)[0];
    if (
      pathPart.includes(':') ||
      pathPart.includes('//') ||
      pathPart.includes('\\')
    ) {
      return fallback;
    }
  } catch {
    return fallback;
  }

  return url;
}

/**
 * Extract a displayable message from an unknown error value.
 */
export function getErrorMessage(error: unknown, fallback = 'Request failed') {
  return error instanceof Error && error.message ? error.message : fallback;
}

/**
 * Copy text to the clipboard using the async Clipboard API with a DOM fallback.
 */
export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to execCommand fallback in restricted contexts.
  }

  if (typeof document === 'undefined') {
    return false;
  }

  const textArea = document.createElement('textarea');
  textArea.value = text;
  textArea.style.position = 'fixed';
  textArea.style.left = '-9999px';
  textArea.style.opacity = '0';
  document.body.appendChild(textArea);
  textArea.focus();
  textArea.select();
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    document.body.removeChild(textArea);
  }
}

export function safePrettyJson(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}
