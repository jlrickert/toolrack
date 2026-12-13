import { test, expect } from '../harness/fixtures.ts';

// Every page works with scripts off, as whole pages. These run in the
// project whose browser has scripts off.
test.describe('with scripts off', { tag: '@noscript' }, () => {
  test.beforeEach(async ({}, info) => {
    expect(info.project.use.javaScriptEnabled, 'a browser with scripts off').toBe(false);
  });

  test('a person signs in through the sign-in page', async ({ page, server }) => {
    const lee = server.person('lee');
    await page.goto('/login');
    await page.getByLabel('Username').fill(lee.username);
    await page.getByLabel('Password').fill(lee.password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page).toHaveURL(/\/@lee$/);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Overview');
  });

  test('every page in the rail opens, as the current entry', async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat');
    const rail = page.getByRole('navigation', { name: 'Pages' });
    const names = await rail.getByRole('link').allTextContents();
    expect(names.length).toBeGreaterThan(1);
    for (const name of names) {
      await rail.getByRole('link', { name }).click();
      await expect(page.getByRole('heading', { level: 1 })).toHaveText(name);
      await expect(rail.getByRole('link', { name })).toHaveAttribute('aria-current', 'page');
    }
  });

  test('a filter narrows its list when Apply is pressed, and the address keeps it', async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/connections/calendar');
    const tools = page.getByRole('region', { name: 'Tools' });
    await expect(tools.getByRole('rowheader', { name: /create_event/ })).toBeVisible();
    await page.getByRole('searchbox', { name: 'Name or description' }).fill('list');
    await page.getByRole('button', { name: 'Apply' }).click();
    await expect(page).toHaveURL(/[?&]q=list\b/);
    await expect(tools.getByRole('rowheader', { name: /list_events/ })).toBeVisible();
    await expect(tools.getByRole('rowheader', { name: /create_event/ })).toHaveCount(0);
    await page.reload();
    await expect(page.getByRole('searchbox', { name: 'Name or description' })).toHaveValue('list');
    await expect(tools.getByRole('rowheader', { name: /create_event/ })).toHaveCount(0);
  });

  test("a filter's tabs are links that narrow the list", async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/connections');
    const tabs = page.getByRole('navigation', { name: 'Where the server is' });
    const list = page.getByRole('region', { name: 'Your connections' });
    await tabs.getByRole('link', { name: 'Relay' }).click();
    await expect(tabs.getByRole('link', { name: 'Relay' })).toHaveAttribute('aria-current', 'true');
    await expect(list.getByRole('link', { name: 'calendar' })).toHaveCount(0);
    await tabs.getByRole('link', { name: 'Custom' }).click();
    await expect(tabs.getByRole('link', { name: 'Custom' })).toHaveAttribute('aria-current', 'true');
    await expect(list.getByRole('link', { name: 'calendar' })).toBeVisible();
  });

  test('a dialog opens from its button, and Cancel closes it', async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/racks');
    await page.getByRole('button', { name: 'New rack' }).click();
    const dialog = page.getByRole('dialog', { name: 'New rack' });
    await expect(dialog).toBeVisible();
    await dialog.getByRole('button', { name: 'Cancel' }).click();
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
      await expect(dialog).toBeVisible();
      await expect(dialog.getByRole('textbox', { name: 'Name' })).toHaveValue('Not A Name');
      await expect(dialog.getByRole('alert')).toBeVisible();
    });
  });

  test('a help opens on a press, and Escape closes it', async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/racks');
    const help = page.getByText('A rack is a named set of your tools.');
    await expect(help).toBeHidden();
    await page.getByRole('button', { name: 'About racks' }).click();
    await expect(help).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(help).toBeHidden();
  });

  test("a rack's connection opens in place from its link", async ({ as }) => {
    const page = await as('pat');
    await page.goto('/@pat/racks/default');
    const list = page.getByRole('region', { name: 'Connections in this rack' });
    await expect(list.getByText('list_events')).toHaveCount(0);
    await list.getByRole('link', { name: 'calendar' }).click();
    await expect(page).toHaveURL(/[?&]open=calendar\b/);
    await expect(list.getByText('list_events').first()).toBeVisible();
  });
});
