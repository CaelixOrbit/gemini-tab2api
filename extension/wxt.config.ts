import { defineConfig } from 'wxt';

export default defineConfig({
  manifest: {
    name: 'Gemini Tab2API',
    minimum_chrome_version: '116',
    permissions: ['tabs', 'alarms', 'storage'],
    host_permissions: ['https://gemini.google.com/*', 'http://127.0.0.1/*'],
  },
});
