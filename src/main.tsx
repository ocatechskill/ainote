import { createRoot } from 'react-dom/client';

import App from './App';
import { initCoreBridge } from './core';
import { bridge } from './lib/core-bridge';
import './styles.css';

// Attach the Neutralino event listeners before init() opens the WebSocket, then render.
initCoreBridge();
bridge.init();

const container = document.getElementById('root');
if (!container) {
  throw new Error('Root element #root is missing from index.html');
}
createRoot(container).render(<App />);
