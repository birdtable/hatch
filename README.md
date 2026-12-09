<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/mark/hatch-banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/mark/hatch-banner-light.svg">
    <img src="docs/mark/hatch-banner-light.svg" width="241" alt="hatch">
  </picture>
</p>

# hatch

One small command for the checks that Go projects share: layers

<p>
  <a href="https://github.com/birdtable/hatch/releases"><img src="https://img.shields.io/github/release/birdtable/hatch.svg" alt="Latest release"></a>
  <a href="https://pkg.go.dev/github.com/birdtable/hatch"><img src="https://pkg.go.dev/badge/github.com/birdtable/hatch.svg" alt="Go reference"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="License: Apache-2.0"></a>
</p>

hatch judges a test run, a tier's time, a git history and a Go module the same way on every machine. You tell it what counts as red, and it holds that line. It assumes nothing about your project, so one pinned copy serves them all.

## Install

```sh
go install github.com/birdtable/hatch/cmd/hatch@latest
```

Or pin it in your project's own tool module and call it from there:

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

Then run them. You say which counts make the run red and which words end the verdict line:

```sh
hatch tests --timeout 10m --red-when failed,none-ran --green-word ship --red-word hold ./...
```

```
hatch tests: <n> passed, 0 failed, 0 skipped: ship
```

The first command is also a Go example test in this repository, so it is checked on every run.

Add `--json <file>` before the Go arguments to keep the run's `go test -json` stream in a file, red or green, such as for `gotestsum tool slowest --jsonfile <file>`.

## What's inside

| Command | What it does |
|---|---|
| `hatch tests` | Runs `go test` and judges the counts by the rule you name. A run that hangs is killed, tree and all. |
| `hatch budget` | Holds a tier to its time. An overrun is noted, not failed, when the machine was loaded. Under `--cpu` it prints the 1-minute load and the CPU count, and a CPU time over budget with the load above the CPU count is void (`time void: load L on N CPUs`): the tier's result is its command's. A command still running at ten times its wall limit is killed as hung; above the CPU count that multiple scales with the load, up to 40 times. |
| `hatch secrets` | Runs your pinned gitleaks over the one mode you name (`--all`, `--range`, `--ref`, `--staged` or `--tree`, the work tree with unstaged edits), once per `--config`, and is green only when gitleaks scanned what git counts and found nothing. A `--config` inside the scanned tree is rules the repository holds, so name one outside it where you can. With `--range` or `--staged`, a commit of what is scanned that adds or changes a tracked file `--config` names, or one it is read through by a link, in any folder and under any name, is red, so a pull request that edits its own tracked rules does not pass a range scan; `--all`, `--ref` and `--tree` do not refuse that change, and a deletion passes. With `--range` or `--staged`, a `--config` in the work tree whose `[extend]` table holds more than `useDefault`, or that holds the word `extend` elsewhere outside a comment line, is red, as gitleaks would read another file from the tree; A `--config` outside the work tree is read for its `[extend]` path only, relative to the work tree's top as gitleaks reads it: a file of the tree it leads to is held as an in-tree config is. With every `--config` outside it, nothing in the repository silences it: a `.gitleaksignore`, a `gitleaks:allow` comment, a path holding `gitleaks.toml` that is a link, sits in a folder or is named by no `--config`, a root `.gitleaks.toml` when no `--config` is named, a shallow clone and a grafts file are each refused. A regular file in the work tree's root whose name holds `gitleaks.toml` passes when `--config` names it; gitleaks's default allow-list skips the named file's own text, so a secret written in it is not found. A commit of what is scanned that leaves a file `--config` names in the root, whatever its name, as a link or a submodule is red. |
| `hatch names` | Checks a hashed list of forbidden names against the tree, the branch, the history past a base and the text you give it, and prints what it read. The list is named by an absolute path and must lie outside the work tree, in any spelling (`--outside-tree` is kept for v0.9.0's callers and ignored); `HATCH_MOUNTS` names the trusted mounts it may lie on. A name never prints: a finding is `<name>` and its line. |
| `hatch runs` | Finds which package starts which outside program, and judges that against a rules file. |
| `hatch age` | Refuses a Go module version younger than the window you set. |
| `hatch writes` | Holds a command to writing nothing under a root, and lists what it wrote. |
| `hatch tag` | Holds a tree to what a release built from it must be, before the tag and after. |
| `hatch tools` | Fetches the release programs you pin by sha256, the tools that are not Go, released in an archive or as the program itself, and checks with no network that each one in place is the pinned program and runs. |
| `hatch workflows` | Holds the CI workflows to actions pinned by a full commit sha, a read-only token, no secret you did not name with `--allow-secret`, and no `pull_request_target`. Each failure names the file, the line and the rule. |
| `hatch release check` | Holds a release folder to its checksum file both ways, and each `.tar.gz` and `.zip` in it to entries every system unpacks the same way and inside their folder, read as any unpacker reads them. A green is self-consistency and safe entries, not provenance: anything that can write the folder can write its checksum file, so it prints the checksum file's sha256 for you to hold to the one you publish. Opt-in `--run <artifact>=<member> --run-timeout <duration> [--run-expect <regexp>] -- <args>` goes one step further for an archive named for the host: it unpacks that one member into a fresh 0700 temp folder and runs it, bounded in time and output, with a bare environment, red when it exits non-zero, is killed at the timeout or does not print what `--run-expect` says. |
| `hatch hook` | Runs a git hook's task with an allowlisted environment, bounded in time and output. At a push it runs the task on each tree pushed: the clean checkout's in place, and any other in a throwaway worktree. It refuses a commit whose hook files differ from the ones that run. `arm` points a clone at its committed hooks, and `armed` proves it. |
| `hatch leak` | The leak tier of a push, in place of its tests: a change under `hooks/` that does not leave hatch's shim alone there (a file equal to the base ref's, as last fetched, is left out and named), the shared public-text patterns and the private-names list over what the push adds and the name of each ref it publishes, and `hatch secrets` over the range. public-text and names leave out the content of a file that the root `.hatch-exempt` names: one `<blob id> <path>` a line, `#` for a comment. An entry already on the base ref counts as it is and is not read again. An entry the push adds or changes exempts its file in that same push only after the hook has read it clean: before any other step, the hook streams the entry's blob, raw and by its full id, with go-gitrun's `BlobTo`, and reads it in pieces of 1 MiB, under go-gitrun's 4 MiB read cap. The entries are read one at a time, never in parallel, each under a 16 MiB limit: a blob past it is exit 2 and never read. `BlobTo` holds up to about twice its limit, so one read takes about 32 MiB at most. No filter runs, so git-lfs's filter in any configuration is no refusal. `BlobTo` does not hash what it streams, so hatch hashes the bytes it reads as git does a blob, and refuses an entry whose bytes are not its blob id's. The whole read, every entry and piece, is bounded by `--timeout`, the hook's deadline: a read that passes it is exit 2, never a pass. A piece ends at its last newline and the next starts at the line after it, so every line is read whole in one piece and no piece makes a false line start or end. Only a line of 1 MiB or more is cut at the piece's edge, and the next piece then repeats the last 4 KiB of it; that overlap is at least the longest pattern's or name's source text plus one byte (a longer one is exit 2). On such a line alone, both directions hold: a match longer than 4 KiB cut by the edge can escape the read (the bound is on the source text, not on what it matches: an unbounded or counted repeat, or a lookaround, can match more), and the cut can make a false line start or end, which only adds a hit. Each piece is scanned against `patterns.json` and the names list, and the bytes read must hash to the blob id the entry names. A hit, a blob id that is not the pushed file's, or bytes that do not hash to the entry's id refuse the push, printing only the place, the piece number, the count and the class, never the text. A clean read names the entry's path and blob id and how many pieces it took. A blob not read, or not read clean, exempts nothing. A file is left out only at exactly that blob, its path is still read, and the step's line names it with its blob id (by its number in the diff when the path is itself a hit, so the line never prints it; an entry the push adds or changes is named by its number in the pushed list alone, never its path). A malformed list is a refusal. The list is only as strong as the review on the base branch: a repository that holds a `.hatch-exempt` must refuse direct pushes to main. A first push, to an origin that holds no ref, is read whole: every commit and file through every step, every hooks file as new, and secrets over the whole history with hatch's own gitleaks pin and default rules, obeying no config of the push (one allowance: no generic-key finding on a module checksum line of a tools/*.sum file); the report says so. It builds, vets and tests nothing of the pushed packages (that is CI's), and a check it cannot run is a refusal, never a pass. |
| `hatch fuzz` | Finds every Fuzz target with `go test -list`, so build tags count, and runs each alone for a bounded time, a few at once. A failure names its target and the command that replays its input. Never part of a push tier: run it by hand or on a schedule. |
| `hatch charter` | Holds a library's charter line to its packages. The line is the tagline of `README.md` (`<summary>: <part>, <part>`); each public package is a part, by the first element of its path (`uitest/golden` is part of `uitest`), and each part is a package. A package under `internal` or `cmd` is none. A fault is a line on stdout, and a drift is exit 1. |
| `hatch lap` | Times each member of a tier by its wall clock and lists them slowest first when the tier ends, a member that never ended marked. A note, never a check: it cannot fail a tier. |
| `hatch size` | Counts the non-test Go lines of the files git knows (tracked, or untracked and not ignored) and is red above the ceiling you name. `--exclude` takes a git pathspec, `--by-module` adds a line for each `go.mod`. The number is yours: hatch holds none. |
| `hatch fmt` | Runs `gofmt -l` and is red on each file it would change. |
| `hatch each` | Runs one command once for each system you name, all together, with `GOOS` and `GOARCH` set, each system's output held and written whole when it ends, and a line for each: ok or red. The systems and the program are yours. |
| `hatch peak` | Runs a program and reports the memory peak of the set it starts, or samples a running process by `--pid` against a limit: the program, every process it starts, and on macOS the helpers of an app (WebKit's WebContent among them), each process name's own peak, and the limit as within or over. Exits 1 over the limit. |
| `hatch start` | Runs a built program a number of times and holds the best of the runs to a limit. A run past its deadline is killed with every process it started. Exits 1 when the best is over the limit or a run did not exit 0 in its time. |
| `hatch census` | Lists every identifier of the standard library that differs by system, for the `go` on PATH, one line each with why. A report, not a gate. |
| `hatch apigate` | Holds a module's public API on macOS, Linux and Windows, from one host: what differs between the systems, the breaks since the last tag and the marks, each against its file in `api/`. |
| `hatch layers plants` | Proves a module's layer rows are red. Planted packages, one folder for each row, each import what their row forbids and say so in a `// want <rule>` comment; the linter, with depguard alone, lints them, and each issue's file, line and rule must be those of the want lines, no more and no fewer. The table's rows, the lint file's `layers-<path>` rules and the planted folders must name the same folders. With `--system` it then lints the whole module on each system, as `hatch each` does. The table, the rows and the linter are yours. |

One public package:

- [`layers`](layers/README.md) reads a module's layer table, holds it to itself, and answers what may import what.

Every flag, exit code and rule is in the [command reference](docs/commands.md). Run a command with no flag to see its usage.

## Git hooks

A hook is one committed line that runs `hatch hook`, and its flags are the whole of its setup:

```sh
#!/bin/sh
exec go tool -modfile=tools/hatch.mod hatch hook pre-push --remote="$1" --url="$2" \
  --sources hooks/pre-commit,tools/hatch.mod,tools/hatch.sum \
  --full-when refs/heads/main \
  -- go tool -modfile=tools/task.mod task pre-push
```

git's remote name and URL go in `--remote` and `--url`, as above. A remote may be named like a flag, so a line that passes them bare (`"$@"`) is refused, and so is a name or URL that starts with `-`.

- **What runs is what is committed.** Every pushed commit must carry the `--sources` files, and the hook file that runs, as the work tree holds them. A commit whose hook differs is refused, so no other file is read for what runs.
- **The task runs on what is pushed.** Each tree pushed runs the task once. The clean checkout's tree (HEAD's, with no change and no untracked file git does not ignore) runs at the top of the work tree. Any other tree, another commit's or a changed HEAD's, runs in a throwaway tree: a detached `git worktree` in a fresh folder of the account's temp folder, removed after, pass or fail. A clone whose own configuration defines a filter or includes a file gets no such tree: the push is refused before the checkout. A folder that is left is a refusal; a `git worktree remove` that fails while the folder is still deleted is only a note. An index entry marked assume-unchanged or skip-worktree is refused, as git reads neither its change nor its hook files. A push that only deletes runs nothing. At the top, a file git ignores is not read and does reach the task, so the task gets `GOWORK=off` unless go.work is tracked, and `-mod=readonly` at the end of `GOFLAGS` unless vendor/modules.txt is.
- **`--isolated` runs every push in a throwaway tree**, the clean HEAD's too, so no file git ignores reaches the task.
- **A throwaway tree has no build of its own.** `--tools <folder>` is linked into it at the same path (a symbolic link, or a junction on Windows), and the link is taken away before the tree. `--prepare <arg>` runs the task first with its last argument swapped for `<arg>` (`task pre-push` runs as `task <arg>`: an offline install, say), and a failure there is a refusal.
- **`--merges-into <ref>`** refuses a pushed commit that does not merge into `<ref>`, naming the files that conflict, by git's own `merge-tree`. A ref that names no commit is a refusal too.
- **The task gets an allowlist.** It gets the variables a program needs on this system, the home-folder ones and what `--keep` names; nothing else passes, in any case. go reads no file of variables (`GOENV=off`), and the private-module names come from the person's own `go env`. pre-commit's task gets the index git names, and pre-push's gets none.
- **The task is bounded.** It is killed, tree and all, at `--timeout` (30 minutes by default) and past 64 MiB of output on a stream. Its own exit code passes through; an end it did not choose is exit 2, and the hook says why.

`--full-when <ref>` gives the task `HATCH_HOOK_FULL=1` when that ref is pushed, else `0`, for a tier that runs everything on the push that lands. Each time it runs, the pre-push hook names the task and git's own flag that skips it.

A library can commit hatch's shim as its `hooks/pre-push` in place of a line of its own:

```sh
hatch hook shim > hooks/pre-push && git add hooks/pre-push && git update-index --chmod=+x hooks/pre-push
```

The shim runs the hatch that `tools/hatch.mod` pins, which runs `hatch leak` and `hatch fmt` on each pushed tree, 10 seconds in all. What a push checks then changes by moving the pin, and `hatch leak` passes the shim without `HATCH_ALLOW_HOOKS`. hatch and every other `github.com/birdtable` module in the pin must be at a release, which the shim checks before go runs and hatch checks again. Neither judges other modules' versions: review of the `tools/hatch.mod` diff does. Any other change under `hooks/` is refused as before.

A clone runs origin/main's hooks once it is armed:

```sh
hatch hook arm     # installs origin/main's hooks/ into the clone's git dir; core.hooksPath points there
                   # a library clone gets the hatch its tools/hatch.mod pins, built from that file and its .sum;
                   # with no pin and no cmd/hatch it copies the hatch on PATH, and armed proves only that the install is that program whole, not where it came from
                   # the first arm, while the pin has no hook arm yet: go run github.com/birdtable/hatch/cmd/hatch@<tag> hook arm
hatch hook armed   # proves it: exit 0 when armed, 1 with the fix when not
```

- **No branch's own hooks run.** arm reads the hooks from the ref's commit (`--from`, `refs/remotes/origin/main` by default), never from the work tree, and installs them into `hatch-hooks` in the clone's git dir, where no checkout, merge or rebase writes. Checking out a branch whose `hooks/` adds or changes a hook runs none of it. Run arm again after main moves: the install is swapped whole.
- **arm never replaces another value.** It replaces a core.hooksPath of the tracked folder (`--hooks`, `hooks` by default) or of its own install, in the clone's own config, which its worktrees share. Any other value is a refusal, and a person looks at it first.
- **In hatch's own clone the check is built from the ref.** When the ref's commit holds `cmd/hatch`, `arm` also builds it into the install (`hatch`, and `hatch.sha`, the commit it was built from), and the committed `pre-push` runs that build's `hatch leak`, building again first when origin/main has moved. A branch that changes `internal/leak` is checked by origin/main's, never its own. Any other clone gets the pinned hatch, or a copy of the one on PATH, as above, recorded in `hatch.pin`.
- **armed proves what git runs.** core.hooksPath is the install alone, and the install holds the ref's hooks, byte for byte and mode for mode, `pre-push` among them, committed as a program (mode 100755).
- **Both refuse what would point them elsewhere:** a `GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR` or `GIT_CONFIG*` variable (but `GIT_CONFIG_NOSYSTEM`, and a `GIT_CONFIG_GLOBAL` naming the null device, or a readable file outside the work tree that sets no hook and includes no file), a folder that is not the top of its work tree, a hooks folder in the ref that holds a link, a folder or a submodule, and an install that is a link or holds anything but files.

## Built on

hatch asks little of your module. Its direct requirements are:

- [go-proc](https://github.com/birdtable/go-proc) starts every program hatch runs, in a tree it can kill, and reads the load.
- [go-gitrun](https://github.com/birdtable/go-gitrun) runs every git command hatch reads a repository with, as a typed verb with its own limits on time, output and what a value may hold.
- [go-files](https://github.com/birdtable/go-files) lists a tree by handle, without following a link, reads a trusted file, places a fetched program whole, and makes a throwaway tree's fresh folder and its link to the tools.
- [go.yaml.in/yaml/v3](https://pkg.go.dev/go.yaml.in/yaml/v3) reads the layer table for `layers`, the lint file for `hatch layers plants`, the pins file for `hatch tools`, and the Taskfile in hatch's own tests.
- [go-testkit/taskfile](https://github.com/birdtable/go-testkit) reads the Taskfile in hatch's own tests.
- [golang.org/x/mod](https://pkg.go.dev/golang.org/x/mod) tells a pseudo-version from a release for `hatch age`, and reads the pinned modfile (`tools/hatch.mod` by default) for `hatch hook arm`.
- [dlclark/regexp2](https://github.com/dlclark/regexp2) reads the shared public-text patterns, which are JavaScript regular expressions, for `hatch leak`.
- [gotest.tools/gotestsum](https://pkg.go.dev/gotest.tools/gotestsum) reads the events of `go test -json` for `hatch tests`.

## Systems

- Tested on CI: Linux and Windows on amd64, and macOS on arm64.
- Built and vetted, not tested: Linux and Windows on arm64, and macOS on amd64.

On Windows there is no load average, so `hatch budget` reports the load as unknown and judges a tier strictly: no CPU time is void there.

## Stability

v0: the API may change between minor versions. hatch is a command, run with `go tool`, and its one public Go package is `github.com/birdtable/hatch/layers`: it reads a module's layer table, holds it to itself, and answers what may import what. Everything else is internal: `cmd/hatch` is a main package, and every other package sits under `internal/`.

The surface of `layers` is held by the files in `api/`: `systems.txt` (what differs between the systems) and `marks.txt` (each exported name with a mark other than experimental), and, from the first break after a tag, one file per version in `api/breaks/`. The api gate (`task api`, a member of the release tier) holds the package to them: the same on Linux, macOS and Windows, and each break since the last tag written down. A change to an exported name is a line of the changelog.

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) says how to run the tests.

## Security

Please report a vulnerability privately. [SECURITY.md](SECURITY.md) says how.

## License

Apache-2.0. See [LICENSE](LICENSE).
