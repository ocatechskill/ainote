import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// The production build writes directly into Neutralino's resources directory,
// so `neu run --disable-auto-reload` serves the built app with no dev server.
export default defineConfig({
  plugins: [react()],
  base: './',
  build: {
    outDir: 'resources',
    emptyOutDir: true,
    target: 'es2022',
    sourcemap: false,
  },
});
