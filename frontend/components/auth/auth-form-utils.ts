'use client';

import { useCallback, useEffect, useRef, useState } from 'react';

import { safeRedirectTarget } from '@/lib/utils';

const REDIRECT_STORAGE_KEY = 'redirect_after_login';
const EMAIL_REGEX = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export function isValidEmail(email: string): boolean {
  return EMAIL_REGEX.test(email);
}

export function parseConfigBool(
  value: string | undefined,
  fallback: boolean,
): boolean {
  if (value === undefined) return fallback;
  return value === 'true';
}

export function persistRedirectTarget(callbackUrl: string | null): void {
  if (!callbackUrl || typeof window === 'undefined') return;
  try {
    sessionStorage.setItem(
      REDIRECT_STORAGE_KEY,
      safeRedirectTarget(callbackUrl),
    );
  } catch {
    // Ignore storage quota / private mode failures.
  }
}

export function peekRedirectTarget(callbackUrl: string | null): string {
  let storedRedirect: string | null = null;
  if (typeof window !== 'undefined') {
    try {
      storedRedirect = sessionStorage.getItem(REDIRECT_STORAGE_KEY);
    } catch {
      storedRedirect = null;
    }
  }
  return safeRedirectTarget(callbackUrl || storedRedirect || '/');
}

export function consumeRedirectTarget(callbackUrl: string | null): string {
  let storedRedirect: string | null = null;
  if (typeof window !== 'undefined') {
    try {
      storedRedirect = sessionStorage.getItem(REDIRECT_STORAGE_KEY);
      if (storedRedirect) {
        sessionStorage.removeItem(REDIRECT_STORAGE_KEY);
      }
    } catch {
      storedRedirect = null;
    }
  }
  return safeRedirectTarget(callbackUrl || storedRedirect || '/');
}

export function useCooldown(initialSeconds = 0) {
  const [seconds, setSeconds] = useState(initialSeconds);

  useEffect(() => {
    if (seconds <= 0) return;
    const timer = setTimeout(() => setSeconds((prev) => prev - 1), 1000);
    return () => clearTimeout(timer);
  }, [seconds]);

  return [seconds, setSeconds] as const;
}

export function useCapChallenge() {
  const tokenRef = useRef<string | null>(null);
  const [capReady, setCapReady] = useState(false);
  const [capError, setCapError] = useState(false);
  const [capResetKey, setCapResetKey] = useState(0);

  const handleCapToken = useCallback((token: string) => {
    tokenRef.current = token;
    setCapReady(true);
    setCapError(false);
  }, []);

  const handleCapError = useCallback(() => {
    tokenRef.current = null;
    setCapReady(false);
    setCapError(true);
  }, []);

  const consumeCapHeaders = useCallback(
    (enabled: boolean): Record<string, string> | undefined => {
      if (!enabled || !tokenRef.current) return undefined;
      const token = tokenRef.current;
      tokenRef.current = null;
      setCapReady(false);
      return { 'X-Cap-Token': token };
    },
    [],
  );

  const resetCap = useCallback((enabled: boolean) => {
    if (!enabled) return;
    tokenRef.current = null;
    setCapReady(false);
    setCapResetKey((key) => key + 1);
  }, []);

  return {
    capReady,
    capError,
    capResetKey,
    handleCapToken,
    handleCapError,
    consumeCapHeaders,
    resetCap,
  };
}
