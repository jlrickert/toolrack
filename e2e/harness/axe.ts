import AxeBuilder from '@axe-core/playwright';
import { expect, type Page } from '@playwright/test';

/** WCAG 2.2, levels A and AA. */
const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

/**
 * Fails when axe finds anything on the page, or in the part of it named by
 * `within`, against WCAG 2.2 A and AA. Nothing is excluded: a finding is
 * fixed in the page.
 */
export async function expectAccessible(page: Page, within?: string): Promise<void> {
  expect(await findings(page, within), `accessibility of ${new URL(page.url()).pathname}`).toEqual([]);
}

/** What axe finds on the page, one line per rule with the elements it found. */
export async function findings(page: Page, within?: string): Promise<string[]> {
  // Colors part way through a transition are not what the page shows: a
  // button's background fading after the color scheme changed, say.
  await page.evaluate(() =>
    Promise.all(
      document
        .getAnimations()
        .filter((a) => a instanceof CSSTransition)
        .map((a) => a.finished.catch(() => undefined)),
    ),
  );
  let axe = new AxeBuilder({ page }).withTags(tags);
  if (within) axe = axe.include(within);
  const { violations } = await axe.analyze();
  return violations.map(
    (v) => `${v.id} (${v.impact}): ${v.help}\n  ${v.nodes.map((n) => n.target.join(' ')).join('\n  ')}`,
  );
}
