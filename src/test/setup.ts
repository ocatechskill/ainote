// Vitest setup file for jsdom environment.
// Matches browser globals that @neutralinojs/lib and the renderer expect.

declare global {
  // @neutralinojs/lib dispatches CustomEvents on window; jsdom supports this.
  const crypto: {
    randomUUID(): string;
  };
}

export {};
