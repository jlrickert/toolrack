import type { Page } from '@playwright/test';
import { test, expect } from '../harness/fixtures.ts';

const calendar = '/@pat/connections/calendar';

function tools(page: Page) {
  const region = page.getByRole('region', { name: 'Tools' });
  return {
    box: page.getByRole('searchbox', { name: 'Name or description' }),
    tool: (name: string) => region.getByRole('rowheader', { name: new RegExp(`^${name}\\b`) }),
  };
}

test('typing in a filter narrows its list after a pause, with nothing to press', async ({ as }) => {
  const page = await as('pat');
  // An installed clock still runs with the real one: pause it, or a slow
  // browser lets the pause pass between the last key and the check.
  await page.clock.install({ time: new Date('2026-01-01T00:00:00Z') });
  await page.goto(calendar);
  await page.clock.pauseAt(new Date('2026-01-01T00:01:00Z'));
  const { box, tool } = tools(page);
  await box.pressSequentially('list');
  await page.clock.runFor(200);
  await expect(tool('create_event')).toBeVisible();
  await expect(page).not.toHaveURL(/q=/);
  await page.clock.resume();
  await expect(tool('create_event')).toHaveCount(0);
  await expect(tool('list_events')).toBeVisible();
  await expect(page).toHaveURL(/[?&]q=list\b/);
});

test('the box keeps the focus and all that was typed, a trailing space too, while its list changes', async ({ as }) => {
  const page = await as('pat');
  await page.goto(calendar);
  const { box, tool } = tools(page);
  await box.pressSequentially('list ');
  await expect(tool('create_event')).toHaveCount(0);
  await expect(page).toHaveURL(/[?&]q=list\b/);
  await expect(box).toBeFocused();
  await expect(box).toHaveValue('list ');
  await box.pressSequentially('e');
  await expect(box).toHaveValue('list e');
});

test('the address follows the filter without adding to the history, and a reload keeps it', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat');
  await page.goto(calendar);
  const { box, tool } = tools(page);
  await box.pressSequentially('lis');
  await expect(page).toHaveURL(/[?&]q=lis\b/);
  await box.pressSequentially('t');
  await expect(page).toHaveURL(/[?&]q=list\b/);
  await page.reload();
  await expect(box).toHaveValue('list');
  await expect(tool('create_event')).toHaveCount(0);
  await page.goBack();
  await expect(page).toHaveURL(/\/@pat$/);
});

test("changing a filter's menu narrows its list", async ({ as }) => {
  const page = await as('pat');
  await page.goto(calendar);
  const { tool } = tools(page);
  await page.getByRole('combobox', { name: 'Show' }).selectOption({ label: 'Gone from the server' });
  await expect(tool('list_events')).toHaveCount(0);
  await expect(page).toHaveURL(/[?&]state=/);
});

test("a filter's tabs narrow its list and keep what was typed", async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/connections');
  const box = page.getByRole('searchbox', { name: 'Name or server' });
  const tabs = page.getByRole('navigation', { name: 'Where the server is' });
  const list = page.getByRole('region', { name: 'Your connections' });
  await box.pressSequentially('cal');
  await expect(page).toHaveURL(/[?&]q=cal\b/);
  await tabs.getByRole('link', { name: 'Relay' }).click();
  await expect(tabs.getByRole('link', { name: 'Relay' })).toHaveAttribute('aria-current', 'true');
  await expect(list.getByRole('link', { name: 'calendar' })).toHaveCount(0);
  await expect(box).toHaveValue('cal');
  await expect(page).toHaveURL(/[?&]kind=relay\b/);
  await expect(page).toHaveURL(/[?&]q=cal\b/);
  await tabs.getByRole('link', { name: 'Custom' }).click();
  await expect(list.getByRole('link', { name: 'calendar' })).toBeVisible();
});

test('Clear empties the filter and shows the whole list, and nothing beside it moves', async ({ as }) => {
  const page = await as('pat');
  await page.goto('/@pat/connections');
  const box = page.getByRole('searchbox', { name: 'Name or server' });
  const tabs = page.getByRole('navigation', { name: 'Where the server is' });
  const list = page.getByRole('region', { name: 'Your connections' });
  const before = { box: await box.boundingBox(), tabs: await tabs.boundingBox() };
  await box.pressSequentially('nothing has this name');
  await expect(list.getByRole('link', { name: 'calendar' })).toHaveCount(0);
  const clear = page.getByRole('link', { name: 'Clear' });
  await expect(clear).toBeVisible();
  expect({ box: await box.boundingBox(), tabs: await tabs.boundingBox() }).toEqual(before);
  await clear.click();
  await expect(clear).toHaveCount(0);
  await expect(box).toHaveValue('');
  await expect(list.getByRole('link', { name: 'calendar' })).toBeVisible();
  await expect(page).not.toHaveURL(/q=/);
  expect({ box: await box.boundingBox(), tabs: await tabs.boundingBox() }).toEqual(before);
});

test.describe(() => {
  // htmx reports a request it gave up on as an error on the console.
  test.use({ allowConsole: [/^htmx:(sendAbort|afterRequest),/] });

  test('a newer filter replaces one still on its way', async ({ as }) => {
    const page = await as('pat');
    await page.goto(calendar);
    const { box, tool } = tools(page);
    // The first answer is slow, so the next is asked for while it is on its way.
    const slow = 1500;
    let first = true;
    await page.route(/\/connections\/calendar\?/, async (route) => {
      if (first) {
        first = false;
        await new Promise((r) => setTimeout(r, slow));
      }
      await route.continue().catch(() => {});
    });
    const asked = page.waitForRequest(/[?&]q=create\b/);
    await box.fill('create');
    const older = await asked;
    const given = page.waitForEvent('requestfailed', (r) => r === older);
    await box.fill('list');
    // The browser gives up the older request: it was replaced, not queued.
    await given;
    await expect(tool('list_events')).toBeVisible();
    await expect(tool('create_event')).toHaveCount(0);
    // Past the time the first answer would have come.
    await page.waitForTimeout(slow);
    await expect(tool('list_events')).toBeVisible();
    await expect(tool('create_event')).toHaveCount(0);
    await expect(page).toHaveURL(/[?&]q=list\b/);
  });
});
