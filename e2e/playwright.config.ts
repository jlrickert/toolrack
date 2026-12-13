import { defineConfig, devices } from '@playwright/test';

const ci = !!process.env.CI;

// Tests tagged @noscript say what a page does with scripts off; they run
// in a project of their own, and only there.
const noscript = /@noscript/;

export default defineConfig({
  testDir: 'tests',
  globalSetup: './harness/global-setup.ts',
  fullyParallel: true,
  forbidOnly: ci,
  retries: ci ? 1 : 0,
  workers: ci ? 4 : undefined,
  reporter: ci
    ? [['list'], ['html', { open: 'never' }], ['github']]
    : [['list'], ['html', { open: 'never' }]],
  use: {
    // The address comes from the server each worker starts; see harness.
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    locale: 'en-US',
    timezoneId: 'UTC',
    serviceWorkers: 'block',
  },
  projects: [
    { name: 'chromium', use: { ...devices['Desktop Chrome'] }, grepInvert: noscript },
    { name: 'firefox', use: { ...devices['Desktop Firefox'] }, grepInvert: noscript },
    {
      name: 'chromium-noscript',
      use: { ...devices['Desktop Chrome'], javaScriptEnabled: false },
      grep: noscript,
    },
  ],
});
