import path from 'node:path';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  resolve: {
    alias: {
      '@': path.resolve(__dirname),
    },
  },
  test: {
    environment: 'jsdom',
    maxWorkers: 4,
    globals: true,
    setupFiles: ['./tests/setup.ts'],
  },
});
