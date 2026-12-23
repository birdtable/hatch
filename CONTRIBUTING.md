# Contributing

Issues and pull requests are welcome.

## Running the tests

hatch pins its own tools, so nothing needs installing beyond Go. `task` below is the pinned [Task](https://taskfile.dev), run as `go tool -modfile=tools/task.mod task`.

```sh
task hooks       # per clone, and after main moves: hatch hook arm installs origin/main's hooks/ in the git dir
task armed       # hatch hook armed: proves git runs that install here, and no branch's own hooks
task pre-commit  # format, vet and the lint of the Taskfile, by name; a commit runs gofmt alone
task pre-push    # hatch leak: what a push would publish, no test; a push runs it. CI runs the tests on the pull request
```

`task --list` shows the rest.

Before a push, lint the packages a change touches, named in place of the two here: `go tool -modfile=tools/golangci-lint.mod golangci-lint run ./internal/leak ./internal/hook`.

A clone that points `core.hooksPath` at `hooks/` runs the hooks folder as the checked-out tree has it, so a branch can change what runs on your machine. Check out an outside pull request only in a clone where the hooks aren't installed, or read it on GitHub. A test on CI keeps `hooks/` to `pre-commit` and `pre-push` alone. That keeps another hook off main, not off your machine: git runs a branch's hooks when you check it out, before any test of it runs.

## Pull requests

- One change to a pull request, with a test that fails without it.
- A commit message says what changed and why, in a short first line.
- Add a note for the change log with `changie new`; a change with no effect on users needs none.
- Keep to the code's style: `gofmt`, `go vet` and the lint in `.golangci.yml` are part of the tiers.
