# Git hooks

How `hatch hook` runs a repository's hooks, and how `hatch hook arm` installs them. Every flag is in the [command reference](commands.md).


A hook is one committed line that runs `hatch hook`, and its flags are the whole of its setup:

```sh
#!/bin/sh
exec go tool -modfile=tools/hatch.mod hatch hook pre-push --remote="$1" --url="$2" \
  --sources hooks/pre-commit,tools/hatch.mod,tools/hatch.sum \
  --full-when refs/heads/main \
  -- go tool -modfile=tools/task.mod task pre-push
```

git's remote name and URL go in `--remote` and `--url`, as above. A pre-push line, the built-in check or a task's, also takes them as its first two arguments, bare and in git's order (`"$@"`), alone or with both flags beside them, which must agree. A third bare argument, one bare argument, one flag beside the pair, a disagreeing flag, and a name or URL that starts with `-` are exit 2.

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
- **A worktree can be held to a hatch no older than the armed one.** Off by default: `hatch hook arm --worktree-hatch <path>` names the hatch a worktree's own task runs, from the top of the worktree (`.tools/bin/hatch`; where programs end in `.exe`, that file first). **It needs a `pre-push` that starts the installed hatch**, the one beside the hook:

  ```sh
  d=$(cd "$(dirname "$0")" && pwd)
  exec "$d/hatch" hook pre-push --remote="$1" --url="$2" --sources <paths> -- <task>
  ```

  With the setting on, `hatch hook pre-push` run by any other program refuses the push. A hook that starts `go tool -modfile=tools/go.mod hatch` runs the worktree's own pin and does not go with this setting: from a worktree whose pin has this check it is refused, and from one whose pin is older nothing is checked. The library shim does not go with it either, and `arm` refuses the setting there. `arm` also refuses it where the hatch it installs is from before v0.23.0, the first release with the check (in hatch's own clone, whose hatch names no version), and `armed` is not green for such an install.

  Under that condition, the installed `pre-push` reads the worktree hatch's build info, without running it, before any task, and refuses the push unless it is `github.com/birdtable/hatch` at a release no older than the installed hatch. A hatch that is missing, is no Go program, is another program, has a replaced module or is a local build is refused. It reads the file in the pushing worktree: a task in a throwaway tree runs that file only where `--tools` links its folder. The setting is in the install, never in the pushed tree. The bar is the installed hatch's version, not the repo's pin: a clone armed long ago holds its worktrees to that version only, and arming again with a newer pin raises the bar, at which every older worktree stops at its next push until it takes main. A repository that moves its pin therefore needs the hook to arm again, as hatch's own does when main moves. Build info is what a file says of itself: this stops a worktree that fell behind, not a person who means to get round it.
- **Both refuse what would point them elsewhere:** a `GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR` or `GIT_CONFIG*` variable (but `GIT_CONFIG_NOSYSTEM`, and a `GIT_CONFIG_GLOBAL` naming the null device, or a readable file outside the work tree that sets no hook and includes no file), a folder that is not the top of its work tree, a hooks folder in the ref that holds a link, a folder or a submodule, and an install that is a link or holds anything but files.

