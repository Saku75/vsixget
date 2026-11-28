# vsixget

[![CI](https://github.com/Saku75/vsixget/actions/workflows/ci.yml/badge.svg)](https://github.com/Saku75/vsixget/actions/workflows/ci.yml)

A small Go tool that keeps a local mirror of `.vsix` packages from the
[Visual Studio Code Marketplace](https://marketplace.visualstudio.com/vscode)
for a configured list of extensions — downloading in parallel with a
docker-compose-style live progress view, per-extension version pinning,
resolution for a specific VS Code release, and automatic pruning of outdated
files.

```
[+] Fetching 5 extension(s) 2/5
 ✔ golang.go                 0.48.0 → 0.49.1 downloaded 1 file(s) (28.3 MB)
 ✔ ms-python.python          2026.14.0 up to date (2026.18.0 needs a newer VS Code)
 ⠧ rust-lang.rust-analyzer   linux-x64 0.4.2560 ━━━━━━━╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌  32% 10.6 MB / 33.0 MB
 ⠧ esbenp.prettier-vscode    universal 11.0.0 download failed: 503 Service Unavailable — retrying (2/3)
 · editorconfig.editorconfig waiting
```

## Usage

```
vsixget [flags] [config-file]
```

| Flag | Default | Description |
| --- | --- | --- |
| `-o <dir>` | `.` | Directory to download `.vsix` files into |
| `-j <n>` | `4` | Number of extensions to fetch in parallel (1–16) |
| `-platforms <list>` | from config | Comma-separated target platforms, overriding the config default |
| `-plain` | | Plain line-by-line output instead of the live progress view |
| `-prune` | from config | `-prune=false` keeps outdated files for this run |
| `-check` | | Report what a run would download and prune, without writing anything |
| `-version` | | Print the version and exit |

The live progress view is used when stdout is a terminal; redirected output,
CI, and `-plain` get simple line-by-line logging. Colors respect `NO_COLOR`.
When a run replaces an older mirrored version, the output says so
(`golang.go 0.48.0 → 0.49.1`).

### Check mode and exit status

`vsixget -check` resolves every extension and reports what a real run would
download and prune — without creating, downloading, or deleting anything. It
makes a cheap "are there updates?" probe for cron jobs and CI:

| Exit status | Meaning |
| --- | --- |
| `0` | Success; with `-check`: the output directory is up to date |
| `1` | At least one extension failed, or the run was interrupted |
| `2` | Usage error |
| `3` | `-check` only: the output directory is out of date |

### Reliability

Requests that fail transiently — rate limits, server errors, timeouts,
dropped connections — are retried up to three times with exponential backoff
(honoring `Retry-After`) before the fallback download URL is tried. Every
download is verified to be a VSIX package before it gets its final name, so
an interrupted transfer or an error page served with status 200 by a proxy
or CDN never ends up in the mirror as a broken `.vsix`.

## Configuration

The config file (default `vsixget.json`) is JSON, validated against
[`vsixget.schema.json`](vsixget.schema.json) — reference it via `$schema` to
get completion and validation in your editor:

```json
{
  "$schema": "https://raw.githubusercontent.com/Saku75/vsixget/main/vsixget.schema.json",
  "platforms": ["universal", "web", "linux-x64", "win32-x64"],
  "prune": true,
  "extensions": [
    "editorconfig.editorconfig",
    { "id": "rust-lang.rust-analyzer", "platforms": ["linux-x64", "win32-x64"] },
    { "id": "ms-python.python", "version": "prerelease" },
    { "id": "golang.go", "version": "0.48.0" }
  ]
}
```

An extension is either a plain `"publisher.extension"` string or an object:

| Field | Default | Description |
| --- | --- | --- |
| `id` | required | Extension ID as shown on its marketplace page |
| `version` | `"latest"` | `"latest"` (newest stable), `"prerelease"` (newest including pre-releases), or an exact version such as `"1.43.2"` |
| `platforms` | top-level `platforms` | Target platforms for this extension only |
| `allowRemoved` | `false` | Mirror it even if it is listed as removed for cause, see [Removed extensions](#removed-extensions) |

The top-level settings:

| Field | Default | Description |
| --- | --- | --- |
| `platforms` | `["universal", "web", "linux-x64", "win32-x64"]` | Target platforms for extensions that set none |
| `prune` | `true` | Remove outdated files of listed extensions, see [Pruning](#pruning) |
| `engine` | unset | VS Code version the mirror must be installable on, see [Engine pinning](#engine-pinning) |
| `dependencies` | `"warn"` | `"warn"`, `"ignore"`, or `"error"`, see [Dependencies](#dependencies) |
| `removed` | `"block"` | `"block"`, `"warn"`, or `"ignore"`, see [Removed extensions](#removed-extensions) |

### How versions are picked

For each extension the configured version selector is resolved to one concrete
version, which is then downloaded for every requested target platform it is
published for. Most extensions only publish a `universal` build, so that is
all you get for them; platform-specific extensions such as
`rust-lang.rust-analyzer` yield one file per matching platform. A platform
counts as published only if it has a build at the resolved version — platforms
an extension stopped shipping (for example the years-old `universal` packages
of extensions that later went platform-specific) are skipped rather than
downloaded as if current, matching how VS Code itself resolves target
platforms. It is an error only when the resolved version covers none of the
requested platforms.

Downloads are named like the marketplace does:

```
golang.go-0.48.0.vsix
rust-lang.rust-analyzer-0.4.2560@linux-x64.vsix
```

### Engine pinning

By default `"latest"` means the newest version there is — which may require a
newer VS Code than the machines installing from your mirror run. Set
`"engine"` to their VS Code version and vsixget resolves versions the way that
release of VS Code would:

```json
{ "engine": "1.95.2", "extensions": ["ms-python.python"] }
```

`"latest"` and `"prerelease"` then pick the newest version whose
`engines.vscode` requirement VS Code 1.95.2 satisfies, and the output notes
when a newer one was passed over (`2.5.0 up to date (3.0.0 needs a newer VS
Code)`). An exact version that this VS Code cannot install is an error rather
than a file that would refuse to install later.

### Dependencies

An extension can require other extensions, or be an extension pack that
installs several; installing from a mirror that lacks them stalls. vsixget
reads these relations from the marketplace and reports every required or
bundled extension that is missing from the config:

```
warning: ms-python.python depends on ms-python.debugpy, which is not in the config
```

Set `"dependencies"` to `"error"` to fail the run on such gaps (useful in CI),
or to `"ignore"` to silence them. Extensions built into VS Code are never
reported, and nothing is fetched that the config does not list.

### Removed extensions

Microsoft keeps a public
[list of extensions removed from the Marketplace](https://github.com/microsoft/vsmarketplace/blob/main/RemovedPackages.md),
most of them for cause: malware, impersonation of popular extensions,
untrustworthy publishers. Once an extension is removed the Marketplace stops
serving it — but a mirror keeps serving the last copy it downloaded. So on
every run vsixget fetches that list, and an extension on it that was removed
for cause is not downloaded, has its files deleted from the output directory
(whatever the `prune` setting), and fails the run with the date and reason:

```
 ✘ alex09x.rust-intelligence       removed from the marketplace on 11/25/2026 (Malware) — not mirrored
purged alex09x.rust-intelligence-0.9.0@linux-x64.vsix
purged alex09x.rust-intelligence-1.0.0.vsix
```

Extensions withdrawn at their publisher's own request or as deprecated are
not a threat to anyone holding a copy: they are never blocked and their
mirrored files stay. A file of a removed extension that the config does not
list is reported but, like every file vsixget does not manage, left alone.

Set `"removed"` to `"warn"` to only report listed extensions, or to
`"ignore"` to skip the check. Should an extension have been removed by
mistake and reinstated while still on the list, `"allowRemoved": true` on its
entry exempts it. The list is fetched from `raw.githubusercontent.com`; when
it cannot be reached, mirroring continues, but a blocking run exits with
status 1 because the check did not happen.

### Pruning

Files already present are never re-downloaded, and after a run vsixget removes
files of **listed** extensions that no longer match the configuration: old
versions, dropped platforms, and stale `.part` files. So the output directory
always converges on exactly the configured state, without re-fetching
everything. Files of extensions that failed to fetch, or that are not listed
in the config at all, are never touched. Set `"prune": false` in the config
(or pass `-prune=false`) to keep outdated files instead.

### Target platforms

`universal` (the platform-independent build) plus the marketplace's target
platform identifiers: `win32-x64`, `win32-arm64`, `win32-ia32`, `linux-x64`,
`linux-arm64`, `linux-armhf`, `alpine-x64`, `alpine-arm64`, `darwin-x64`,
`darwin-arm64`, and `web`. Anything else is rejected — in the config by the
schema, on the CLI with an error — so a typo cannot silently shrink the
mirror.

### Migrating from 0.1.x

The plain-text `extensions.txt` list is replaced by the JSON config: each
`publisher.extension` line becomes a string entry in `extensions`. The
`-platforms` default and behavior are unchanged; pruning is new and on by
default.

## Install

Download a binary for Linux (amd64, arm64) or Windows (amd64) from the
[releases page](https://github.com/Saku75/vsixget/releases), or build from
source (Go 1.27+):

```
go build .
```

## Scheduled mirror with GitHub Actions

A starting point for keeping a mirror fresh on a schedule: a workflow, in the
repository that holds your `vsixget.json`, that restores the previous mirror,
syncs it, and publishes the result as an artifact. Because the mirror is
carried over between runs, each run only downloads what changed.

```yaml
name: Mirror extensions

on:
  schedule:
    - cron: "17 3 * * *" # daily
  workflow_dispatch:

jobs:
  mirror:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7

      - name: Install vsixget
        run: |
          base=https://github.com/Saku75/vsixget/releases/latest/download
          curl -fsSLO "$base/vsixget-linux-amd64"
          curl -fsSLO "$base/SHA256SUMS"
          sha256sum --check --ignore-missing SHA256SUMS
          chmod +x vsixget-linux-amd64

      # Carry the mirror over from the previous run. Cache entries are
      # immutable, hence a unique key per run with a prefix to restore from.
      - uses: actions/cache@v6
        with:
          path: extensions
          key: vsix-mirror-${{ github.run_id }}
          restore-keys: vsix-mirror-

      - name: Sync
        run: ./vsixget-linux-amd64 -o extensions vsixget.json

      - uses: actions/upload-artifact@v7
        with:
          name: extensions
          path: extensions
```

Swap the last step for wherever the mirror should live — a release, a file
share, object storage. To be alerted about updates without downloading them,
run `vsixget -check` instead and act on exit status 3.

## Releases

Pushing a version tag (`v` followed by a digit, e.g. `v1.0.0`) that points to
a commit on `main` triggers the
[release workflow](.github/workflows/release.yml), which runs the tests and
publishes a GitHub release with `linux-amd64`, `linux-arm64`, and
`windows-amd64` binaries plus a `SHA256SUMS` file. The workflow refuses to release — the run fails with an
explanatory message — when the tagged commit is not on `main`, so always tag
from an up-to-date `main` checkout:

```
git checkout main && git pull
git tag v1.0.0
git push origin v1.0.0
```

A release can also be cut without pushing a tag: run the Release workflow
manually from the Actions tab (or via the API) and enter the version — the
workflow then creates the tag itself at the current `main` commit after the
same checks.
