# Single sign-on with OpenID Connect

toolrack can let people sign in through an OpenID Connect provider such as Keycloak, in addition to passwords. It is off until you configure it.

Passwords keep working when it is on. The first administrator, and the way back in if the provider is down, is still a toolrack account with a password. See [Users and sign-in](users.md).

## Settings

| Variable                      | Default          | Meaning                                                                              |
| ----------------------------- | ---------------- | ------------------------------------------------------------------------------------ |
| `TOOLRACK_BASE_URL`           | none, required   | toolrack's public address. The provider sends people back to it.                     |
| `TOOLRACK_OIDC_ISSUER`        | none             | The provider's issuer URL.                                                           |
| `TOOLRACK_OIDC_CLIENT_ID`     | none             | The client toolrack is registered as.                                                |
| `TOOLRACK_OIDC_CLIENT_SECRET` | none             | The client's secret. Leave unset for a public client. Also has a `_FILE` form.       |
| `TOOLRACK_OIDC_LABEL`         | `Single sign-on` | The text of the button on the sign-in page.                                          |
| `TOOLRACK_OIDC_ROLES_CLAIM`   | `roles`          | The ID token claim that lists a person's roles. A dot reaches into an object.        |
| `TOOLRACK_OIDC_ADMIN_ROLE`    | none             | A role that makes its holders toolrack administrators.                               |
| `TOOLRACK_OIDC_REQUIRED_ROLE` | none             | A role a person needs to sign in at all.                                             |

Single sign-on is on when the issuer and the client id are both set. Setting one without the other, or leaving out `TOOLRACK_BASE_URL`, stops `toolrackd` at startup with a message that names what is missing.

```sh
TOOLRACK_BASE_URL=https://mcp.example.com
TOOLRACK_OIDC_ISSUER=https://id.example.com/realms/example
TOOLRACK_OIDC_CLIENT_ID=toolrack
TOOLRACK_OIDC_CLIENT_SECRET_FILE=/run/secrets/toolrack-oidc-client-secret
```

`toolrackd` reads the provider's configuration at the first sign-in, not at startup. It starts while the provider is down, and password sign-in is unaffected by an outage.

## Registering toolrack with the provider

Register a client with these properties:

- **Flow:** authorization code. toolrack always uses PKCE (S256).
- **Redirect address:** `TOOLRACK_BASE_URL` followed by `/auth/oidc/callback`, for example `https://mcp.example.com/auth/oidc/callback`. It must match exactly.
- **Post-logout redirect address:** `TOOLRACK_BASE_URL` followed by `/login`.
- **Scopes:** `openid`, `profile`, and `email`.

A confidential client (one with a secret) suits a server deployment. A public client, with no secret, also works, because PKCE protects the exchange.

### Keycloak

In the realm's admin console:

1. **Clients → Create client.** Client type *OpenID Connect*, client ID `toolrack`.
2. **Capability config.** Turn *Client authentication* on for a confidential client. Leave *Standard flow* on, and turn *Direct access grants* off.
3. **Login settings.** *Valid redirect URIs*: `https://mcp.example.com/auth/oidc/callback`. *Valid post logout redirect URIs*: `https://mcp.example.com/login`.
4. For a confidential client, copy the secret from the **Credentials** tab into `TOOLRACK_OIDC_CLIENT_SECRET`.

The issuer is the realm's address: `https://id.example.com/realms/example`.

To use roles, the ID token has to carry them. Keycloak puts realm roles in `realm_access.roles` of the access token by default, and not in the ID token. Either:

- under **Client scopes → roles → Mappers → realm roles**, turn *Add to ID token* on, then set `TOOLRACK_OIDC_ROLES_CLAIM=realm_access.roles`. This changes the ID token of every client in the realm that uses the `roles` scope; or
- in the `toolrack` client's own dedicated scope, add a *User Realm Role* mapper with the token claim name `roles`, *Multivalued* on, and *Add to ID token* on, and leave `TOOLRACK_OIDC_ROLES_CLAIM` at its default. This changes only toolrack's token.

Menu names differ a little between Keycloak versions. What matters is that the ID token ends up with a claim holding the list of role names.

## Who gets an account

The first time a person signs in through the provider, toolrack creates an account for them. No one has to invite them. To limit who can sign in, set `TOOLRACK_OIDC_REQUIRED_ROLE` and give that role, at the provider, to the people who should have access.

- They choose their username. After signing in at the provider they land on one page, **Choose your username**, which starts from the provider's `preferred_username`, lower-cased, with characters toolrack does not allow replaced by hyphens. A name that breaks [the rule for usernames](users.md#managing-users), or that someone already has, is refused there and they choose again. The username also names their namespace, so it starts the address of every rack they give an agent.
- Nothing exists for them until they have chosen: no account and no sign-in. They have ten minutes; after that they start again at the provider.
- The display name and email follow the provider at every sign-in. The username does not change after it is chosen.
- toolrack recognizes a returning person by the provider's own identifier for them (the issuer and the `sub` claim), never by username or email. A person who signs in through the provider is **never** attached to an existing toolrack account, even one with the same username or email. Someone who has both a password account and a provider account has two toolrack accounts.
- An account created this way has no password. Its owner can set one on their account page and then sign in either way.

An administrator can disable an account made through the provider like any other. The person is then refused at the next sign-in, whatever the provider says.

## Administrators

There are two ways to make a provider user an administrator, and they work together:

- **Inside toolrack.** An administrator promotes the user on the Users page. The provider cannot take this away.
- **From the provider.** Set `TOOLRACK_OIDC_ADMIN_ROLE`. Everyone who holds that role is an administrator, checked at every sign-in: a person who gains the role becomes an administrator at their next sign-in, and one who loses it stops being one at theirs.

A change of role at the provider takes effect when the person next signs in. A session opened through the provider lasts at most 24 hours, so that is within a day. To act sooner, disable the user or remove the grant in toolrack.

toolrack keeps one enabled administrator. If the only administrator there is loses the provider's role, they stay an administrator until another one exists.

## Signing out

Signing out of toolrack ends the toolrack session. If you signed in through the provider, the page that follows also offers a link to sign out there. Until you do, signing in to toolrack again takes one click, because the provider still knows you.

toolrack does not sign people out when their session at the provider ends elsewhere. Instead, a session opened through the provider ends 24 hours after it was opened, however much it is used. The person then signs in through the provider again, which takes one click while the provider still knows them and fails once it does not.

## Removing someone

Removing or disabling a person at the provider keeps them from signing in to toolrack again, and their browser sessions end within 24 hours. It does not end their [access tokens](users.md#access-tokens): a token keeps working until it expires or is revoked. When someone leaves, also disable their account on the Users page, which ends their sessions and tokens at once.

## Limits

- One provider.
- An existing toolrack account cannot be linked to a provider account.
- No sign-out driven by the provider (back-channel logout), and nothing at the provider ends an access token. See [Removing someone](#removing-someone).
