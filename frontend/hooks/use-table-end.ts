import { useEffect, useRef } from 'react';

// Observe the end of the table, not the surrounding page.
export function useTableEnd(enabled: boolean, load: () => void) {
  const scroll = useRef<HTMLDivElement>(null);
  const sentinel = useRef<HTMLTableRowElement>(null);
  useEffect(() => {
    const root = scroll.current,
      target = sentinel.current;
    if (
      !enabled ||
      !root ||
      !target ||
      typeof IntersectionObserver === 'undefined'
    )
      return;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (entry.isIntersecting) load();
      },
      { root },
    );
    observer.observe(target);
    return () => observer.disconnect();
  }, [enabled, load]);
  return { scroll, sentinel };
}
