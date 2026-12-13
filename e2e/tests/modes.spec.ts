import type { Page } from '@playwright/test';
import { test, expect } from '../harness/fixtures.ts';

/**
 * Includes the calendar connection in a rack of pat's, at the starting mode
 * off, and opens the calendar's page in the rack.
 */
async function calendarIn(page: Page, rack: string): Promise<void> {
  await page.goto(`/@pat/racks/${rack}`);
  await page.getByRole('button', { name: 'Include a connection' }).click();
  const include = page.getByRole('dialog', { name: 'Include a connection' });
  await include.getByRole('combobox', { name: 'Connection' }).selectOption({ label: 'calendar' });
  await include.getByRole('combobox', { name: 'Starting mode' }).selectOption({ label: 'off' });
  await include.getByRole('button', { name: 'Include' }).click();
  await expect(page).toHaveURL(new RegExp(`/@pat/racks/${rack}/connections/calendar$`));
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('calendar');
}

const modes = (page: Page, tool: string) => page.getByRole('group', { name: `Mode of ${tool}` });

test('each mode is a button named by its word, and one is pressed', async ({ as, newRack }) => {
  const page = await as('pat');
  const rack = await newRack(page, 'pat');
  await calendarIn(page, rack);
  await expect(modes(page, 'list_events')).toMatchAriaSnapshot(`
    - group "Mode of list_events":
      - button "Auto" [pressed]
      - button "Direct"
      - button "Draft"
      - button "Custom" [disabled]
      - button "Off"
  `);
});

test('pressing a mode saves it for that tool alone, keeps the keyboard on it, and the page stays where it was', async ({
  as,
  newRack,
}) => {
  const page = await as('pat');
  const rack = await newRack(page, 'pat');
  await calendarIn(page, rack);
  const draft = modes(page, 'list_events').getByRole('button', { name: 'Draft' });
  await draft.scrollIntoViewIfNeeded();
  const before = await draft.boundingBox();
  await draft.click();
  await expect(modes(page, 'list_events').getByRole('button', { name: 'Draft', pressed: true })).toBeVisible();
  await expect(modes(page, 'list_events').getByRole('button', { name: 'Auto', pressed: false })).toBeVisible();
  await expect(modes(page, 'create_event').getByRole('button', { name: 'Auto', pressed: true })).toBeVisible();
  await expect(draft).toBeFocused();
  // Up and down: the column beside it can widen for a draft tool's Raise.
  expect((await draft.boundingBox())?.y).toBe(before?.y);
  await page.reload();
  await expect(modes(page, 'list_events').getByRole('button', { name: 'Draft', pressed: true })).toBeVisible();
});

test("the rack's counts follow a mode as it is pressed", async ({ as, newRack }) => {
  const page = await as('pat');
  const rack = await newRack(page, 'pat');
  await calendarIn(page, rack);
  await expect(page.getByText(/can call 0 direct and put 0 draft/)).toBeVisible();
  await modes(page, 'list_events').getByRole('button', { name: 'Direct' }).click();
  await expect(page.getByText(/can call 1 direct and put 0 draft/)).toBeVisible();
  await modes(page, 'create_event').getByRole('button', { name: 'Draft' }).click();
  await expect(page.getByText(/can call 1 direct and put 1 draft/)).toBeVisible();
});

test('the starting mode is pressed the same way, and applies to every tool not set apart', async ({ as, newRack }) => {
  const page = await as('pat');
  const rack = await newRack(page, 'pat');
  await calendarIn(page, rack);
  const starting = page.getByRole('group', { name: 'Starting mode' });
  await starting.getByRole('button', { name: 'Draft' }).click();
  await expect(starting.getByRole('button', { name: 'Draft', pressed: true })).toBeVisible();
  await expect(page.getByText(/can call 0 direct and put 3 draft/)).toBeVisible();
});

test.describe('the rule editor', () => {
  async function openRule(page: Page, tool: string) {
    await page.getByRole('button', { name: `Rule of ${tool}` }).click();
    const editor = page.getByRole('dialog');
    await expect(editor.getByRole('heading', { name: `Rule of ${tool}` })).toBeVisible();
    return {
      editor,
      rule: editor.getByRole('textbox', { name: 'Rule' }),
      submit: editor.getByRole('button', { name: 'Submit as a version' }),
    };
  }

  test('Submit cannot be pressed while the rule is empty or its last check failed', async ({ as, newRack }) => {
    const page = await as('pat');
    const rack = await newRack(page, 'pat');
    await calendarIn(page, rack);
    const { editor, rule, submit } = await openRule(page, 'list_events');
    await expect(submit).toBeDisabled();
    await rule.fill('args.from ==');
    await expect(editor.getByRole('status')).not.toBeEmpty();
    await expect(submit).toBeDisabled();
    await rule.fill('args.from == "2026-01-01T00:00:00Z"');
    await expect(submit).toBeEnabled();
    await rule.fill('');
    await expect(submit).toBeDisabled();
  });

  test('a working copy is kept for the person, and is there on another page', async ({ as, newRack }) => {
    const page = await as('pat');
    const rack = await newRack(page, 'pat');
    await calendarIn(page, rack);
    const { rule, submit } = await openRule(page, 'list_events');
    await rule.fill('args.from == "2026-01-01T00:00:00Z"');
    await expect(submit).toBeEnabled();
    const other = await page.context().newPage();
    await other.goto(`/@pat/racks/${rack}/connections/calendar`);
    const again = await openRule(other, 'list_events');
    await expect(again.rule).toHaveValue('args.from == "2026-01-01T00:00:00Z"');
  });

  test('a submitted rule is a version, and using it makes the tool custom', async ({ as, newRack }) => {
    const page = await as('pat');
    const rack = await newRack(page, 'pat');
    await calendarIn(page, rack);
    const { editor, rule, submit } = await openRule(page, 'list_events');
    await rule.fill('args.from == "2026-01-01T00:00:00Z"');
    await submit.click();
    const versions = editor.getByRole('region', { name: 'Versions of the rule' });
    await expect(versions.getByRole('rowheader', { name: '1', exact: true })).toBeVisible();
    await versions.getByRole('button', { name: 'Use version 1' }).click();
    await expect(modes(page, 'list_events').getByRole('button', { name: 'Custom', pressed: true })).toBeVisible();
  });
});
