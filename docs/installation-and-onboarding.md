# Installation And Onboarding

This guide covers the fastest way to build Lele, initialize its local state, and start the main services.

## Requirements

- Go toolchain compatible with the project
- `make`
- `bun` for building the embedded web UI

## Build From Source

```bash
git clone https://github.com/xilistudios/lele.git
cd lele
make deps
make build
```

Build output:

- platform binary: `build/lele-<platform>-<arch>`
- convenience symlink: `build/lele`

`make build` also builds the embedded web assets and runs code generation.

## Install Locally

```bash
make install
```

Default install path:

```text
~/.local/bin/lele
```

`install.sh` requires `sha256sum` or `shasum` (the checksum is mandatory) and
verifies the release's ed25519 signature before downloading the archive when
`openssl` ≥ 3.0 is available; an older or non-OpenSSL build downgrades to the
checksum-only path with a loud warning. A release with no signature (`.sig`)
is refused by default; pass `--allow-unsigned` (or set
`LELE_ALLOW_UNSIGNED=1`) to install it on the checksum alone. See
`docs/release-signing.md`.

## First-Time Setup

Run:

```bash
lele onboard
```

The onboarding flow can:

- create `~/.lele/config.json`
- create the default workspace templates
- enable the web UI
- enable the native channel automatically when web is enabled
- generate a pairing PIN
- start `gateway` and `web` immediately

## Default Local Layout

Lele stores data under:

```text
~/.lele/
```

Typical files and directories:

```text
~/.lele/
├── config.json
├── logs/
├── lele.db            # SQLite store (paired clients + pending PINs when available)
├── native_clients.json # JSON store (used only when SQLite is unavailable)
├── tmp/
└── workspace/
```

## Start Services Manually

### Agent CLI

```bash
lele agent
lele agent -m "Summarize this repository"
```

### Gateway

```bash
lele gateway
```

## Web + Native Local Flow

Recommended local setup:

1. Run `lele onboard`
2. Enable the web UI
3. Generate a pairing PIN
4. Start `lele gateway`
5. Open the local web app and pair using the PIN

## Useful Make Targets

```bash
make build
make build-all
make test
make fmt
make vet
make check
make clean
```

## Common Paths

- config: `~/.lele/config.json`
- logs: `~/.lele/logs` (written as `info-YYYY-MM-DD.log` / `errors-YYYY-MM-DD.log`)
- workspace: `~/.lele/workspace`

> **Legacy paths**: `~/.lele/web.pid` and `~/.lele/logs/web.log` are **not
> written by current builds** — they belonged to the old standalone web
> process. The gateway serves the web UI itself and logs to the daily files
> above, so nothing in the repo creates or reads those two files.

## Related Docs

- `docs/session-and-workspace.md`
- `docs/web-ui.md`
- `docs/client-api.md`
- `docs/release-signing.md`
- `docs/troubleshooting.md`
