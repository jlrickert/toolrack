# Web interface

`toolrackd` serves a small web interface on its listen address, `http://127.0.0.1:8080` by default.

| Address        | Who can open it  | What it shows                                                                                          |
| -------------- | ---------------- | ------------------------------------------------------------------------------------------------------ |
| `/`            | Anyone           | Signed in: your overview, with what needs your attention, your connections, and how to connect an agent. Not signed in: what toolrack is, and the way to sign in. |
| `/login`       | Anyone           | Sign-in, with a button for the sign-in provider when [single sign-on](oidc.md) is configured.          |
| `/account`     | Signed-in users  | Your username and role, the browsers you are signed in on, the machines whose command line is signed in, and your access tokens. |
| `/account/password` | Signed-in users | The form that changes your password.                                                              |
| `/connections` | Signed-in users  | Your [connections](connections.md) to MCP servers, the form that adds one, and your [relays](relay.md) with the servers they offer.                    |
| `/connections/ID` | Its owner      | One connection: its state, its tools and each tool's mode, tools that changed, and its credential, or the relay it is served through.|
| `/device`      | Signed-in users  | Approval of a `toolrack login` started in a terminal.                                                  |
| `/admin`       | Administrators   | Instance status: version, start time, database readiness, migration state, totals of connections, tools, and calls, and the build's extensions. |
| `/admin/users` | Administrators   | The user accounts, and the form that creates one.                                                      |
| `/admin/users/ID` | Administrators | One account: its role and state, its password reset, its command-line sign-ins, and its access tokens. |
| `/admin/components` | Administrators | Every part of the interface in each of its states. Only when `TOOLRACK_DEV_GALLERY=1`.            |

[Users and sign-in](users.md) covers accounts, the first administrator, and passwords.

The interface has two areas, and the navigation lists the pages of the one you are in.

- **Using toolrack** is `/` and the pages beside it. Everyone who signs in works here, administrators included.
- **Administering** is everything under `/admin`: the pages that run the service. It shows nothing of anyone's connections or tools.

An administrator has an **Administration** link at the foot of the navigation, and a **Back to toolrack** link on the admin pages. Nobody else is shown a way to `/admin`.

The status page refreshes itself every five seconds. If the database stops answering, the page says so; the cause is written to the `toolrackd` log, not to the page.

The users list shows 20 accounts a page. Filter it by part of a username or name, and by role.

A change that ends someone's access, such as disabling a user or revoking a token, asks you to confirm it first.

Every page starts with a **Skip to the content** link for keyboard and screen-reader users. It appears when it has the focus.

## Appearance

The interface has a light and a dark scheme and follows your system's setting. The **Appearance** menu, at the foot of the navigation, fixes it to one of them. The choice is stored in your browser, so it applies to that browser only.

## Pages from extensions

An extension's admin page supplies its content, and toolrack puts it under the page's heading. Build the content from the same parts as the built-in pages:

```html
<section class="unit">
  <div class="unit-label"><h2>Invoices</h2><span class="count">3</span></div>
  <div class="unit-body">
    <dl class="facts">
      <dt>Plan</dt><dd>team</dd>
    </dl>
    <div class="scroll" role="region" aria-label="Invoices" tabindex="0">
      <table class="data">
        <thead><tr><th scope="col">Number</th><th scope="col" class="num">Amount</th></tr></thead>
        <tbody><tr><th scope="row">2026-001</th><td class="num">40.00</td></tr></tbody>
      </table>
    </div>
    <p class="hint">Invoices are issued on the first of the month.</p>
  </div>
</section>
```

Set `TOOLRACK_DEV_GALLERY=1` to serve a page of every part, in each of its states, at `/admin/components`. The class names shown there are stable.

## Reaching it from elsewhere

`toolrackd` listens on loopback by default and speaks plain HTTP. To publish it, put a reverse proxy with TLS in front and set `TOOLRACK_BASE_URL`; see [Behind a reverse proxy](users.md#behind-a-reverse-proxy).
