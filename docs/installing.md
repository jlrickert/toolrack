# Installing and updating

Toolrack ships two programs. `toolrack` is the command-line tool, and `toolrackd` is the server. Releases are built for macOS and Linux, on Intel and ARM.

## Homebrew

```sh
brew install jlrickert/formulae/toolrack
```

This installs both programs and shell completions for `toolrack`. To update:

```sh
brew update && brew upgrade toolrack
```

## Release archive

Download the archive for your system from the [releases page](https://github.com/jlrickert/toolrack/releases), unpack it, and put `toolrack` somewhere on your `PATH`. Put `toolrackd` next to it if you want the server too.

```sh
tar -xzf toolrack_VERSION_linux_amd64.tar.gz
install -m 0755 toolrack ~/.local/bin/
```

To update a `toolrack` installed this way:

```sh
toolrack update
```

`toolrack update` downloads the latest release and replaces the running `toolrack`. If a `toolrackd` sits in the same directory, it is replaced as well.

| Command                           | What it does                                               |
| --------------------------------- | ---------------------------------------------------------- |
| `toolrack update`                 | Install the latest release.                                |
| `toolrack update --check`         | Say whether a newer release exists. Changes nothing.       |
| `toolrack update --version 1.2.3` | Install one specific release, older or newer than current. |

`toolrack update` leaves the installed program alone in these cases:

- **Homebrew installed it.** Homebrew keeps its own record of what is installed, so use `brew upgrade toolrack`. `toolrack update --check` still works.
- **It is a local build.** A `toolrack` you built from source reports its version as `dev` and has no release to compare with.
- **The directory is not writable.** Run the update as a user who can write there.
- **The release cannot be verified.** See below.

### How a release is verified

Every release has a `checksums.txt` listing the SHA-256 of each archive, and a `checksums.txt.sig` that signs that file with toolrack's release key. The public half of that key is built into `toolrack`. `toolrack update` checks the signature first, then checks the archive against the signed checksum, and installs nothing if either check fails.

To download releases from a mirror, set `TOOLRACK_RELEASES_URL` to its address. The files must be laid out as they are on the releases page. A mirror cannot change what is accepted: the same signature is required.

## Version and shell completion

```sh
toolrack version           # the installed version
toolrack completion zsh    # a completion script; also bash, fish, and powershell
```

Homebrew installs the completion scripts for you. With a release archive, load the script the way your shell expects; `toolrack completion zsh --help` says how.

## Update notice

When a newer release exists, `toolrack` says so in one line on standard error after a command finishes. To find out, it asks the releases page at most once a day and sends nothing but its own version.

The notice is never shown when standard error is not a terminal, in CI (when `CI` is set), during `toolrack mcp`, or for a local build. To turn it off everywhere, set `TOOLRACK_NO_UPDATE_CHECK=1`.

## Updating the server

A server running from the container image is updated by pulling a newer image and running `toolrackd migrate up` before starting it. See [Configuration](configuration.md).

## Which versions work together

Any `toolrack` works with any toolrack server. The two do not have to be the same version, and there is no minimum version on either side.

Instead of comparing versions, the server lists what it can do as named capabilities, and each `toolrack` command checks for the one it needs. A feature is available when both the server and your `toolrack` have it. When they do not, the command tells you which one to update:

- If the server has dropped something your `toolrack` still relies on, it says to update `toolrack`.
- If the server does not have the feature, it says so and shows the server's version.

To see what a server offers:

```sh
toolrack server info --server https://mcp.example.com
```

```text
server:       https://mcp.example.com (from --server)
version:      1.2.3
extensions:   none
capabilities: device-login, gateway, tokens
```

A capability names one thing the server lets `toolrack` do: `device-login` is `toolrack login`, `tokens` is access tokens, and `gateway` is `toolrack mcp`.

`--json` prints the same as JSON. The first line says which server was asked and why that one; [Which server](users.md#which-server) explains how `toolrack` chooses.
