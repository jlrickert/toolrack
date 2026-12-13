# Web interface

`toolrackd` serves a small web interface on its listen address, `http://127.0.0.1:8080` by default.

| Address | Who can open it | What it shows |
| --- | --- | --- |
| `/` | Anyone | Not signed in: what toolrack is, and the way to sign in. Signed in: it takes you to your namespace, `/@you`. |
| `/login` | Anyone | Sign-in, with a button for the sign-in provider when [single sign-on](oidc.md) is configured. |
| `/public` | Anyone, while publishing is on | The connections people [published](connections.md#published-connections): each one's name, publisher, what it is for, and how many tools it has. |
| `/public/@PUBLISHER/NAME` | Anyone, while publishing is on | One published connection and its tools. A signed-in person adds it to a namespace they run here. |
| `/namespaces` | Signed-in users | The namespaces you are in: your own and the shared ones, each with your role, and the invitations that wait for your answer. **New namespace** is here when you may make one. |
| `/@NAME` | Its owner | The namespace's overview: what needs your attention, its connections, and how to connect an agent. For a shared namespace also your role in it and, for an owner, its removal. |
| `/@NAME/connections` | Its owner | Its [connections](connections.md) to MCP servers, the form that adds one, and the [hosted services](hosted.md) this server offers. |
| `/@NAME/connections/CONNECTION` | Its owner | One connection, by its name: its state, its tools, the racks that include it, tools that changed, and its credential, the relay it is served through, or, for a hosted connection, its account. |
| `/@NAME/relays` | Its owner | Its [relays](relay.md): those of your machines and those of your [projects](projects.md), connected or not. |
| `/@NAME/relays/RELAY` | Its owner | One relay. A machine's: the servers it offers, each with the connection that uses it or the form that adds one. A project's: its servers, their tools, and the mode the project's file gives each. Both: disconnecting it and forgetting it. |
| `/@NAME/calls` | Its owner | The calls agents made through the namespace, newest first. |
| `/@NAME/racks` | Its owner | Its [racks](connections.md#racks): each one's address, how many tools it offers, how many access tokens are for it, and the form that makes one. |
| `/@NAME/connections/CONNECTION/tools/ID` | Its owner | One tool: everything its server says about it. Every list of tools shows the same under a tool's row, with **Details**. |
| `/@NAME/racks/RACK` | Its owner | One rack: the connections it includes, with their tools counted by mode, the button that includes one, how to give the rack to an agent, and its removal. Pressing a connection opens it under its row, and `?open=CONNECTION` in the address says which is open. |
| `/@NAME/racks/RACK/connections/CONNECTION` | Its owner | One connection in one rack, on a page of its own: its starting mode and each tool's mode there. It is what the rack's page shows when the connection is open. |
| `/@NAME/drafts` | Its owner | The [drafts](drafts.md) agents wrote, the ones waiting for you first. |
| `/@NAME/drafts/ID` | Its owner | One draft: its steps as they will be sent, and applying, sending back or discarding it. |
| `/account` | Signed-in users | Your username and role, the browsers you are signed in on, the machines whose command line is signed in, and your access tokens, each with the rack it is for. |
| `/account/password` | Signed-in users | The form that changes your password. |
| `/device` | Signed-in users | Approval of a `toolrack login` started in a terminal. |
| `/admin` | Administrators | Instance status: version, start time, database readiness, migration state, totals of connections, tools, and calls, and the build's extensions. |
| `/admin/users` | Administrators | The user accounts, and the form that creates one. |
| `/admin/namespaces` | Administrators | How many shared namespaces there are, whether people may make their own and how many, and the form that makes one for a person. |
| `/admin/publishing` | Administrators | Whether people may [publish connections](#public-connections), and how many are published. |
| `/admin/users/ID` | Administrators | One account: its role and state, its password reset, its command-line sign-ins, and its access tokens. |
| `/admin/components` | Administrators | Every part of the interface in each of its states. Only when `TOOLRACK_DEV_GALLERY=1`. |

## Namespaces

Everything you connect belongs to a **namespace**, and a namespace's pages are under its name: `/@pat/connections` is the connections of the namespace `pat`. Every person has a namespace of their own, named after their username. The name at the top of the navigation says which namespace the pages below it belong to.

In the table above, "its owner" is whoever is in the namespace: the person it belongs to, or a member of a shared one.

A namespace you are not in answers "not found", whether or not it exists. That holds for an administrator too: administering the service shows nothing of anyone's namespace.

### Shared namespaces

A **shared namespace** is nobody's own. It has members, and what is added to it belongs to it and not to the person who added it. The name at the top of the navigation opens the list of the namespaces you are in, and **All namespaces** there goes to `/namespaces`.

- **Who makes one.** An administrator, under **Administration**, **Namespaces**: they name it and the user who becomes its **owner**. The administrator is not in a namespace they made for someone else, and cannot open it. On the same page an administrator can let every person make their own, up to a number for each person (10 unless changed). **New namespace** then appears on everyone's `/namespaces` page.
- **Its name** follows the rule for usernames, and usernames and namespaces share their names: a namespace cannot take a user's name, nor a user a namespace's. It cannot be changed later.
- **What it has.** Connections to servers by their address, racks, drafts and calls, as your own namespace has. It starts with one rack, `default`, given to all of its members. Relays, projects and hosted connections stay in each person's own namespace, so a shared namespace has no **Relays** page.
- **Tokens.** Your account page offers the racks you may use in the shared namespaces you are in when you make an access token: every rack of one you run, and the racks you are [given](#policies) in one you are a member of. An agent given such a token is served that rack.
- **Removing one.** Its owner removes it from its overview. Its connections and their credentials, its racks, its drafts and its record of calls go with it, and the tokens made for its racks stop working.

### Members

Everybody in a shared namespace has one of three roles.

| Role | What they do there |
| --- | --- |
| Member | Uses it: opens it, sees who is in it and the names of the racks they are [given](#policies), makes an access token for one of those, and has an agent served it. Its connections, tools, drafts and record of calls are not shown to them. |
| Administrator | Also runs it: everything a person does in their own namespace, and inviting, changing a role, and removing a member. |
| Owner | Also removes the namespace, and makes, unmakes or removes an owner. |

- **Joining.** An owner or administrator presses **Invite** on the **Members** page and types a username, as a member or as an administrator. The answer is the same whether or not anybody has that username, and the invitation is listed until it is answered or withdrawn. It waits for the person who had the username when it was sent: somebody who takes the name later does not get it.
- **Answering.** A count beside **All namespaces** says an invitation waits. The person accepts or declines it on `/namespaces`, and is shown nothing of the namespace until they accept. Nobody is put in a namespace by somebody else.
- **Roles.** Those who run the namespace change a member's role on the Members page. Only an owner makes somebody an owner or changes an owner's role. A namespace keeps at least one owner: the last one can neither step down nor leave.
- **Leaving and removing.** Anybody leaves from the Members page, and those who run the namespace remove a member there; only an owner removes an owner. Either way the access tokens that person made for the namespace's racks stop working at once, and what they added to the namespace stays.

A member's navigation has **Overview**, **Racks** and **Members**. The other pages answer "refused" for them.

### Groups

A **group** is a named set of a shared namespace's members, so that a rack is given to a team and not to each person in it. Being in a group changes nothing by itself: a group is there to be named in a [policy](#policies).

- **Who runs them.** The namespace's owners and administrators, on the **Groups** page: **New group** makes one with nobody in it, and each group has the form that adds a member and the buttons that take one out and remove the group. A member is not shown the groups.
- **A group's name** follows the rule for usernames and is one of a kind in its namespace. Two namespaces can each have a group with the same name, and they have nothing to do with each other.
- **Who can be in one.** Only a member of the namespace, and in as many of its groups as you like. Somebody who leaves the namespace, or is removed from it, is out of its groups too. Invited again, they are in none until added.
- **Removing a group** takes nobody out of the namespace. What the group was given is no longer given by it.

### Policies

A **policy** says who is given a rack of a shared namespace: all members, a group, or one member. It names a rack and never a tool: which tools a rack offers, and how each call runs, is set on the [rack](connections.md#racks).

- **What a member is served.** The racks a policy gives them, by name, as one of a group, or with all members, and no other. A rack they are not given is not there for them: it is not on their **Racks** page, no access token is made for it, and an agent that names it is told it is not found. A member who is given no rack is served nothing in the namespace.
- **Owners and administrators** use every rack, whatever its policy says.
- **How a namespace starts.** Its `default` rack is given to all members. A rack made later is given to nobody until you say.
- **Changing one.** On the **Policies** page each rack lists what it is given to, with **Take back** beside each, and the form that gives it to something more. A change holds from a member's next request: an access token made for a rack stops being served when the rack is taken back from its person, and is served again if it is given back.
- **What goes with what.** Removing a rack removes its policy. Removing a group takes back what the group was given. A member who leaves loses what they were given by name.

### A frozen namespace

A shared namespace can be **frozen**. Every page of a frozen namespace says so at its top, and `/namespaces` lists it as **shared, frozen**.

- **What stays.** Everything in it can be read as before: its connections, racks, drafts, members and record of calls.
- **What stops.** Nothing in it is changed: no connection, rack, tool, group or policy, and no member's role. Nobody is invited, and an invitation that waits cannot be accepted until the namespace is thawed. No access token is made for its racks, and no agent is served from it, with a token made earlier or any other credential: the agent is told the namespace is frozen. A form that would change something is refused with the same words.
- **What you can still do.** Leave it, and, as its owner, remove it.
- **Your own namespace** is never frozen.

toolrack freezes no namespace by itself, and has no page or command that does. A build of `toolrackd` with [extensions](#shared-namespaces-and-extensions) may, and thaws it again; the freeze holds, and ends, from the next request.

## Public connections

A person can [publish a connection](connections.md#published-connections) of their own, so that anybody with an account here can add it and call its tools as them. Whether anybody may is an administrator's decision, under **Administration**, **Public connections**, and it is off on a new server.

While it is on, **Published connections** (`/public`) lists what people published for anybody to read, signed in or not, and the home page links to it. Turned off, the list is not found, nothing can be published, and nobody who added a published connection is offered its tools. Nothing is unpublished: turning it on again brings them back as they were.

## Planned pages

A page that has its place and is not built yet is marked **planned**, in the navigation and under its own heading. It says what it will hold and shows nothing else: no sample data, and nothing you can press.

## Calls

**Calls** lists each call an agent made through the namespace: when, the tool and its connection, the rack it came through, who it was made for, which access token or command-line sign-in made it, how it ended, and how long it took. Filter it by a word in the tool's name and by how the call ended. It shows 50 calls a page; **Older** goes further back. A call's arguments and its result are not kept, so they are not shown.

In a [shared namespace](#shared-namespaces) the page is its record for audit. Every call made through the namespace is there, whoever's agent made it, and each names the person it was made for: follow a name to see that person's calls alone, and **Show everybody's** to go back. It keeps naming somebody who has since left. The page is for the namespace's owners and administrators; a member is not shown it, their own calls included. Nothing a person does in their own namespace is ever listed in a shared one.

[Users and sign-in](users.md) covers accounts, the first administrator, and passwords.

The interface has two areas, and the navigation lists the pages of the one you are in.

- **Using toolrack** is your namespace's pages and your account. Everyone who signs in works here, administrators included.
- **Administering** is everything under `/admin`: the pages that run the service. It shows nothing of anyone's connections or tools.

An administrator has an **Administration** link at the foot of the navigation, and a **Back to toolrack** link on the admin pages. Nobody else is shown a way to `/admin`.

The status page refreshes itself every five seconds. If the database stops answering, the page says so; the cause is written to the `toolrackd` log, not to the page.

The users list shows 20 accounts a page. Filter it by part of a username or name, and by role.

A list with a filter is narrowed as you type in it, a moment after you stop, and at once when you choose from its menu or press one of its tabs: there is nothing to press afterwards. The address follows the filter, so a reload or a bookmark shows the same list. **Clear** shows the whole list again. With scripts turned off the filter has an **Apply** button instead.

After the first page has loaded, following a link or sending a form replaces only the part of the page that changes, and the address in the browser still names the page you are on. With scripts turned off every link and form still works, and loads a whole page.

A section of a page that has more to say about itself has a **?** beside its heading, and a page that is one list has it beside its title. Rest the pointer on it to read what the section is; press it, or press Enter on it, to keep that open until you press Escape or anywhere else. With scripts turned off, pressing it still opens and closes it.

A change that ends someone's access, such as disabling a user or revoking a token, asks you to confirm it first.

Every page starts with a **Skip to the content** link for keyboard and screen-reader users. It appears when it has the focus.

## Appearance

The interface has a light and a dark side and follows your system's setting. The **Appearance** menu, in the bar across the top, fixes it to one of them. The choice is stored in your browser, so it applies to that browser only.

You choose the colors under **Theme** on your account page, from ten themes. Each has a light and a dark side. The theme is kept with your account, so it is yours in every browser you sign in with.

## Pages from extensions

A build of `toolrackd` with extensions can add pages in three places.

| Where | Address | Who can open it |
| --- | --- | --- |
| The admin pages | `/admin/ext/EXTENSION/PATH` | Administrators |
| Your account | `/account/ext/EXTENSION/PATH`, linked from the account page under **More** | Signed-in users |
| Every namespace | `/@NAME/ext/EXTENSION/PATH`, listed in the navigation under a heading the extension names, or its own name | Its owner |

An extension can mark a page of its own as planned, and the same rule holds: it says what it will hold and shows nothing made up.

An extension's page supplies its content, and toolrack puts it under the page's heading. toolrack may place that content in a page that is already loaded, so it must not depend on being sent with a whole page. Build the content from the same parts as the built-in pages:

```html
<section class="unit">
  <div class="unit-label"><h2>Invoices</h2><span class="count">3</span>
    <div class="help">
      <button type="button" popovertarget="about-invoices" aria-label="About invoices">?</button>
      <div id="about-invoices" popover>
        <p>Invoices are issued on the first of the month.</p>
      </div>
    </div>
  </div>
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
  </div>
</section>
```

A page is answered for a `GET` and changes nothing. A form on it posts to a route of the extension's own, placed behind `env.Auth.RequireAdmin` or `RequireSession`, and carries the session's token in a hidden field: `daemon.FormTokenField` names the field and `daemon.FormToken` gives its value. toolrackd refuses a browser's request that changes state without it, before the route is reached.

Set `TOOLRACK_DEV_GALLERY=1` to serve a page of every part, in each of its states, at `/admin/components`. The class names shown there are stable.

### Shared namespaces and extensions

An extension can be asked before a shared namespace grows, and can freeze one. It registers its questions from `Init`:

```go
func (e *ext) Init(ctx context.Context, env daemon.Env) error {
    return env.Namespaces.Gate(daemon.NamespaceGate{
        Make: func(ctx context.Context, n daemon.NewNamespace) error {
            if !e.mayOwnAnother(n.OwnerID) {
                return daemon.Refuse("You own as many namespaces as you may here.")
            }
            return nil
        },
        Invite: func(ctx context.Context, n daemon.SharedNamespace, inviterID int64) error {
            if n.Members+n.Invitations >= e.places(n.ID) {
                return daemon.Refuse("This namespace is full. Take somebody out, or withdraw an invitation, first.")
            }
            return nil
        },
    })
}
```

- `Make` is asked before a shared namespace is made, and `Invite` before somebody is invited to one. Either may be left out. Without an extension the answer to both is yes.
- A question answers `nil` for yes. The text given to `daemon.Refuse` is shown to the person who asked, on the page or in the API's answer with status 422. Any other error fails the request: nobody is let through on a guess.
- A question is asked once toolrackd knows that whoever asks may do such a thing at all. What is asked for can still be refused afterwards, as a name that is taken is. Two requests at the same moment are both asked before either is done, so an extension that counts places counts again afterwards.
- `env.Namespaces.ByID` and `ByName` return a shared namespace's id, its name, how many members it has, how many invitations to it wait, and whether it is frozen. They say nothing of who is in it or what it holds.
- `env.Namespaces.Freeze` and `Thaw` take a shared namespace's id and [freeze](#a-frozen-namespace) it or end that. `daemon.NamespaceFrom` says on an extension's page whether the namespace it is served in is frozen.

## Reaching it from elsewhere

`toolrackd` listens on loopback by default and speaks plain HTTP. To publish it, put a reverse proxy with TLS in front and set `TOOLRACK_BASE_URL`; see [Behind a reverse proxy](users.md#behind-a-reverse-proxy).
