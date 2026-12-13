import { test as base, expect } from '../harness/fixtures.ts';

/** An agent with the administrator's token, writing drafts in their default rack. */
interface Agent {
  /** Calls a tool through the agent endpoint, and returns what it said. */
  call(tool: string, args: object): Promise<{ text: string; isError?: boolean }>;
  /** Opens a draft with these steps, and returns its id. */
  draft(title: string, steps: { tool: string; arguments: object }[]): Promise<number>;
}

const test = base.extend<{ agent: Agent }>({
  agent: async ({ request, server }, use) => {
    const opened: number[] = [];
    const call: Agent['call'] = async (tool, args) => {
      const res = await request.post('/api/v1/mcp', {
        headers: { Authorization: `Bearer ${server.token}`, Accept: 'application/json, text/event-stream' },
        data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: tool, arguments: args } },
      });
      expect(res.ok()).toBe(true);
      const { result } = await res.json();
      return { text: result.content[0].text, isError: result.isError };
    };
    await use({
      call,
      async draft(title, steps) {
        const { draft } = JSON.parse((await call('toolrack__draft_open', { title, summary: 'Lists files, then reads one.' })).text);
        opened.push(draft);
        for (const step of steps) {
          const added = await call('toolrack__draft_add_step', { draft, ...step });
          expect(added.isError, added.text).toBeFalsy();
        }
        return draft;
      },
    });
    // A rack holds only so many open drafts. One that was applied is closed,
    // and refuses this.
    for (const draft of opened) await call('toolrack__draft_discard', { draft });
  },
});

const steps = [
  { tool: 'kims-files__list_files', arguments: {} },
  { tool: 'kims-files__read_file', arguments: { path: 'notes.txt' } },
];

test("what an agent writes is shown as it wrote it, never as the page's markup", async ({ as, agent }) => {
  const id = await agent.draft('Tidy <b>the</b> notes', steps);
  const page = await as('admin');
  await page.goto(`/@admin/drafts/${id}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Tidy <b>the</b> notes');
});

test.describe(() => {
  // A refused apply is answered 422, which the browser reports on its console.
  test.use({ allowConsole: [/status of 422/] });

  test('applying with no step ticked is refused, and nothing runs', async ({ as, agent }) => {
    const id = await agent.draft('Nothing ticked', steps);
    const page = await as('admin');
    await page.goto(`/@admin/drafts/${id}`);
    for (const box of await page.getByRole('checkbox', { name: /^Run this step/ }).all()) await box.uncheck();
    await page.getByRole('button', { name: 'Apply', exact: true }).click();
    await page.getByRole('dialog', { name: 'Apply this draft?' }).getByRole('button', { name: 'Apply draft' }).click();
    await expect(page.getByRole('alert')).toBeVisible();
    await page.reload();
    await expect(page.getByRole('heading', { level: 3, name: /kims-files__list_files/ })).toContainText('waiting for you');
  });

  test('a draft the agent changed after it was read is not applied, and the new one is shown', async ({
    as,
    agent,
  }) => {
    const id = await agent.draft('Changed while read', steps);
    const page = await as('admin');
    await page.goto(`/@admin/drafts/${id}`);
    await expect(page.getByRole('checkbox', { name: /^Run this step/ })).toHaveCount(2);
    await agent.call('toolrack__draft_add_step', { draft: id, tool: 'kims-files__list_files', arguments: {} });
    await page.getByRole('button', { name: 'Apply', exact: true }).click();
    await page.getByRole('dialog', { name: 'Apply this draft?' }).getByRole('button', { name: 'Apply draft' }).click();
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(page.getByRole('checkbox', { name: /^Run this step/ })).toHaveCount(3);
    const read = JSON.parse((await agent.call('toolrack__draft_read', { draft: id })).text);
    expect(read.state).toBe('open');
  });
});

test('applying runs the ticked steps, and a step left unticked is left out', async ({ as, agent }) => {
  const id = await agent.draft('One of two', steps);
  const page = await as('admin');
  await page.goto(`/@admin/drafts/${id}`);
  await page.getByRole('checkbox', { name: /^Run this step.*read_file/ }).uncheck();
  await page.getByRole('button', { name: 'Apply', exact: true }).click();
  await page.getByRole('dialog', { name: 'Apply this draft?' }).getByRole('button', { name: 'Apply draft' }).click();
  // The page follows the apply until it ends, without being loaded again.
  await expect(page.getByRole('heading', { level: 3, name: /kims-files__read_file/ })).toContainText('left out', {
    timeout: 15_000,
  });
  await expect(page.getByRole('heading', { level: 3, name: /kims-files__list_files/ })).not.toContainText('waiting');
  const read = JSON.parse((await agent.call('toolrack__draft_read', { draft: id })).text);
  expect(read.state).toBe('applied');
});

test('a note sends a draft back to its agent, which reads it, and the draft stays open', async ({ as, agent }) => {
  const id = await agent.draft('Sent back', steps);
  const page = await as('admin');
  await page.goto(`/@admin/drafts/${id}`);
  await page.getByRole('textbox', { name: 'Note to the agent' }).fill('Read notes.md, not notes.txt.');
  await page.getByRole('button', { name: 'Send back with this note' }).click();
  await expect(page.getByRole('status')).toBeVisible();
  const read = JSON.parse((await agent.call('toolrack__draft_read', { draft: id })).text);
  expect(read.state).toBe('open');
  expect(JSON.stringify(read)).toContain('Read notes.md, not notes.txt.');
});
