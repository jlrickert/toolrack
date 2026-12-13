import type { Page } from '@playwright/test';
import { test, expect } from '../harness/fixtures.ts';

/** The help of the Racks page: its button, and its explanation. */
async function racksHelp(page: Page) {
  await page.goto('/@pat/racks');
  return {
    button: page.getByRole('button', { name: 'About racks' }),
    text: page.getByText('A rack is a named set of your tools.'),
  };
}

/** Longer than the help waits before it closes after the pointer leaves. */
const pastLeaving = 600;

test("a section's help opens on a press, and Escape closes it", async ({ as }) => {
  const { button, text } = await racksHelp(await as('pat'));
  await expect(text).toBeHidden();
  await button.click();
  await expect(text).toBeVisible();
  await button.page().keyboard.press('Escape');
  await expect(text).toBeHidden();
});

test('a press elsewhere closes a help, and so does a second press of its button', async ({ as }) => {
  const page = await as('pat');
  const { button, text } = await racksHelp(page);
  await button.click();
  await expect(text).toBeVisible();
  await page.getByRole('heading', { level: 1 }).click();
  await expect(text).toBeHidden();
  await button.click();
  await expect(text).toBeVisible();
  await button.click();
  await expect(text).toBeHidden();
});

test('a help opens from the keyboard', async ({ as }) => {
  const page = await as('pat');
  const { button, text } = await racksHelp(page);
  await button.focus();
  await page.keyboard.press('Enter');
  await expect(text).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(text).toBeHidden();
});

test('resting the pointer on the ? shows its help, and leaving closes it', async ({ as }) => {
  const page = await as('pat');
  const { button, text } = await racksHelp(page);
  await button.hover();
  await expect(text).toBeVisible();
  await page.getByRole('heading', { level: 1 }).hover();
  await expect(text).toBeHidden();
});

test('a help pressed open stays when the pointer leaves', async ({ as }) => {
  const page = await as('pat');
  const { button, text } = await racksHelp(page);
  await button.click();
  await page.getByRole('heading', { level: 1 }).hover();
  await page.waitForTimeout(pastLeaving);
  await expect(text).toBeVisible();
});

test('a help pressed open is open again after the part it is in is replaced', async ({ as }) => {
  test.setTimeout(30_000);
  const page = await as('admin');
  await page.goto('/admin');
  const text = page.getByText('Totals for everyone.');
  await page.getByRole('button', { name: 'About these totals' }).click();
  await expect(text).toBeVisible();
  // Marks this explanation, so the one after the part is replaced is known.
  await text.evaluate((e) => e.setAttribute('data-before', ''));
  // The status part is asked for again every five seconds.
  await expect
    .poll(() => text.evaluate((e) => !e.closest('[data-before]') && e.checkVisibility()), { timeout: 15_000 })
    .toBe(true);
});
