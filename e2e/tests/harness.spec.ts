import AxeBuilder from '@axe-core/playwright';
import { test, expect, watch } from '../harness/fixtures.ts';

// These prove the harness itself: a test that passes does so because the
// page is right, not because the guard or axe could not see.

test('the guard sees a script the CSP refuses', async ({ browser, server }) => {
  const context = await browser.newContext({ baseURL: server.url });
  const seen = await watch(context, [new URL(server.url).origin], []);
  const page = await context.newPage();
  await page.goto('/login');
  await page.addScriptTag({ content: 'document.title = "ran"' }).catch(() => {});
  await expect.poll(() => seen.join('\n')).toContain('the CSP refused');
  await expect(page).not.toHaveTitle('ran');
  await context.close();
});

test('axe runs under the server\'s CSP', async ({ page }) => {
  await page.goto('/login');
  const results = await new AxeBuilder({ page }).analyze();
  expect(results.passes.length).toBeGreaterThan(0);
});

test('fails on purpose, to see the failure report uploaded', async ({ page }) => {
  await page.goto('/login');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('not this');
});
