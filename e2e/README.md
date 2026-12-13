# Browser tests

These tests drive toolrack's web interface in Chromium and Firefox with [Playwright](https://playwright.dev), and check every page with [axe](https://github.com/dequelabs/axe-core) against WCAG 2.2 A and AA. They are a Node project of their own: nothing here is built into toolrackd, the `toolrack` command or an image, and the Go tools ignore this folder.

## Running them

Requirements: [mise](https://mise.jdx.dev) (which installs the pinned Node), Go, and Podman with `podman compose` for the test database.

```sh
mise run e2e:install   # once, and after the packages change: npm ci and the two browsers
mise run test:e2e      # every test, against the compose test database
mise run test:all      # everything CI runs, these tests last
```

Inside `e2e/`, `npx playwright test tests/toasts.spec.ts --project chromium` runs one file in one browser, `--ui` opens Playwright's UI mode, and `npx playwright show-report` opens the report of the last run. `TEST_DATABASE_URL` names another PostgreSQL server to run against.

Each Playwright worker starts its own toolrack with `scripts/e2eserver`: the real `toolrackd serve` on a loopback port, over a fresh copy of the migrated test database, seeded with a fixture of made-up people (see Fixtures in [docs/configuration.md](../docs/configuration.md)). The database is dropped when the worker ends.

## Writing a test

- **A test proves one rule, and its title is that rule**, in words, such as `closing a notice takes it out of the address`. A test with no rule to name is not kept.
- **Find things the way a screen reader does**: `getByRole`, `getByLabel`, `getByText`, and `toMatchAriaSnapshot` for the shape of a page or a region. No CSS selector, id or test id, except where the rule itself is about one, such as `data-theme`. When a test cannot find something this way, the page is what needs fixing.
- **Check what a page offers with `expectAccessible(page)`** (`harness/axe.ts`). Nothing is excluded: a finding is fixed in the page.
- **The guard** (`harness/fixtures.ts`) fails every test whose pages run a script the CSP refuses, throw, log an error, ask another site for anything, or hold a cookie that is not the server's own. A test that expects a console error says so with `test.use({ allowConsole: [/…/] })`.
- **Sign in with `as(username)`**: `admin`, or a made-up person of the fixture. Each person signs in once per worker through the sign-in page.
- **Tests share their worker's server.** Make what you need under a name from `unique(testInfo, 'rack')`, leave the fixture's people, their passwords and the server's switches alone, and look for what you made in a list rather than counting the list. Take away what you made when the test ends, since a namespace holds only so many racks and a rack only so many open drafts: `newRack(page, namespace)` makes a rack and removes it afterwards. A test that needs exact counts, a lockout or a first sign-in uses `test.use({ isolated: true })` and gets a server of its own. `test.use({ fixture: 'solo' })` picks another fixture, and `{ oidc: true }` adds a made-up sign-in provider; both set the worker's server, so they go at the top of a file, never inside a `describe`.
- **Wait for what the page shows, never for the network to be idle**: some pages poll. A filter's pause is a timer, which `page.clock` drives; a toast's stay is a CSS animation, which `speedAnimations` plays faster.
- **Tag a test `@noscript`** to run it with scripts off, in the project `chromium-noscript` only.
