# rig

**An agent's "tests pass" expires when the code changes.**

`rig` is a command-line tool that tracks the work of coding agents such as
Claude Code and Codex, and enforces workflow rules you write. A workflow can
tie each test or review result to a commit. When a new commit lands, the old
result stops counting and rig refuses to move the task on:

```text
$ rig task move fix-login tested
rig task move: open → tested refused by its gates
  evals: tests: newest record is at 05958ee; head is d7d9295
```

- **Rules you define.** A workflow file says which states a task passes through
  and what must be true before each move: a passing result at the current
  commit, no open blocking findings, a cap on retry rounds, or any command of
  your own. See [docs/workflows.md](docs/workflows.md).
- **Tasks that outlive the session.** Tasks, findings and notes live in your
  repository's git directory, outside any branch, so the next agent session can
  pick up where the last one stopped. There is no server and no account.
- **A narrow push.** `rig push` takes a task id or a branch name and nothing
  else. It cannot push the default branch, a tag, a refspec or a force push,
  so it is safe to allow without a prompt.
- **GitHub, GitLab and Jira.** The same commands open pull requests and wait
  for CI on both forges, through the `gh` or `glab` login you already have.
  Tasks can link to Jira, GitHub or GitLab issues. rig stores a token only for
  Jira, in the OS keychain unless you choose a file.

Any agent, CI job or person that can run a command can use rig: it has JSON
output and stable exit codes. It records who made each change but does not
authenticate them, so treat its gates as guard rails for cooperating agents,
not as a security boundary.

## Quick start

Try the refusal above in any git repository that has a commit. It needs no
GitHub or GitLab login. First install rig:

```bash
go install github.com/AindriuB/rig/cmd/rig@latest
```

Save this workflow as `workflow.json`. A task can become `tested` only with a
passing `tests` result at the head of its branch:

```json
{
  "name": "tested", "version": 1, "initial": "open", "branch": "task/{slug}",
  "states": {
    "open":   { "action": "implement" },
    "tested": { "action": "merge" },
    "done":   { "final": true }
  },
  "evals": {
    "tests": { "actors": ["tester"], "verdicts": ["pass", "fail"], "pass": ["pass"] }
  },
  "transitions": [
    { "from": "open", "to": "tested", "gates": [{ "evals": ["tests"] }] },
    { "from": "tested", "to": "done" }
  ]
}
```

Create a task, record a passing result, then add a commit:

```bash
export RIG_WORKFLOW="$PWD/workflow.json"
rig task new --slug fix-login --title "Fix the login redirect"

git switch -c task/fix-login
git commit --allow-empty -m "fix login"
rig eval add fix-login --stage tests --verdict pass --actor tester --sha "$(git rev-parse HEAD)"

git commit --allow-empty -m "one more tweak"
rig task move fix-login tested    # refused: the result is for the older commit
```

Record a result for the new commit, and the move goes through:

```bash
rig eval add fix-login --stage tests --verdict pass --actor tester --sha "$(git rev-parse HEAD)"
rig task move fix-login tested
```

In real use, whatever runs your tests records the result. For a workflow with
pull request states, `rig init --template pr-gated` writes a starter file.

## Install

rig needs `git`, and `gh` (GitHub) or `glab` (GitLab) for its forge commands.
Building it with `go install` needs Go 1.27 or later:

```bash
go install github.com/AindriuB/rig/cmd/rig@latest
```

Release binaries for five platforms, with a `SHA256SUMS` file and its
`SHA256SUMS.sig` signature, are on the project's GitHub release page. Releases
are signed from 0.5.2; earlier releases are not, and `rig update` will not
install them.

### Updating

```bash
rig update            # install the latest release
rig update --check    # report only; exit 1 when a newer release exists
rig update --to 0.5.2 # install a given release
```

`rig update` replaces the running binary with the release binary for your
platform. That includes a copy you built with `go install`: it is replaced by
the release binary built from the same tag, not rebuilt from source. It
downloads only from the project's GitHub releases, and installs only after the
signature, the checksum and a run of the new binary's `version` all pass. If
any of them fails, or the directory is not writable, the installed file is
untouched.

A process that is already running keeps the old binary: on Linux and macOS the
old file is replaced, not edited, so a running process keeps its inode, and on
Windows the old binary is moved to `rig.exe.old` (removed on a later run).
Start rig again to use the new one.

#### Automatic updates

`update.auto` sets what rig does after a command finishes:

- `off` (the default): nothing.
- `notify`: when a newer release exists, print one line to stderr.
- `install`: install it, and print one line to stderr.

Set it in the global file only (`rig config set update.auto notify --global`);
a repository cannot turn it on. rig checks at most once every 24 hours, and
never changes the command's exit code. It does nothing in CI (`CI` set), when
stderr is not a terminal, with `--json`, for `rig update` and `rig version`,
and when the check cannot reach GitHub within 2 seconds.

## Using rig with Claude Code

[rig-crew](https://github.com/AindriuB/rig-crew) sets Claude Code up to work
through rig tasks. It installs agents, skills and rules, and permission
settings that allow commands such as `rig task move` and `rig push` without a
prompt and deny others, such as `rig task new`. Installing it needs Go. In your
project's folder:

```bash
go install github.com/AindriuB/rig-crew/cmd/rig-crew@latest
rig-crew install --role developer --harness claude --workflow solo --project . --dry-run
rig-crew install --role developer --harness claude --workflow solo --project .
```

The dry run lists the files and writes nothing. The install sets `RIG_WORKFLOW`
for Claude Code only, so set it in your own shell before you create a task.
`owns` names the files the task may change. Include the test file, because the
agent writes a failing test first:

```bash
export RIG_WORKFLOW="$HOME/.rig/workflows/solo.json"
rig task new --slug fix-login --title "Fix the login redirect" \
  --field owns=login.go --field owns=login_test.go
```

Start Claude Code in the same folder and use the installed skills: `/pick`
starts a task in its own worktree, `/loop-task` implements and reviews it, and
`/ship-pr` opens the pull request. Merging is left to you.

`rig task log` shows what happened to a task, whichever session did it. Here a
review sent the task back once before it was verified:

```text
$ rig task log fix-login
...
4  2026-12-23T11:37:47Z  developer  transition  {"from":"implementing","to":"changes"}
5  2026-12-23T11:37:47Z  developer  count  {"counter":"rounds","by":1}
6  2026-12-23T11:37:47Z  developer  transition  {"from":"changes","to":"implementing"}
7  2026-12-23T11:37:48Z  developer  finding-status  {"finding":"01MAHB2VVZPC3GFYGW5AF0FR1T","status":"fixed"}
8  2026-12-23T11:37:48Z  developer  note  {"id":"01MAHB2X499NMMF2DHHWJWFPGK","short":"n-fpgk","kind":"decision","text":"Keep the query string as is"}
9  2026-12-23T11:37:48Z  developer  transition  {"from":"implementing","to":"reviewed"}
10  2026-12-23T11:37:49Z  developer  transition  {"from":"reviewed","to":"verified","sha":"abde466b40b074854496cf2659c044a5a4d382e3"}
```

## Commands

```text
usage: rig <command>

Tasks:
  rig task <subcommand>                     Create, show, list and move tasks

Findings and notes:
  rig finding <subcommand>                  Record and list review findings
  rig note <subcommand>                     Add and list notes
  rig eval <subcommand>                     Record and list evaluator verdicts

Planning:
  rig workflow <subcommand>                 Show or check the workflow
  rig next                                  List the tasks that are ready to work on
  rig context <task>                        Print the context an agent needs for a task
  rig status                                Show a summary of tasks by state

Branches and pull requests:
  rig push <task|branch>                    Push a task or record branch to origin
  rig clean                                 Remove stale worktrees, branches and build output
  rig pr <subcommand>                       View, list, open and wait for pull requests

Tracker:
  rig tracker <subcommand>                  Pull, push, refresh and report tracker issues

Hooks:
  rig hooks <subcommand>                    Start, deliver and inspect queued hooks
  rig events                                List events across all tasks, from a cursor

Setup:
  rig init --template <name>                Write a starter workflow file
  rig config <subcommand>                   Get, set and list config values
  rig login [<service>]                     Log in to github, gitlab or jira, or show login status
  rig logout <service>                      Log out of jira; github/gitlab print the gh/glab command
  rig update                                Update rig to the latest release
  rig version                               Print the rig version
  rig features                              List what this rig can do, by name

Help:
  rig help [<command> | --all]              Show a command's forms, or every command
```

`rig help <command>` prints a command's forms and flags, for example
`rig help task`. [docs/commands.md](docs/commands.md) lists every form with its
flags, what it does and its exit codes.

An unknown flag always exits 2. `--json` output and the exit codes are a
stable contract, described in [docs/design.md](docs/design.md). The store and
the task commands are described in [docs/phase-2.md](docs/phase-2.md), config
and login in [docs/phase-2.5.md](docs/phase-2.5.md), and the workflow file
format, with a worked example, in [docs/workflows.md](docs/workflows.md).

Tasks live in `refs/rig/` and `.git/rig/` of the clone, so they stay on your
machine: rig does not push or fetch them, and a repository looks the same to
anyone who does not use rig. With no setup, rig uses a small built-in
`basic` workflow (`open`, `active`, `done`).

## Claims

A claim says that one session owns a task's worker. rig takes the holder as
plain input and reads no agent harness's variables.

The holder is `--pid <n>` else `RIG_CLAIM_PID`, and `--session <id>` else
`RIG_CLAIM_SESSION` (the session must not contain `/`). The pid must be a
running process, or the command is refused with `holder-invalid`. A holder is
recorded as `<machine>/<pid>/<start>/<session>`, where the machine id is a
random id kept in rig's user directory and the start time is the process's.

```sh
# a harness-neutral worker: any program can be the holder
RIG_CLAIM_PID=$$ RIG_CLAIM_SESSION=worker-1 rig task claim 115-docs --json
```

rig judges the current holder from the asking session:

| holder | judgement | `claim` | `take-over --expect <id>` |
|---|---|---|---|
| the asker itself | `own` | succeeds, writes nothing and returns the current claim: same id, same sha | the same |
| same machine, process still runs | `live` | refused `claim-held` | refused `claim-held` |
| same machine, process gone or restarted | `dead` | replaces it at once | succeeds |
| another machine, or unparseable | `unknown` | refused `claim-held` | succeeds |

An own `claim` or `take-over` keeps the claim id, so a session can claim
again and keep using the id it already holds. A failed liveness check counts as
`live`. With no claim, `claim` succeeds and
`take-over` is refused `claim-superseded`; so is a `--expect` that is not the
current claim's id. **A claim never expires with time**: no age frees it, only
the holder's death, `release` or `take-over`. `release --claim <id>` of an
older id is refused `claim-superseded`.

Once a task is claimed, a `rig task spend`, an `eval add` of a fenced stage
and a move through a `claim` gate must carry `--claim <id>`, else they are
refused `claim-held`. Any `--claim` that is not the current claim is refused
`claim-superseded`.
`rig task move --claim <id> --release-on-refusal` writes a release of that
claim, naming the refused move, when the move is refused. A move that
succeeds keeps the claim. The workflow's `claim` gate is in
[docs/workflows.md](docs/workflows.md#gates).

## Situation

`rig task situation <task> [--pid <n>] [--session <id>] [--offline]` prints one
JSON document and writes nothing:

| Field | Content |
|---|---|
| `task` | `id`, `short`, `slug` |
| `state` | `recorded` and `effective` |
| `head` | `branch`, `sha` (`""` with no branch) and `worktree`: the absolute path of the worktree (the main checkout counts) that has the branch checked out, the first git lists whose folder exists and holds a `.git` entry; `""` when there is none, or during a rebase or bisect in it |
| `shas` | per state with a recorded sha: `sha`, `atHead`, `staleReason` |
| `evals` | per stage of the workflow's `evals`: `stage`, `status` (`pass`, `fail`, `stale`, `missing`), the deciding `record` (with its `spec`, `run` and `evidence`, each left out when it has none), `superseded`; a failing stage adds `reason`, and `details` when its `specField` or `criteriaField` check fails |
| `findings` | `open` count, and `blocking`: open findings of a blocking severity by their `route` field (`none` when unset), as short ids |
| `claim` | null, or `id`, `holder`, `since`, `sha`, `judgement` (without a pid: `live`, `dead` or `unknown`, never `own`) |
| `budgets` | per budgeted counter: `counter`, `spent`, `cap`, `left` |
| `pr` | null with no pull request; else `number`, `available`, and with the forge `state`, `headSha` and `headAtShas`. With `--offline` or a forge failure: `available: false`, `error: "forge-unavailable"` |
| `prComments` | always null for now |

## Features

`rig features` lists what this rig can do. Test for a name instead of
comparing version strings.

| Feature | The rig has |
|---|---|
| `error-codes` | `--json` failures with a stable `code`, see [docs/json-errors.md](docs/json-errors.md) |
| `evals` | the workflow `evals` key and gate, `rig eval add` and `rig eval list` |
| `head-awareness` | `--sha` on findings and notes, and stale marks against the branch head |
| `claims` | `rig task claim`, `release`, `take-over`, the `claim` gate and `--claim` fencing |
| `budgets` | the workflow `budgets` key, the implicit cap check and `rig task spend` |
| `finding-resolution` | `rig finding set --sha` and `--reason`, which record the commit claimed to fix a finding and why it was closed; no gate reads them |
| `situation` | `rig task situation` |
| `usage` | `rig task usage`, which records the tokens a task has used by session, agent and model, shown by `rig task show` as a table with `-` for a count not reported, see [Token usage](#token-usage) |
| `eval-stats` | `rig eval stats`, what each eval stage rejects and which others had passed, see [docs/workflows.md](docs/workflows.md#what-each-stage-catches) |
| `wait-commit` | `rig pr wait --commit`, which waits for a commit's CI run to appear and then for it to finish (GitHub needs `--workflow`, GitLab takes none; `--event` and `--branch` narrow it) |
| `eval-requirements` | a stage's `specField` and `criteriaField`, which require a record's spec revision and exact criteria to match the task's fields, with `reason` and `details` on a failing stage |

## Token usage

`rig task usage <task> --source <name> --model <id> --session <id> --input <n>
--output <n>` records the total tokens used so far, and `rig task show` sums
them by model. A `-` in the table is a count no record reported. `--input`
excludes cached tokens (subtract them first for Codex), and each request's
tokens belong in exactly one record. `--once` is recorded only by a run that
wrote.

Before you record any: upgrade rig-hq and run `rig-hq admin reproject`, then
every rig that shares the task logs, CI included. An older rig refuses gated
moves on a task with usage, and a workflow file that names `kind:usage`. See
[docs/design.md](docs/design.md#token-usage).

## What `rig push` will push

A branch is pushed only if all of these hold:

- it is `<prefix>/<name>`, and the prefix is in `pushPrefixes` (by default
  `task` and `record`);
- it uses only letters, digits and `. _ / -`;
- it is not the repository's default branch;
- it exists locally.

It is pushed to the branch of the same name on `origin`. There is no option
for another remote, a force push or tags.

## Configuration

`rig config` holds the newer settings (the forge, the tracker, the workflow);
see [docs/phase-2.5.md](docs/phase-2.5.md). `.claude/rig.json` in the
repository is optional and still read. Every key has a default.

| Key | Meaning | Default |
|---|---|---|
| `forge` | `github` or `gitlab` | detected from the origin host |
| `host` | the forge's host, for a self-hosted instance | the origin host |
| `pushPrefixes` | branch prefixes `rig push` may push | `["task", "record"]` |

`pushPrefixes` widens what `rig push` can do without a prompt, so treat the
file as yours: do not let an agent edit it unasked.

The keys of `rig config` (see `rig config list`) are:

| Key | Meaning | Default |
|---|---|---|
| `forge.kind`, `forge.host` | The forge, and its host for a self-hosted instance | detected from the origin host |
| `push.prefixes` | Branch prefixes `rig push` may push. Never from `.rig/config.json` | `["task", "record"]` |
| `workflow` | A workflow preset name or an absolute path. Global file only | `basic` |
| `tracker.kind` | `local`, `jira`, `github`, `gitlab` or `exec`; read from local or repo scope only, a global value is inert | `local` (no tracker) |
| `tracker.url` | The tracker's `https://` address. A tracked `.rig/config.json` cannot supply it | none |
| `tracker.project` | A Jira project key, `owner/name`, or `group/.../name` | the origin remote's path (GitHub, GitLab) |
| `tracker.command` | For `exec`: the program and its arguments. Global file only | none |
| `tracker.jira.api` | `auto`, `v2` or `v3` | `auto` |
| `tracker.jira.epicField` | The Jira Server or Data Center "Epic Link" field id | found by name |
| `tracker.jira.acceptanceField` | The Jira field id that holds acceptance criteria | none |
| `clean.buildDirs` | Patterns for build folders in the main checkout that `rig clean` may remove once no worktree owns them (`{n}`, `{slug}`, `*`). Global file only | none |
| `clean.disposable` | Ignored paths inside a worktree that may be discarded with it; a trailing `/` covers a folder (`["target/", "node_modules/"]`). Global file only | none |
| `update.auto` | `off`, `notify` or `install`: what rig does after a command when a newer release exists. Global file only | `off` |
| `worktrees.root` | Where `rig task start` puts worktrees: `<root>/<repo name>/<slug>` | `.worktrees` |

`worktrees.root` is relative to the repository's main checkout, or absolute.
A value that comes from the repository's own `.rig/config.json` (or the
default) must be a relative path without a `..` element, and after symlinks
are resolved the worktree must still be under the checkout; otherwise `rig task
start` stops with an error. Only the global file may point outside the
checkout, with an absolute path. `tracker.url` has a trust rule of its own:
see [docs/workflows.md](docs/workflows.md#linking-tasks-to-a-tracker).

### `~/.rig/repos`

After rig writes to a repository's task store, it leaves a small file in
`~/.rig/repos` that holds the path of the repository's git directory, so the
folder lists the repositories on this machine that use rig. The files stay on
the machine. Deleting the folder is safe: the next write to a repository makes
its file again.

### Behind a proxy

rig has no proxy setting of its own. It reads the standard environment
variables `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`, and passes them on to the
programs it runs (`git`, `gh`, `glab`, a tracker command and
[hooks](docs/hooks.md#the-environment)). For a network where GitHub is reached
through a proxy but Jira and GitLab are internal:

```sh
export HTTPS_PROXY=http://proxy.corp.example:8080
export HTTP_PROXY="$HTTPS_PROXY"
export NO_PROXY=localhost,127.0.0.1,jira.corp.example,gitlab.corp.example
export https_proxy="$HTTPS_PROXY" http_proxy="$HTTP_PROXY" no_proxy="$NO_PROXY"
```

`rig update`, `gh` and `git` over HTTPS to GitHub then use the proxy; rig's
Jira calls, `glab` and `git` to the internal GitLab connect directly.

- Set both cases: `git` reads only the lowercase `http_proxy` for plain HTTP.
- List host names in `NO_PROXY`. An address range such as `10.0.0.0/8` does not
  match a host name that resolves into it.
- `corp.example` covers that domain and its subdomains. Do not write
  `*.corp.example`; `git` does not understand it.
- rig's own calls ignore `ALL_PROXY`, and hooks do not receive it.
- `git` over SSH ignores these variables. Set `ProxyCommand` in
  `~/.ssh/config` if it needs a proxy.

## Pushing tasks to a tracker

`rig tracker push` makes issues from tasks. It sends each task's title, body,
type, parent and one `rig/...` marker label. With a Jira tracker that has
`tracker.jira.acceptanceField` set, it also sends the acceptance criteria. It
sends nothing else; the marker lets a re-run find an issue an earlier run made
instead of creating a second one.

```bash
rig tracker push 07 --tree --dry-run   # show what would be created
rig tracker push 07 --tree             # create task 07's issue and its subtasks' issues
```

The issue types come from `tracker.push.levels` in the workflow file (see
[docs/workflows.md](docs/workflows.md#the-tracker-key)). After a push the
tracker owns the title and body: `rig task set` and `rig task edit` refuse to
change them, and `rig tracker refresh` copies the tracker's values back.
Details, and what happens when a push stops part way, are in
[docs/phase-3.5.md](docs/phase-3.5.md).

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) covers building and testing rig, and how
releases are made.

## License

Copyright 2026 Andrew Bannister. Licensed under the Apache License,
Version 2.0; see [LICENSE](LICENSE).
