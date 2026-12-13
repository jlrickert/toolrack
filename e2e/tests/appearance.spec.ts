import type { Page } from '@playwright/test';
import { test, expect } from '../harness/fixtures.ts';

/** Whether the page is drawn light or dark: the lightness of what is behind its text. */
async function drawn(page: Page): Promise<'light' | 'dark'> {
  return page.evaluate(() => {
    for (const element of [document.body, document.documentElement]) {
      const [r, g, b, a = 1] = getComputedStyle(element).backgroundColor.match(/[\d.]+/g)!.map(Number);
      if (a > 0) return (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255 > 0.5 ? 'light' : 'dark';
    }
    throw new Error('the page has no background');
  });
}

test('light or dark follows the system until one is chosen', async ({ page }) => {
  await page.goto('/login');
  await expect(page.getByRole('combobox', { name: 'Appearance' })).toHaveValue('system');
  for (const colorScheme of ['dark', 'light'] as const) {
    await page.emulateMedia({ colorScheme });
    await expect.poll(() => drawn(page)).toBe(colorScheme);
  }
});

test('a chosen appearance holds against the system, signed out, on the next page and after a reload', async ({
  page,
}) => {
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto('/login');
  await page.getByRole('combobox', { name: 'Appearance' }).selectOption({ label: 'Dark' });
  await expect.poll(() => drawn(page)).toBe('dark');
  await page.reload();
  await expect(page.getByRole('combobox', { name: 'Appearance' })).toHaveValue('dark');
  expect(await drawn(page)).toBe('dark');
  await page.goto('/public');
  expect(await drawn(page)).toBe('dark');
});

test('choosing System follows the system again', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.goto('/login');
  const menu = page.getByRole('combobox', { name: 'Appearance' });
  await menu.selectOption({ label: 'Light' });
  await expect.poll(() => drawn(page)).toBe('light');
  await menu.selectOption({ label: 'System' });
  await expect.poll(() => drawn(page)).toBe('dark');
  await page.reload();
  await expect(menu).toHaveValue('system');
  expect(await drawn(page)).toBe('dark');
});

test.describe(() => {
  // Changes a person's account, which other tests on a shared server see.
  test.use({ isolated: true });

  test("a theme a person sets is on every page they open, and not on anyone else's", async ({ as, newContext }) => {
    const kim = await as('kim');
    await kim.goto('/account');
    const theme = kim.getByRole('combobox', { name: 'Theme' });
    await theme.selectOption({ label: 'Gyrus' });
    await kim.getByRole('button', { name: 'Set theme' }).click();
    await expect(theme).toHaveValue('gyrus');
    const root = kim.locator('html');
    await expect(root).toHaveAttribute('data-theme', 'gyrus');
    await kim.getByRole('link', { name: 'toolrack' }).click();
    await expect(kim.getByRole('heading', { level: 1 })).toHaveText('Overview');
    await expect(root).toHaveAttribute('data-theme', 'gyrus');
    await kim.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Connections' }).click();
    await expect(kim.getByRole('heading', { level: 1 })).toHaveText('Connections');
    await expect(root).toHaveAttribute('data-theme', 'gyrus');

    const lee = await as('lee');
    await lee.goto('/');
    await expect(lee.getByRole('heading', { level: 1 })).toHaveText('Overview');
    await expect(lee.locator('html')).not.toHaveAttribute('data-theme');

    const nobody = await (await newContext()).newPage();
    await nobody.goto('/login');
    await expect(nobody.locator('html')).not.toHaveAttribute('data-theme');
  });
});
