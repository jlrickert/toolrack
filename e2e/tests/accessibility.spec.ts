import type { Page } from '@playwright/test';
import { test, expect } from '../harness/fixtures.ts';
import { findings } from '../harness/axe.ts';

// What axe finds does not depend on the engine that draws the page, so the
// sweeps run in one browser.
test.skip(({ browserName }) => browserName !== 'chromium', 'one browser is enough for a sweep');

/** Pages never to follow: they act, or are not pages. */
const skip = [/^\/logout/, /^\/static\//, /^\/api\//];

const schemes = ['light', 'dark'] as const;

/**
 * What axe finds on the page as it is, and with each of its dialogs open in
 * turn, in light and in dark.
 */
async function check(page: Page, path: string): Promise<string[]> {
  const found: string[] = [];
  for (const colorScheme of schemes) {
    await page.emulateMedia({ colorScheme });
    for (const f of await findings(page)) found.push(`${path} (${colorScheme}): ${f}`);
    // The buttons that open a dialog, by their place among the page's buttons.
    const opens = await page
      .getByRole('button')
      .evaluateAll((bs) =>
        bs.flatMap((b, i) => (b.getAttribute('command') === 'show-modal' && b.checkVisibility() ? [i] : [])),
      );
    for (const i of opens) {
      const button = page.getByRole('button').nth(i);
      const name = await button.textContent();
      await button.click();
      const dialog = page.getByRole('dialog');
      await expect(dialog, `the dialog ${name} opens on ${path}`).toBeVisible();
      for (const f of await findings(page)) found.push(`${path} with ${name?.trim()} open (${colorScheme}): ${f}`);
      await page.keyboard.press('Escape');
      await expect(dialog).toHaveCount(0);
    }
  }
  return found;
}

/**
 * Visits every page reachable by following links from `start` and returns
 * what axe found on each, by page.
 */
async function sweep(page: Page, start: string, limit = 120): Promise<string[]> {
  const seen = new Set<string>();
  const queue = [start];
  const found: string[] = [];
  let origin = '';
  while (queue.length > 0 && seen.size < limit) {
    const path = queue.shift()!;
    if (seen.has(path)) continue;
    seen.add(path);
    const res = await page.goto(path);
    origin ||= new URL(page.url()).origin;
    if (!res || !res.ok()) {
      found.push(`${path}: answered ${res?.status()}`);
      continue;
    }
    found.push(...(await check(page, path)));
    const links = await page.getByRole('link').evaluateAll((as) => as.map((a) => (a as HTMLAnchorElement).href));
    for (const href of links) {
      const url = new URL(href);
      if (url.origin !== origin || skip.some((r) => r.test(url.pathname))) continue;
      if (!seen.has(url.pathname)) queue.push(url.pathname);
    }
  }
  return found;
}

for (const who of ['admin', 'pat', 'sam', 'lee', 'kim']) {
  test(`every page ${who} reaches has no WCAG 2.2 A or AA finding, in light and dark, with each dialog open`, async ({
    as,
  }) => {
    test.setTimeout(300_000);
    const page = await as(who);
    expect(await sweep(page, '/')).toEqual([]);
  });
}

test('every page anyone reaches signed out has no WCAG 2.2 A or AA finding, in light and dark', async ({ page }) => {
  test.setTimeout(120_000);
  const found: string[] = [];
  for (const start of ['/login', '/public']) found.push(...(await sweep(page, start)));
  expect(found).toEqual([]);
});

test.describe(() => {
  // Changing the administrator's theme would change the pages of the other
  // tests on a shared server.
  test.use({ isolated: true });

  test('the component gallery has no WCAG 2.2 A or AA finding in any theme, in light and dark', async ({ as }) => {
    test.setTimeout(300_000);
    const page = await as('admin');
    await page.goto('/account');
    const theme = page.getByRole('combobox', { name: 'Theme' });
    const themes = await theme
      .getByRole('option')
      .evaluateAll((os) => os.map((o) => ({ value: (o as HTMLOptionElement).value, label: o.textContent!.trim() })));
    expect(themes.length).toBeGreaterThan(1);
    const found: string[] = [];
    for (const { value, label } of themes) {
      await page.goto('/account');
      await theme.selectOption({ label });
      await page.getByRole('button', { name: 'Set theme' }).click();
      await expect(theme).toHaveValue(value);
      await page.goto('/admin/components');
      // The default theme is the one a page has with no data-theme.
      if (value) await expect(page.locator('html')).toHaveAttribute('data-theme', value);
      else await expect(page.locator('html')).not.toHaveAttribute('data-theme');
      for (const f of await check(page, '/admin/components')) found.push(`${label}: ${f}`);
    }
    expect(found).toEqual([]);
  });
});
