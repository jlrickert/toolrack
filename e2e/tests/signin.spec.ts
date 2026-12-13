import type { APIRequestContext, Page } from '@playwright/test';
import { test, expect, unique } from '../harness/fixtures.ts';

// Made-up passwords for accounts the tests make.
const temporary = 'a-made-up-temporary-1';
const chosen = 'a-made-up-password-2';

async function signIn(page: Page, username: string, password: string): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Username').fill(username);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

test.describe('with a password', () => {
  // Refused sign-ins count toward a lockout, and an account made here
  // would be seen by others: each test has a server of its own.
  test.use({ isolated: true, allowConsole: [/status of 4\d\d/] });

  test('an unknown username and a wrong password are refused in the same words', async ({ page, server }) => {
    const pat = server.person('pat');
    await signIn(page, 'nobody-has-this-name', pat.password);
    const unknown = page.getByRole('alert');
    await expect(unknown).toBeVisible();
    const said = await unknown.innerText();
    await signIn(page, pat.username, 'not the password at all');
    await expect(page.getByRole('alert')).toHaveText(said);
    await expect(page).toHaveURL(/\/login/);
  });

  test('a person given a password by an administrator reaches only the page that changes it, until they do', async ({
    as,
    newContext,
  }) => {
    const admin = await as('admin');
    await admin.goto('/admin/users');
    await admin.getByRole('textbox', { name: 'Username' }).fill('newcomer');
    await admin.getByRole('textbox', { name: 'Temporary password' }).fill(temporary);
    await admin.getByRole('button', { name: 'Create user' }).click();
    await expect(admin.getByRole('status')).toBeVisible();

    const page = await (await newContext()).newPage();
    await signIn(page, 'newcomer', temporary);
    const change = page.getByRole('button', { name: 'Save password' });
    await expect(change).toBeVisible();
    for (const elsewhere of ['/@newcomer', '/@newcomer/racks', '/account']) {
      await page.goto(elsewhere);
      await expect(change).toBeVisible();
    }
    await page.getByLabel('Current password').fill(temporary);
    await page.getByLabel('New password', { exact: true }).fill(chosen);
    await page.getByLabel('New password, again').fill(chosen);
    await change.click();
    await expect(change).toBeHidden();
    await page.goto('/@newcomer');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Overview');
  });
});

test.describe('the CLI', () => {
  /** Starts a sign-in as the CLI does, from a machine of the given name. */
  async function startCLI(request: APIRequestContext, machine: string) {
    const res = await request.post('/oauth/device_authorization', { form: { client_name: machine } });
    expect(res.ok()).toBe(true);
    return (await res.json()) as { device_code: string; user_code: string };
  }

  async function poll(request: APIRequestContext, deviceCode: string) {
    const res = await request.post('/oauth/token', {
      form: { grant_type: 'urn:ietf:params:oauth:grant-type:device_code', device_code: deviceCode },
    });
    return (await res.json()) as { access_token?: string; error?: string; whoami?: { username: string } };
  }

  test('a code in the address of the approval page is neither looked up nor filled in', async ({ as, request }) => {
    const start = await startCLI(request, 'a machine');
    const page = await as('kim');
    await page.goto(`/device?code=${start.user_code}`);
    await expect(page.getByRole('textbox', { name: 'Code' })).toHaveValue('');
    await expect(page.getByRole('button', { name: 'Approve' })).toHaveCount(0);
  });

  test('a CLI sign-in is approved by typing its code, after reading which machine, when and from where', async ({
    as,
    request,
  }, info) => {
    const machine = unique(info, 'machine');
    const start = await startCLI(request, machine);
    const page = await as('kim');
    await page.goto('/device');
    await page.getByRole('textbox', { name: 'Code' }).fill(start.user_code);
    await page.getByRole('button', { name: 'Continue' }).click();
    const main = page.getByRole('main');
    await expect(main).toContainText(machine);
    await expect(main).toContainText('less than a minute ago');
    await expect(main).toContainText('127.0.0.1');
    await page.getByRole('button', { name: 'Approve' }).click();
    const signedIn = await poll(request, start.device_code);
    expect(signedIn.access_token).toBeTruthy();
    expect(signedIn.whoami?.username).toBe('kim');
  });

  test('a denied CLI sign-in gets nothing', async ({ as, request }) => {
    const start = await startCLI(request, 'a machine');
    const page = await as('kim');
    await page.goto('/device');
    await page.getByRole('textbox', { name: 'Code' }).fill(start.user_code);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByRole('button', { name: 'Deny' }).click();
    const refused = await poll(request, start.device_code);
    expect(refused.access_token).toBeUndefined();
    expect(refused.error).toBe('access_denied');
  });
});
