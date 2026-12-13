import { test, expect, unique } from '../harness/fixtures.ts';

// The server signs people in through a made-up provider too. A refused
// username is answered 422, which the browser reports on its console.
test.use({ oidc: true, allowConsole: [/status of 4\d\d/] });

test('a first sign-in asks for a username, offering the provider’s, and refuses one that is taken', async ({
  newContext,
  server,
}, info) => {
  const name = unique(info, 'robin').replaceAll('-', '');
  await server.signInAs({ Subject: unique(info, 'subject'), Username: name, Name: 'Robin', Email: 'robin@example.com' });
  const page = await (await newContext()).newPage();
  await page.goto('/login');
  await page.getByRole('link', { name: 'Single sign-on' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Choose your username');
  const username = page.getByRole('textbox', { name: 'Username' });
  await expect(username).toHaveValue(name);
  await username.fill('pat');
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('alert')).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Choose your username');
  await page.getByRole('textbox', { name: 'Username' }).fill(name);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page).toHaveURL(new RegExp(`/@${name}$`));
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Overview');
});

test('a person the provider vouches for again is signed in without being asked', async ({ newContext, server }, info) => {
  const name = unique(info, 'robin').replaceAll('-', '');
  const person = { Subject: unique(info, 'subject'), Username: name, Name: 'Robin' };
  for (const time of ['first', 'again']) {
    await server.signInAs(person);
    const page = await (await newContext()).newPage();
    await page.goto('/login');
    await page.getByRole('link', { name: 'Single sign-on' }).click();
    if (time === 'first') {
      await page.getByRole('button', { name: 'Continue' }).click();
    }
    await expect(page).toHaveURL(new RegExp(`/@${name}$`));
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Overview');
  }
});
