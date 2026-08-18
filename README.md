# vsixget

A small, dependency-free Go tool that downloads `.vsix` packages from the
[Visual Studio Code Marketplace](https://marketplace.visualstudio.com/vscode)
for a list of extension IDs.

## Usage

```
vsixget [flags] [extensions-file]
```

| Flag | Default | Description |
| --- | --- | --- |
| `-o <dir>` | `.` | Directory to download `.vsix` files into |
| `-platforms <list>` | `universal,web,linux-x64,win32-x64` | Comma-separated target platforms to download when published |
| `-version` | | Print the version and exit |

The extensions file (default `extensions.txt`) lists one extension ID per
line, in the `publisher.extension` form shown on each extension's marketplace
page. Blank lines and `#` comments are ignored:

```
# Core tooling
golang.go
esbenp.prettier-vscode

rust-lang.rust-analyzer  # platform-specific: linux-x64 and win32-x64 builds
```

For every extension, vsixget determines the **latest stable version**
(pre-releases are skipped) and downloads it for each requested target platform
it is published for. Most extensions only publish a `universal` build, so that
is all you get for them; platform-specific extensions such as
`rust-lang.rust-analyzer` yield one file per matching platform. A platform
counts as published only if it has a build at that latest stable version — so
platforms an extension stopped shipping (for example the years-old `universal`
packages of extensions that later went platform-specific) are skipped rather
than downloaded as if current, matching how VS Code itself resolves target
platforms. Files that already exist in the output directory are skipped, so
re-running only fetches what changed. It is an error only when an extension's
latest stable version covers none of the requested platforms.

Downloads are named like the marketplace does:

```
golang.go-0.48.0.vsix
rust-lang.rust-analyzer-0.4.2560@linux-x64.vsix
```

### Target platforms

`universal` (the platform-independent build) plus the marketplace's target
platform identifiers: `win32-x64`, `win32-arm64`, `win32-ia32`, `linux-x64`,
`linux-arm64`, `linux-armhf`, `alpine-x64`, `alpine-arm64`, `darwin-x64`,
`darwin-arm64`, and `web`. Anything else is rejected with an error, so a typo
cannot silently shrink the mirror. Example:

```
vsixget -o ./vsix -platforms universal,darwin-arm64 extensions.txt
```

## Install

Download a binary from the [releases page](https://github.com/Saku75/vsixget/releases),
or build from source (Go 1.24+, no dependencies):

```
go build .
```

## Releases

Pushing a version tag (`v` followed by a digit, e.g. `v1.0.0`) that points to
a commit on `main` triggers the
[release workflow](.github/workflows/release.yml), which runs the tests and
publishes a GitHub release with `linux-amd64` and `linux-arm64` binaries plus
a `SHA256SUMS` file. The workflow refuses to release — the run fails with an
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
