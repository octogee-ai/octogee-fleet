# octogee-fleet

[![Checks](https://github.com/octogee-ai/octogee-fleet/actions/workflows/checks.yml/badge.svg?branch=main&event=push)](https://github.com/octogee-ai/octogee-fleet/actions/workflows/checks.yml)
[![MIT license](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

`octogee-fleet` is the operator command line for a fleet of [OpenClaw](https://github.com/openclaw/openclaw) gateways. With it, an operator can add, deploy, restart, park and retire gateways, place users on gateways and move them between gateways, and follow every change in the operations journal.

`octogee-fleet` is a client of the platform's Admin API and nothing else. It holds no database or cloud credentials, and it has no dependencies outside the Go standard library.

## Install

When operating a Cloud release, install the Fleet version named in its release notes. For example, Cloud v0.3.0 was tested with Fleet v0.2.0. The [Cloud release notes](https://github.com/octogee-ai/octogee-cloud/releases/latest) give the tested pair for a new installation.

Each [release](https://github.com/octogee-ai/octogee-fleet/releases) has an
archive for macOS (`darwin`), Linux and Windows, on `amd64` and `arm64`. The
archives are named `octogee-fleet_<tag>_<os>_<arch>.tar.gz`, or `.zip` for
Windows, and hold the `octogee-fleet` binary (`octogee-fleet.exe` on Windows)
with `LICENSE` and this README. The release also has `checksums.txt`.

For example, install Fleet v0.2.0 on a Mac with Apple silicon using the
[GitHub CLI](https://cli.github.com). Substitute the tag your Cloud release names.

```bash
gh release download v0.2.0 --repo octogee-ai/octogee-fleet --pattern '*_darwin_arm64.tar.gz'
```

[Verify the archive](#verify-release-provenance), extract it, and move
`octogee-fleet` to a directory on your `PATH`. macOS quarantines a binary
downloaded with a browser and refuses to run it; `gh` and `curl` do not mark
downloads that way.

With Go installed, you can build a release from source instead:

```bash
go install github.com/octogee-ai/octogee-fleet@v0.2.0
```

Add `$(go env GOPATH)/bin` to your `PATH` if you installed with Go and your
shell cannot find the command. `octogee-fleet --version` prints the installed
release tag.

This tool was called `fleet` before. If you have a configuration at `~/.config/fleet/config.json`, move it to `~/.config/octogee-fleet/config.json`, and set `OCTOGEE_FLEET_CONFIG` where you set `FLEET_CONFIG`. Sign in again afterwards.

## Build

```bash
go build -o octogee-fleet .
```

## Configure

`octogee-fleet` reads `$OCTOGEE_FLEET_CONFIG`, then `$XDG_CONFIG_HOME/octogee-fleet/config.json`, then `~/.config/octogee-fleet/config.json`.

```json
{
  "environments": {
    "staging": {
      "adminApiOrigin": "https://admin.staging.example.com",
      "oidc": {
        "issuer": "https://accounts.google.com",
        "clientId": "your-client-id.apps.googleusercontent.com",
        "clientSecret": "your-client-secret",
        "scopes": ["openid", "email"]
      }
    }
  }
}
```

An origin or issuer must use `https`. Plain `http` is accepted only for a loopback address, so credentials never cross a network unencrypted.

## Sign in

The [local Cloud install](https://github.com/octogee-ai/octogee-cloud/blob/main/docs/kind.md#operate-the-fleet) generates a Fleet configuration and a local operator key. For Google sign-in on a hosted installation, follow the steps below. `octogee-fleet` has no tokens of its own.

Set this up once for each platform:

1. In your Google Cloud project, create an OAuth client of the type **TVs and Limited Input devices**. That is Google's name for sign-in from a command line. Google asks you to fill in a consent screen the first time.
2. Put the client's ID and secret in the `oidc` block above. Google does not treat this secret as confidential for this client type.
3. Tell the platform the same client ID and which email addresses are operators. In the Helm chart these are `fleetIdentity.googleClientId` and `fleetIdentity.operatorEmails`.

Then sign in:

```bash
octogee-fleet --env=staging login
```

`octogee-fleet` prints a URL and a code, and you approve the sign-in in any browser. `octogee-fleet` keeps the session in `$XDG_STATE_HOME/octogee-fleet/<environment>.json` or `~/.local/state/octogee-fleet/<environment>.json` with owner-only permissions (`0600` inside a `0700` directory), envelope-encrypted with AES-256-GCM under a 256-bit key stored in the operating system keyring when available (`/usr/bin/security` on macOS Keychain, or `secret-tool` on Linux with `DBUS_SESSION_BUS_ADDRESS`; set `OCTOGEE_FLEET_TOKEN_STORE=file` to disable keyring encryption on headless systems). It checks the token's expiry, renews it automatically within a minute of expiring, and evicts a cached bearer on `401`. Other issuers that offer the OAuth device authorization grant can be added to the platform later. A session belongs to the issuer, client and Admin API origin it was made for, so changing any of them asks you to sign in again.

```bash
octogee-fleet --env=staging logout
```

`logout` deletes both the session file and its keyring entry.

The `oidc` block takes these fields:

| Field | Meaning |
| --- | --- |
| `issuer` | The issuer URL, exactly as the issuer's discovery document states it |
| `clientId` | The OAuth client registered for `octogee-fleet` |
| `clientSecret` | Only for an issuer that requires one from an installed application, such as Google |
| `scopes` | Replaces the default `openid email offline_access`. Google needs `["openid", "email"]`. |

Automation can supply the operator's bearer through
`"tokenCommand": ["program", "arg"]`. Replace `oidc` with this setting and Fleet
runs the command from the configuration file's directory, automatically re-running
it when a returned JWT bearer approaches its `exp` claim (one-minute skew) or is
rejected with `401`. The Admin API validates the token it prints.

## Use

```bash
octogee-fleet --env=staging gateway ls
```

```bash
octogee-fleet --env=staging user migrate ada --to=shared-b
```

```bash
octogee-fleet --env=staging user migrate ada --to=shared-b --apply
```

```bash
octogee-fleet --env=staging sizing set standard --file=standard.json --apply
```

```bash
octogee-fleet --env=staging user migrate ada --to-isolated=standard
```

Mutating commands are a dry run until you pass `--apply`: they print the request and the Admin API checks it without changing anything. An applied change prints what it did and the operation id to follow it with `octogee-fleet ops inspect`.

After correcting the cause of a parked operation, inspect its journal entry and preview the resume. Add `--apply` to submit the request. The controller rechecks the original operation on its next attempt. Inspect it again to confirm the outcome.

```bash
octogee-fleet --env=staging ops inspect op-123
octogee-fleet --env=staging ops resume op-123 --reason="controller updated"
```

Run `octogee-fleet help` for the command list, `octogee-fleet help <command>` or `<command> --help` for a command's flags and examples. A mistyped command or flag gets a suggestion.

### Output

At a terminal, output is coloured, with `✓`, `⚠` and `●` marks and times such as `3m ago`. Piped output has the same columns as plain text, with absolute times and no spaces inside a cell where it can avoid them. Set `NO_COLOR` or pass `--no-color` to drop the colour; set `FORCE_COLOR` or `CLICOLOR_FORCE` to keep the terminal output when piping.

Every command that prints data takes `--format=json`. Reads print the Admin API's response, with absolute times. A mutation prints its request with the dry run's plans, or with the Admin API's response once applied. JSON is never coloured, and warnings go to stderr.

### Shell completion

```bash
octogee-fleet completion zsh > "${fpath[1]}/_octogee-fleet"
octogee-fleet completion bash > ~/.local/share/bash-completion/completions/octogee-fleet
octogee-fleet completion fish > ~/.config/fish/completions/octogee-fleet.fish
```

## Documentation

- [The command line](docs/octogee-fleet-cli.md)
- [The Admin API it calls](docs/admin-api.md)
- [Build and review a change with a teammate](https://github.com/octogee-ai/octogee-cloud/blob/main/docs/team-project.md)
  on a Cloud build with Project home. Fleet provisions and places each teammate.
  They sign in to Project home with their own Mattermost accounts.

## Test

```bash
go test ./...
```

The tests run the real command line against a recording Admin API and OIDC issuer over HTTP.

## Verify release provenance

The release workflow attests each archive. Before extracting a downloaded
archive, verify it with the GitHub CLI, substituting its actual filename:

```bash
gh attestation verify ./octogee-fleet_v0.2.0_darwin_arm64.tar.gz --repo octogee-ai/octogee-fleet
```

To compare against `checksums.txt` instead, download it beside the archive and run
`sha256sum --ignore-missing -c checksums.txt`.

## Contributing and security

Use [Contributing](CONTRIBUTING.md) to run the checks locally and sign off commits.
[Checks](https://github.com/octogee-ai/octogee-fleet/actions/workflows/checks.yml)
runs Go tests, static checks, dependency review, and `govulncheck`. See the
[security policy](SECURITY.md) for private reporting and supported versions.
