<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/mark/hatch-banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/mark/hatch-banner-light.svg">
    <img src="docs/mark/hatch-banner-light.svg" width="186" alt="hatch">
  </picture>
</p>

# hatch

One small command for the checks that Go projects share: layers, namelist

[![Latest release](https://img.shields.io/github/release/birdtable/hatch.svg)](https://github.com/birdtable/hatch/releases)
[![Go reference](https://pkg.go.dev/badge/github.com/birdtable/hatch.svg)](https://pkg.go.dev/github.com/birdtable/hatch)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

hatch runs the checks around your Go code: tests, secrets, git hooks, releases. It judges them the same way on every machine, and you pin one copy for all your projects.

## Features

- Runs `go test` and tells you green or red by the rule you set: failed, skipped, or no test ran at all.
- Scans a push for secrets and private names before it leaves your machine, and shows you where, never what.
- Installs git hooks from your main branch, so a branch you check out can't swap in its own.
- Checks a release: the tree before you tag it, the checksums and archives after you build them, and the public API.
- Holds a tier to its time, with the machine's load taken into account, and kills a hung command with everything it started.
- Works the same on Linux, macOS and Windows.

## Install

```sh
go install github.com/birdtable/hatch/cmd/hatch@latest
```

You need Go 1.27.4 or later. To pin hatch in a project instead, add it to a tool module and call it from there:

```sh
go tool -modfile=tools/hatch.mod hatch <command>
```

## Quick start

List the packages of your module, without the ones you leave out:

```sh
hatch tests packages 'github.com/birdtable/hatch/internal/...'
```

```
github.com/birdtable/hatch/cmd/hatch
```

Then run them. You say which results make the run red, and which words end the verdict line:

```sh
hatch tests --timeout 10m --red-when failed,none-ran --green-word ship --red-word hold ./...
```

```
hatch tests: <n> passed, 0 failed, 0 skipped: ship
```

The first command is a Go example test in this repository, so it runs on every change.

## Commands

| Command | What it does |
|---|---|
| `hatch tests` | Runs `go test` and judges the counts by the rule you name. A run that hangs is killed, tree and all. |
| `hatch budget` | Holds a tier to its time. A run over time is noted, not failed, when the machine was busy. |
| `hatch secrets` | Runs your pinned gitleaks over the history, a range, a ref, the staged files or the tree, and is green only when it scanned what git counts. |
| `hatch names` | Looks for a list of hashed names in the tree, the branch, the history and any text you pass in. A name is never printed. |
| `hatch leak` | The check of a push: your hooks, the shared public-text patterns, private names and secrets in what the push adds. |
| `hatch hook` | Runs a git hook's task with a clean environment, on the tree being pushed. `arm` installs your main branch's hooks into a clone. |
| `hatch tag` | Checks a tree is what a release must be, before the tag and after it. |
| `hatch release check` | Checks a release folder against its checksum file, and each archive for entries that unpack differently on some system. |
| `hatch apigate` | Holds a module's public API the same on macOS, Linux and Windows, and each break since the last tag written down. |
| `hatch age` | Refuses a Go module version younger than the window you set. |
| `hatch tools` | Fetches the release programs you pin by sha256 and checks that each one in place is the pinned program. |
| `hatch fuzz` | Finds every fuzz target and runs each one for a bounded time. |
| `hatch oscode` | Finds code that knows one operating system, with a list of what is not yet mended that only falls. |
| `hatch each` | Runs one command for each system you name, all together, with `GOOS` and `GOARCH` set. |
| `hatch peak` | Runs a program and reports the memory peak of it and everything it starts. |
| `hatch start` | Runs a built program several times and holds the best run to a limit. |
| `hatch runs`, `writes`, `size`, `fmt`, `lap`, `census`, `charter`, `layers plants` | Smaller checks: which package starts which program, what a command wrote, how big the code is, gofmt, timing a tier, what differs by system, a README tagline against its packages, and your layer rules against planted imports. |

Every flag, exit code and rule is in the [command reference](docs/commands.md). Run a command with no flag to see its usage.

## Packages

hatch is a command with two public Go packages. Everything else is internal.

| Package | What it does | Built on |
|---|---|---|
| [`layers`](layers/README.md) | Reads a module's layer table and answers what may import what. | [go.yaml.in/yaml](https://pkg.go.dev/go.yaml.in/yaml/v3) |
| [`namelist`](namelist/README.md) | Reads a hashed list of forbidden names and finds them in a text, the list `hatch names` reads. It prints nothing and opens no file. | The standard library |

The command also requires [go-proc](https://github.com/birdtable/go-proc) to start programs and kill them with their children, [go-gitrun](https://github.com/birdtable/go-gitrun) to run git with limits on time and output, [go-files](https://github.com/birdtable/go-files) to read files without following links and to place fetched programs, [go-testkit](https://github.com/birdtable/go-testkit) to read the Taskfile in hatch's own tests, [golang.org/x/mod](https://pkg.go.dev/golang.org/x/mod) to tell a release from a pseudo-version and read a pinned modfile, [golang.org/x/tools](https://pkg.go.dev/golang.org/x/tools) to load a module's packages with their types for `hatch oscode calls`, [mvdan.cc/sh](https://github.com/mvdan/sh) to read shell scripts for `hatch oscode words`, [regexp2](https://github.com/dlclark/regexp2) to read the shared public-text patterns, which are JavaScript regular expressions, and [gotestsum](https://pkg.go.dev/gotest.tools/gotestsum) to read the events of `go test -json`.

## Platforms

Tests run on CI on Linux and Windows (amd64) and macOS (arm64). hatch builds and vets, but isn't tested, on Linux and Windows arm64 and macOS amd64.

Windows has no load average, so `hatch budget` reports it as unknown there, and forgives an overrun by the share of the CPUs that were busy only when the caller passes `--busy-share`.

## Compared with

- **[gotestsum](https://github.com/gotestyourself/gotestsum)** prints nicer test output. hatch reads the same events and adds a verdict you can gate on. Use gotestsum alone if all you want is a readable run.
- **[gitleaks](https://github.com/gitleaks/gitleaks)** finds secrets. hatch runs it for you, pinned, and checks nothing in the repository can quiet it. Use gitleaks alone for a quick scan.
- **[lefthook](https://github.com/evilmartians/lefthook)** and **[pre-commit](https://pre-commit.com)** manage hooks for many languages. hatch is Go only, and installs hooks from your main branch so a pushed branch can't change them. Pick those if you want a hook for every tool.
- **[Task](https://taskfile.dev)** and **make** run your steps. hatch doesn't replace them. It judges what they ran.

## Status

hatch is v0. A command's flags and output may change between minor versions, and so may the `layers` and `namelist` packages. Changes are listed in the [changelog](CHANGELOG.md) and on the [releases](https://github.com/birdtable/hatch/releases) page. The files in `api/` hold what is declared about their public surface.

## Docs

- [Command reference](docs/commands.md)
- [Git hooks](docs/hooks.md)
- [pkg.go.dev](https://pkg.go.dev/github.com/birdtable/hatch)
- [Contributing](CONTRIBUTING.md)
- [Security](SECURITY.md): please report a vulnerability privately.

## License

Apache-2.0. See [LICENSE](LICENSE).
