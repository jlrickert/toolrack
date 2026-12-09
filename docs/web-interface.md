# Web interface

`toolrackd` serves a small web interface on its listen address, `http://127.0.0.1:8080` by default.

| Address  | What it shows                                                                                          |
| -------- | ------------------------------------------------------------------------------------------------------ |
| `/`      | The home page, with a link to the admin pages.                                                         |
| `/admin` | Instance status: version, start time, database readiness, migration state, and the build's extensions. |

The status page refreshes itself every five seconds. If the database stops answering, the page says so; the cause is written to the `toolrackd` log, not to the page.

## Color schemes

The menu in the top bar switches the color scheme: Kanagawa Wave (the default), Kanagawa Dragon, Kanagawa Lotus (light), Gruvbox Dark, and Tokyo Night. The choice is stored in your browser, so it applies to that browser only.

## No sign-in yet

The interface has no sign-in. Anyone who can reach the listen address can open it. Today it shows only the status described above, and it cannot change anything.

`toolrackd` listens on loopback by default. If you bind it to another address or publish it through a reverse proxy, restrict access to `/admin` at the proxy until sign-in exists.
