import {
  test as base,
  expect,
  type Browser,
  type BrowserContext,
  type BrowserContextOptions,
  type Page,
  type TestInfo,
} from '@playwright/test';
import { Server, type Fixture } from './server.ts';

export { expect };

/** The cookies the server sets, and the only ones a page may have. */
const ownCookies = new Set(['toolrack_session', 'toolrack_oidc', 'toolrack_signup']);

interface WorkerOptions {
  /** The fixture the worker's server is seeded with. */
  fixture: Fixture;
  /** Whether the server signs in through a made-up provider too. */
  oidc: boolean;
}

interface TestOptions {
  /** Gives the test a server of its own instead of the worker's. */
  isolated: boolean;
  /** Console errors the test expects, which the guard lets through. */
  allowConsole: RegExp[];
}

interface WorkerFixtures {
  workerServer: Server;
  /** Saved sign-ins, by server and person, so each signs in once. */
  signIns: Map<string, Awaited<ReturnType<BrowserContext['storageState']>>>;
}

interface TestFixtures {
  /** The server this test runs against. */
  server: Server;
  /**
   * A page signed in as a person: the administrator, `admin`, or one of the
   * fixture's made-up people. The first person uses the test's own context;
   * another gets a context of their own.
   */
  as: (username: string) => Promise<Page>;
  /** A new context with the project's settings, under the guard. */
  newContext: (options?: BrowserContextOptions) => Promise<BrowserContext>;
  /**
   * Makes a rack in a namespace through the New rack dialog, as the person
   * the page is signed in as, and returns its name. The rack is removed
   * after the test, since a namespace holds only so many.
   */
  newRack: (page: Page, namespace: string) => Promise<string>;
}

/**
 * The guard watches a context for what no page may do: a script the CSP
 * refuses, a script error, an error on the console, a request to another
 * site, and a cookie that is not the server's own. It returns what it saw.
 */
export async function watch(context: BrowserContext, origins: string[], allowConsole: RegExp[]): Promise<string[]> {
  const problems: string[] = [];
  await context.exposeBinding('__toolrackRefused', (_source, what: string) => {
    problems.push(`the CSP refused ${what}`);
  });
  await context.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (e) => {
      const report = (window as unknown as { __toolrackRefused: (s: string) => void }).__toolrackRefused;
      report(`${e.blockedURI || 'inline'} (${e.violatedDirective}) on ${location.pathname}`);
    });
  });
  const allowed = new Set(origins);
  const pages = (page: Page) => {
    page.on('pageerror', (e) => problems.push(`a script failed on ${new URL(page.url()).pathname}: ${e.message}`));
    page.on('console', (m) => {
      if (m.type() === 'error' && !allowConsole.some((r) => r.test(m.text()))) {
        problems.push(`the console said: ${m.text()}`);
      }
    });
  };
  context.pages().forEach(pages);
  context.on('page', pages);
  context.on('request', (r) => {
    const url = new URL(r.url());
    if (['data:', 'blob:', 'about:'].includes(url.protocol)) return;
    if (!allowed.has(url.origin)) problems.push(`a page asked ${url.origin} for ${url.pathname}`);
  });
  return problems;
}

/** What the guard says at the end of a test, cookies included. */
async function verdict(context: BrowserContext, server: Server, problems: string[]): Promise<string[]> {
  const host = new URL(server.url).hostname;
  for (const c of await context.cookies()) {
    const name = c.name.replace(/^__Host-/, '');
    if (!ownCookies.has(name) || c.domain.replace(/^\./, '') !== host || !c.httpOnly) {
      problems.push(`a cookie that is not the server's own: ${c.name} for ${c.domain}`);
    }
  }
  return problems;
}

/** The settings of the test's project that a context of its own needs too. */
function projectContext(info: TestInfo, baseURL: string): BrowserContextOptions {
  const use = info.project.use;
  return {
    baseURL,
    javaScriptEnabled: use.javaScriptEnabled,
    locale: use.locale,
    timezoneId: use.timezoneId,
    colorScheme: use.colorScheme,
    viewport: use.viewport,
    userAgent: use.userAgent,
    deviceScaleFactor: use.deviceScaleFactor,
    isMobile: use.isMobile,
    hasTouch: use.hasTouch,
    serviceWorkers: use.serviceWorkers,
  };
}

/** Signs a person in through the sign-in page and keeps what the browser holds. */
async function signIn(browser: Browser, server: Server, username: string) {
  const person = server.person(username);
  const context = await browser.newContext({ baseURL: server.url });
  const page = await context.newPage();
  await page.goto('/login');
  await page.getByLabel('Username').fill(person.username);
  await page.getByLabel('Password').fill(person.password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL((url) => url.pathname !== '/login');
  const state = await context.storageState();
  await context.close();
  return state;
}

export const test = base.extend<TestOptions & TestFixtures, WorkerOptions & WorkerFixtures>({
  fixture: ['full', { scope: 'worker', option: true }],
  oidc: [false, { scope: 'worker', option: true }],
  isolated: [false, { option: true }],
  allowConsole: [[], { option: true }],

  workerServer: [
    async ({ fixture, oidc }, use) => {
      const server = await Server.start(fixture, oidc);
      await use(server);
      await server.stop();
    },
    { scope: 'worker', timeout: 120_000 },
  ],
  signIns: [async ({}, use) => use(new Map()), { scope: 'worker' }],

  server: async ({ isolated, fixture, oidc, workerServer }, use, info) => {
    if (!isolated) {
      await use(workerServer);
      return;
    }
    const server = await Server.start(fixture, oidc);
    try {
      await use(server);
    } finally {
      if (info.status !== info.expectedStatus) await info.attach('server log', { body: server.logs() });
      await server.stop();
    }
  },

  baseURL: async ({ server }, use) => use(server.url),

  context: async ({ context, server, allowConsole }, use) => {
    const origins = [server.url, ...(server.issuer ? [server.issuer] : [])].map((u) => new URL(u).origin);
    const problems = await watch(context, origins, allowConsole);
    await use(context);
    expect(await verdict(context, server, problems), 'what no page may do').toEqual([]);
  },

  newContext: async ({ browser, server, allowConsole }, use, info) => {
    const made: [BrowserContext, string[]][] = [];
    const origins = [server.url, ...(server.issuer ? [server.issuer] : [])].map((u) => new URL(u).origin);
    await use(async (options) => {
      const context = await browser.newContext({ ...projectContext(info, server.url), ...options });
      made.push([context, await watch(context, origins, allowConsole)]);
      return context;
    });
    for (const [context, problems] of made) {
      const said = await verdict(context, server, problems);
      await context.close();
      expect(said, 'what no page may do').toEqual([]);
    }
  },

  as: async ({ context, newContext, server, browser, signIns }, use) => {
    let first = true;
    await use(async (username) => {
      const key = `${server.url} ${username}`;
      let state = signIns.get(key);
      if (!state) {
        state = await signIn(browser, server, username);
        signIns.set(key, state);
      }
      const into = first ? context : await newContext();
      first = false;
      await into.addCookies(state.cookies);
      return into.newPage();
    });
  },

  // It uses the contexts, so they are closed only after its racks are gone.
  newRack: async ({ context: _context, newContext: _newContext }, use, info) => {
    const made: { page: Page; path: string }[] = [];
    await use(async (page, namespace) => {
      const name = unique(info, `rack${made.length}`);
      await page.goto(`/@${namespace}/racks`);
      await page.getByRole('button', { name: 'New rack' }).click();
      const dialog = page.getByRole('dialog', { name: 'New rack' });
      await dialog.getByRole('textbox', { name: 'Name' }).fill(name);
      await dialog.getByRole('button', { name: 'Make rack' }).click();
      await expect(dialog).toBeHidden();
      made.push({ page, path: `/@${namespace}/racks/${name}` });
      return name;
    });
    for (const { page, path } of made) {
      if (page.isClosed() || (await page.request.get(path)).status() === 404) continue;
      await page.goto(path);
      await page.getByRole('button', { name: 'Remove' }).click();
      await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Racks');
    }
  },
});

/** Names that no other test of the run makes, for what a test creates. */
export function unique(info: TestInfo, what: string): string {
  return `${what}-${info.workerIndex}-${info.testId.slice(0, 6)}-${info.retry}`.toLowerCase();
}

/**
 * Plays the page's running animations at the given rate. A toast's stay is
 * a CSS animation, which the browser's fake clock does not drive; a paused
 * one stays paused.
 */
export async function speedAnimations(page: Page, rate: number): Promise<void> {
  await page.evaluate((r) => {
    for (const a of document.getAnimations()) a.playbackRate = r;
  }, rate);
}
