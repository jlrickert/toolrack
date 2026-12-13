import { test, expect, unique, speedAnimations } from '../harness/fixtures.ts';

// A notice is named in the address it is sent to after a change.
const saved = 'The change was saved.';
const stale = 'Some tools changed while you were looking and were left as they were. Read them again.';

/** Long enough for a notice to have gone, had nothing kept it. */
const pastItsStay = 400;

test('a notice after a change is a status, and the address no longer holds it', async ({ as }, info) => {
  const page = await as('pat');
  await page.goto('/@pat/racks');
  await page.getByRole('button', { name: 'New rack' }).click();
  await page.getByRole('dialog').getByRole('textbox', { name: 'Name' }).fill(unique(info, 'rack'));
  await page.getByRole('dialog').getByRole('button', { name: 'Make rack' }).click();
  await expect(page.getByRole('status')).toBeVisible();
  await expect(page).not.toHaveURL(/notice=/);
});

test('a notice moves nothing in the page', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/racks');
  const before = await page.getByRole('heading', { level: 1 }).boundingBox();
  await page.goto('/@pat/racks?notice=updated');
  await expect(page.getByRole('status').filter({ hasText: saved })).toBeVisible();
  expect(await page.getByRole('heading', { level: 1 }).boundingBox()).toEqual(before);
});

for (const reducedMotion of ['no-preference', 'reduce'] as const) {
  const motion = reducedMotion === 'reduce' ? 'less motion' : 'with motion';

  test(`a notice goes by itself (${motion})`, async ({ as }) => {
    const page = await as('pat');
    await page.emulateMedia({ reducedMotion });
    await page.goto('/@pat/racks?notice=updated');
    const toast = page.getByRole('status').filter({ hasText: saved });
    await expect(toast).toBeVisible();
    await speedAnimations(page, 1000);
    await expect(toast).toBeHidden();
  });

  test(`a notice stays while the pointer is on it (${motion})`, async ({ as }) => {
    const page = await as('pat');
    await page.emulateMedia({ reducedMotion });
    await page.goto('/@pat/racks?notice=updated');
    const toast = page.getByRole('status').filter({ hasText: saved });
    await toast.hover();
    await speedAnimations(page, 1000);
    await page.waitForTimeout(pastItsStay);
    await expect(toast).toBeVisible();
    await page.getByRole('heading', { level: 1 }).hover();
    await expect(toast).toBeHidden();
  });

  test(`a notice stays while the keyboard is on it (${motion})`, async ({ as }) => {
    const page = await as('pat');
    await page.emulateMedia({ reducedMotion });
    await page.goto('/@pat/racks?notice=updated');
    const toast = page.getByRole('status').filter({ hasText: saved });
    await toast.getByRole('button', { name: 'Close' }).focus();
    await speedAnimations(page, 1000);
    await page.waitForTimeout(pastItsStay);
    await expect(toast).toBeVisible();
    await page.getByRole('main').focus();
    await expect(toast).toBeHidden();
  });
}

test('a warning stays until it is closed', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/racks?notice=modes-stale');
  const toast = page.getByRole('status').filter({ hasText: stale });
  await expect(toast).toBeVisible();
  await speedAnimations(page, 1000);
  await page.waitForTimeout(pastItsStay);
  await expect(toast).toBeVisible();
  await toast.getByRole('button', { name: 'Close' }).click();
  await expect(toast).toHaveCount(0);
});

test('closing a notice takes it away, and loading the page again does not show it', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/racks?notice=updated');
  const toast = page.getByRole('status').filter({ hasText: saved });
  await toast.getByRole('button', { name: 'Close' }).click();
  await expect(toast).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Racks');
  await expect(toast).toHaveCount(0);
});

test.describe(() => {
  // A refused form is answered 422, which the browser reports on its console.
  test.use({ allowConsole: [/status of 422/] });

  test('a refusal is an alert by its form, not a notice', async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/racks');
    await page.getByRole('button', { name: 'New rack' }).click();
    const dialog = page.getByRole('dialog', { name: 'New rack' });
    await dialog.getByRole('textbox', { name: 'Name' }).fill('Not A Name');
    await dialog.getByRole('button', { name: 'Make rack' }).click();
    await expect(dialog.getByRole('alert')).toBeVisible();
    await expect(page.getByRole('status')).toHaveCount(0);
  });
});
