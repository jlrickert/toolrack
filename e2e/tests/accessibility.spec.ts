import type { Page } from '@playwright/test';
import { test, expect } from '../harness/fixtures.ts';
import { findings } from '../harness/axe.ts';

// What axe finds does not depend on the engine that draws the page, so the
// sweeps run in one browser.
test.skip(({ browserName }) => browserName !== 'chromium', 'one browser is enough for a sweep');

/** Pages never to follow: they act, or are not pages. */
const skip = [/^\/logout/, /^\/static\//, /^\/api\//];

/**
 * Visits every page reachable by following links from `start`, in light and
 * dark, and returns what axe found on each, by page.
 */
async function sweep(page: Page, start: string, limit = 120): Promise<string[]> {
  const origin = new URL(page.url() === 'about:blank' ? await baseOf(page) : page.url()).origin;
  const seen = new Set<string>();
  const queue = [start];
  const found: string[] = [];
  while (queue.length > 0 && seen.size < limit) {
    const path = queue.shift()!;
    if (seen.has(path)) continue;
    seen.add(path);
    const res = await page.goto(path);
    if (!res || !res.ok()) {
      found.push(`${path}: answered ${res?.status()}`);
      continue;
    }
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      for (const f of await findings(page)) found.push(`${path} (${colorScheme}): ${f}`);
    }
    const links = await page.getByRole('link').evaluateAll((as) => as.map((a) => (a as HTMLAnchorElement).href));
    for (const href of links) {
      const url = new URL(href);
      if (url.origin !== origin || skip.some((r) => r.test(url.pathname))) continue;
      const next = url.pathname;
      if (!seen.has(next)) queue.push(next);
    }
  }
  return found;
}

async function baseOf(page: Page): Promise<string> {
  await page.goto('/');
  return page.url();
}

for (const who of ['admin', 'pat', 'sam', 'lee', 'kim']) {
  test(`every page ${who} reaches has no WCAG 2.2 A or AA finding, in light and dark`, async ({ as }) => {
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
