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
  let axe = new AxeBuilder({ page }).withTags(tags);
  if (within) axe = axe.include(within);
  const { violations } = await axe.analyze();
  const found = violations.map(
    (v) => `${v.id} (${v.impact}): ${v.help}\n  ${v.nodes.map((n) => n.target.join(' ')).join('\n  ')}`,
  );
  expect(found, `accessibility of ${new URL(page.url()).pathname}`).toEqual([]);
}
