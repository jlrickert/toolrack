import type { Page } from '@playwright/test';
import { test, expect, unique } from '../harness/fixtures.ts';

/** Makes a rack of pat's through the New rack dialog, and is on its page after. */
async function makeRack(page: Page, name: string): Promise<void> {
  await page.goto('/@pat/racks');
  await page.getByRole('button', { name: 'New rack' }).click();
  const dialog = page.getByRole('dialog', { name: 'New rack' });
  await dialog.getByRole('textbox', { name: 'Name' }).fill(name);
  await dialog.getByRole('button', { name: 'Make rack' }).click();
  await expect(dialog).toBeHidden();
  await page.goto(`/@pat/racks/${name}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(name);
}

test('a dialog that asks for a value opens with its field focused', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/racks');
  await page.getByRole('button', { name: 'New rack' }).click();
  await expect(page.getByRole('dialog', { name: 'New rack' }).getByRole('textbox', { name: 'Name' })).toBeFocused();
});

test('a dialog that confirms opens with Cancel focused, and Escape closes it with nothing done', async ({
  as,
}, info) => {
  const page = await as('pat');
  const name = unique(info, 'rack');
  await makeRack(page, name);
  await page.getByRole('button', { name: 'Remove' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await page.reload();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(name);
});

test('confirming in a dialog does what it says', async ({ as }, info) => {
  const page = await as('pat');
  const name = unique(info, 'rack');
  await makeRack(page, name);
  await page.getByRole('button', { name: 'Remove' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Racks');
  await expect(page.getByRole('region', { name: 'Racks' }).getByRole('link', { name })).toHaveCount(0);
  expect((await page.request.get(`/@pat/racks/${name}`)).status()).toBe(404);
});

test("a link to a dialog's name opens it, and the name leaves the address", async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/racks#new-rack');
  await expect(page.getByRole('dialog', { name: 'New rack' })).toBeVisible();
  await expect(page).toHaveURL(/\/@pat\/racks$/);
});

test('a dialog opened from a link stays closed once closed, when the list beside it changes', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/connections#new-connection');
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole('searchbox', { name: 'Name or server' }).fill('cal');
  await expect(page).toHaveURL(/[?&]q=cal\b/);
  await expect(page.getByRole('region', { name: 'Your connections' }).getByRole('link', { name: 'calendar' })).toBeVisible();
  await expect(dialog).toBeHidden();
});

test.describe(() => {
  // A refused form is answered 422, which the browser reports on its console.
  test.use({ allowConsole: [/status of 422/] });

  test('a refused form comes back with its dialog open, why inside it and what was typed', async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/racks');
    await page.getByRole('button', { name: 'New rack' }).click();
    const dialog = page.getByRole('dialog', { name: 'New rack' });
    await dialog.getByRole('textbox', { name: 'Name' }).fill('Not A Name');
    await dialog.getByRole('button', { name: 'Make rack' }).click();
    await expect(dialog.getByRole('alert')).toBeVisible();
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole('textbox', { name: 'Name' })).toHaveValue('Not A Name');
    // Open as a dialog is when its button opens it: over the page, which
    // cannot be used behind it.
    await expect.poll(() => dialog.evaluate((d) => d.matches(':modal'))).toBe(true);
  });
});
