import '@testing-library/jest-dom/vitest';

// input-otp（登录 OTP 组件）依赖 ResizeObserver，jsdom 未内置
class ResizeObserverMock {
  observe() {}
  unobserve() {}
  disconnect() {}
}
if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver =
    ResizeObserverMock as unknown as typeof ResizeObserver;
}

// Radix UI Select / Popover / Dialog 在 jsdom 中缺少指针捕获与滚动 API
if (typeof Element !== 'undefined') {
  Element.prototype.scrollIntoView ??= () => {};
}
if (typeof HTMLElement !== 'undefined') {
  HTMLElement.prototype.scrollIntoView ??= () => {};
  HTMLElement.prototype.hasPointerCapture ??= () => false;
  HTMLElement.prototype.setPointerCapture ??= () => {};
  HTMLElement.prototype.releasePointerCapture ??= () => {};
}

// CodeMirror 6 在 jsdom 中测量选区坐标依赖 Range.getClientRects / getBoundingClientRect
if (typeof Range !== 'undefined') {
  const emptyRect: DOMRect = {
    x: 0,
    y: 0,
    width: 0,
    height: 0,
    top: 0,
    right: 0,
    bottom: 0,
    left: 0,
    toJSON: () => ({}),
  };
  Range.prototype.getBoundingClientRect ??= () => emptyRect;
  Range.prototype.getClientRects ??= () =>
    ({
      length: 0,
      item: () => null,
      [Symbol.iterator]: function* () {},
    }) as unknown as DOMRectList;
}
