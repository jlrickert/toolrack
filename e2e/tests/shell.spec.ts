import { test, expect } from '../harness/fixtures.ts';

test('following a link in the rail loads only the content: the address, the title and the current entry follow it', async ({
  as,
}) => {
  const page = await as('pat');
  await page.goto('/@pat');
  // Something only this load of the page has, gone if the page loads again.
  await page.evaluate(() => Object.assign(window, { sameLoad: true }));
  const rail = page.getByRole('navigation', { name: 'Pages' });
  await rail.getByRole('link', { name: 'Connections' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Connections');
  await expect(page).toHaveURL(/\/@pat\/connections$/);
  await expect(page).toHaveTitle('Connections - toolrack');
  await expect(rail.getByRole('link', { name: 'Connections' })).toHaveAttribute('aria-current', 'page');
  await expect(rail.getByRole('link', { name: 'Overview' })).not.toHaveAttribute('aria-current');
  expect(await page.evaluate(() => 'sameLoad' in window)).toBe(true);
});

test('after following a link, the keyboard is in the content', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat');
  await page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Calls' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Calls');
  await expect(page.getByRole('main')).toBeFocused();
});

test('going back after following a link shows the page before', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat');
  await page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Racks' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Racks');
  await page.goBack();
  await expect(page).toHaveURL(/\/@pat$/);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Overview');
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Overview' })).toHaveAttribute(
    'aria-current',
    'page',
  );
});

test('the skip link takes the keyboard to the content', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('link', { name: 'Skip to the content' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('main')).toBeFocused();
});

test("the rail lists a namespace's pages, then the account, each a named navigation", async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat');
  await expect(page.locator('body')).toMatchAriaSnapshot(`
    - navigation "Pages":
      - list:
        - listitem:
          - link "Overview"
        - listitem:
          - link "Connections"
        - listitem:
          - link "Racks"
        - listitem:
          - link "Relays"
        - listitem:
          - link "Drafts"
        - listitem:
          - link "Calls"
    - navigation "Your account":
      - list:
        - listitem:
          - link "Account"
  `);
});

test('only an administrator is offered Administration', async ({ as }) => {
  const admin = await as('admin');
  await admin.goto('/');
  await expect(admin.getByRole('link', { name: 'Administration' })).toBeVisible();
  const pat = await as('pat');
  await pat.goto('/');
  await expect(pat.getByRole('heading', { level: 1 })).toHaveText('Overview');
  await expect(pat.getByRole('link', { name: 'Administration' })).toHaveCount(0);
});

test('the namespace switcher says which namespace the page is in, and opens to the others', async ({ as }) => {
  const page = await as('admin');
  await page.goto('/');
  const switcher = page.getByRole('navigation', { name: 'Namespaces' });
  await expect(switcher.getByRole('link')).toHaveCount(0);
  // The switcher is a disclosure, which has no role to find it by; what it
  // says comes before the links it holds.
  await switcher.getByText('@admin').first().click();
  await expect(switcher.getByRole('link', { name: '@admin' })).toHaveAttribute('aria-current', 'true');
  await switcher.getByRole('link', { name: 'All namespaces' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Namespaces');
});
