import { test, expect, unique } from '../harness/fixtures.ts';

test('a published connection opens to anyone signed out, without the rail, with its tools', async ({
  newContext,
}) => {
  const page = await (await newContext()).newPage();
  await page.goto('/public');
  await page.getByRole('region', { name: 'Published connections' }).getByRole('link', { name: '@kim/files' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('@kim/files');
  await expect(page.getByRole('navigation', { name: 'Pages' })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Tools' }).getByRole('rowheader')).toHaveCount(4);
  await expect(page.getByRole('link', { name: 'Sign in' }).last()).toHaveAttribute('href', /next=%2Fpublic%2F%40kim%2Ffiles/);
});

test("a published connection's page never shows where its server is or how it signs in", async ({
  as,
  newContext,
}) => {
  const kim = await as('kim');
  await kim.goto('/@kim/connections/files');
  const address = await kim.getByRole('definition').filter({ has: kim.getByRole('code') }).first().innerText();
  expect(address).toMatch(/^https?:\/\//);
  const { host, pathname } = new URL(address);

  const page = await (await newContext()).newPage();
  await page.goto('/public/@kim/files');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('@kim/files');
  const shown = await page.content();
  expect(shown).not.toContain(host);
  expect(shown).not.toContain(pathname);
  expect(shown.toLowerCase()).not.toContain('bearer');
});

test('the Publish dialog says what publishing gives away, and Cancel publishes nothing', async ({ as }) => {
  const lee = await as('lee');
  await lee.goto('/@lee/connections/tickets');
  await lee.getByRole('button', { name: 'Publish', exact: true }).click();
  const dialog = lee.getByRole('dialog');
  await expect(dialog).toContainText('never its address or its credential');
  await expect(dialog).toContainText('call every one of its tools as you, with your credential');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();
  await lee.goto('/public');
  await expect(lee.getByRole('heading', { level: 1 })).toHaveText('Published connections');
  await expect(lee.getByRole('link', { name: '@lee/tickets' })).toHaveCount(0);
});

test('a person adds a published connection to their namespace, under a name they choose', async ({ as }, info) => {
  const lee = await as('lee');
  const name = unique(info, 'files');
  await lee.goto('/public/@kim/files');
  await lee.getByRole('button', { name: 'Add to a namespace' }).click();
  const dialog = lee.getByRole('dialog');
  await dialog.getByRole('textbox').first().fill(name);
  await dialog.getByRole('button', { name: /@lee/ }).click();
  await lee.goto(`/@lee/connections/${name}`);
  await expect(lee.getByRole('heading', { level: 1 })).toHaveText(name);
  await expect(lee.getByRole('main')).toContainText('@kim/files');

  // What the test added goes again.
  await lee.getByRole('button', { name: 'Remove' }).click();
  await lee.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await expect(lee.getByRole('heading', { level: 1 })).toHaveText('Connections');
});
