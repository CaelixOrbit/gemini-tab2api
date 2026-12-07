import { defineConfig } from 'wxt';

export default defineConfig({
  manifest: {
    name: 'Gemini Tab2API',
    key: 'MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAvi0Nfu4WtEVzqmjihf2sJaAC9InjJ27ATt9oB6bQwfH+pgBaPiNqxpYMG6qjGbttbgiofPjn+pI4NBQTPOhC4mwyDUbnjO27vdOm/KPUhlzMDwp9lfTuGOX/GVsPzIrZfPTvDNF0tpIe/QsXGYdEcYXQZ2yTTip7cZ6aWd83CdVGsxAbUNNPaO2aJHv+h8wFmtORwRB2bRODVSQdS7rZRMV9IRFBwTlroM1pGu9LlOarOmjZ0sc9RYijE0oAGjxqkjyDyKZ4sMwdHdkT4xH2VodbvDFTDqjSe+CDTM4IqR/QTSclPHmqy2UJSpTJqfxESi0ZZ063PX/N8POz9vrNawIDAQAB',
    minimum_chrome_version: '116',
    permissions: ['tabs', 'alarms', 'storage'],
    host_permissions: ['https://gemini.google.com/*', 'http://127.0.0.1/*'],
  },
});
