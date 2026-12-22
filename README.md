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

## Commands

```text
rig push <task|branch> [--worktree <path>]
rig clean [--apply] [--online] [--fetch] [--dropped] [--min-age <dur>] [--keep <branch>]... [--include-ignored] [--no-open-files-check] [--no-sizes] [--json] [--repo <dir>] [--branch <exact> [--sha <sha>]]
rig pr view [<pr|branch> | --task <id>] [--json] [--repo <dir>]
rig pr list [--mine] [--head <branch>] [--state open|closed|merged] [--limit <n>] [--json] [--repo <dir>]
rig pr checks [<pr|branch> | --task <id>] [--json] [--repo <dir>]
rig pr open --head <branch> --title <text> [--base <branch>] [--body <text>] [--draft] [--repo <dir>]
rig pr wait <pr-number | --run <run-id>> [--repo <dir>]
rig status [--json]
rig task new --slug <s> --title <text> [--body <text> | --body-file <path>] [--field <name>=<value>]... [--actor <name>] [--json] [--repo <dir>]
rig task new --from [<kind>:]<key> [--state <s>] [--slug <s>] [--field <name>=<value>]... [--actor <name>] [--json] [--repo <dir>]
rig task show <task> [--findings] [--notes] [--history] [--children] [--format <text|json|markdown> | --json | --markdown] [--repo <dir>]
rig task edit <task> [--actor <name>] [--json] [--repo <dir>]
rig task list [--state <s>]... [--all] [--parent <task> | --roots | --tree] [--format <text|json|markdown> | --json | --markdown] [--repo <dir>]
rig task parent <task> <parent|none> [--actor <name>] [--json] [--repo <dir>]
rig task link <task> [<kind>:]<key> [--actor <name>] [--json] [--repo <dir>]
rig task unlink <task> [--actor <name>] [--json] [--repo <dir>]
rig task move <task> <state> [--sha <sha>] [--pr <n>] [--reason <text>] [--claim <id> [--release-on-refusal]] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task claim <task> [--pid <n>] [--session <id>] [--expect <claim id>] [--actor <name>] [--json] [--repo <dir>]
rig task claim release <task> --claim <id> [--reason <text>] [--actor <name>] [--json] [--repo <dir>]
rig task claim take-over <task> --expect <claim id> [--pid <n>] [--session <id>] [--reason <text>] [--actor <name>] [--json] [--repo <dir>]
rig task set <task> --field <name>=<value>... [--actor <name>] [--json] [--repo <dir>]
rig task count <task> <counter> [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task spend <task> <counter> --reason <text> [--claim <id>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task situation <task> [--pid <n>] [--session <id>] [--offline] [--json] [--repo <dir>]
rig task graph [--format <text|mermaid|dot>] [--all] [--repo <dir>]
rig task start <task> [--task-file <path>] [--json] [--repo <dir>]
rig task finish <task> --sha <sha> [--json] [--repo <dir>]
rig task is <task> <state> [--repo <dir>]
rig task landed <task> [--sha <sha>] [--online] [--json] [--repo <dir>]
rig task log <task> [--json] [--repo <dir>]
rig task drop <task> --reason <text> [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig finding add <task> --severity <sev> --summary <text> [--path <p[:line]>] [--key <k>] [--field <name>=<value>]... [--sha <sha>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig finding list <task> [--status <s>]... [--blocking] [--json] [--repo <dir>]
rig finding set <task> <finding> --status <s> [--actor <name>] [--json] [--repo <dir>]
rig eval add <task> --stage <s> --verdict <v> --sha <sha> [--claim <id>] [--evidence <ref>]... [--base <sha>] [--mode full|incremental] [--range <a>..<b>] [--spec <rev>] [--run <id>] [--criterion <id>=<verdict>]... [--flake <test>[=<disposition>]]... [--skip <reason>=<n>]... [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig eval list <task> [--stage <s>] [--json] [--repo <dir>]
rig note add [<task>] --kind <k> --text <text> [--sha <sha>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig note list [<task>] [--kind <k>] [--limit <n>] [--json] [--repo <dir>]
rig workflow show [--tree | --graph | --json] [--repo <dir>]
rig workflow validate [<file>] [--json] [--repo <dir>]
rig workflow explain [<file>] [--json] [--repo <dir>]
rig workflow try [<file>] [--json] [--repo <dir>]
rig workflow diff <file> [--json] [--repo <dir>]
rig next [--who agent|human] [--limit <n>] [--json] [--repo <dir>]
rig context <task> [--budget <tokens>] [--format <text|json|markdown> | --json | --markdown] [--repo <dir>]
rig config get <key> [--global|--repo|--local] [--json]
rig config set <key> <value> --global|--repo|--local
rig config unset <key> --global|--repo|--local
rig config list [--global|--repo|--local] [--show-origin] [--json]
rig tracker pull <key> | --query <q> | --label <l> [--children[=<depth>]] [--limit <n>] [--state <s>] [--actor <name>] [--json] [--repo <dir>]
rig tracker push <task> [--tree] [--dry-run] [--actor <name>] [--json] [--repo <dir>]
rig tracker refresh [<task> | --all] [--dry-run] [--actor <name>] [--json] [--repo <dir>]
rig tracker report <task> [--status] [--comment pr|state|summary] [--include findings|notes]... [--dry-run] [--actor <name>] [--once <k>] [--if-linked] [--json] [--repo <dir>]
rig tracker show <key> [--json] [--repo <dir>]
rig tracker status [--json] [--repo <dir>]
rig login                                  (the forge, then Jira when tracker.kind is jira)
rig login <service> [--url <site>] [--user <email>] [--token] [--repo] [--store keychain|file]   (github, gitlab or jira; the flags are for jira; --token stores a personal access token, with no user; --pat is the 0.4.0 name and still works)
rig login status [--json]
rig logout <service> [--url <site>] [--repo]   (jira; github and gitlab print the gh/glab command)
rig version
rig features [--json]
rig events [--cursor <name> | --cursor-file <file> | --since <file>] [--from-start] [--follow] [--json] [--repo <dir>]
rig hooks start [--json] [--] <cmd> [args...]
rig hooks deliver [--follow | --json] [--repo <dir>]
rig hooks status [--json] [--repo <dir>]
rig hooks retry <hook> [--repo <dir>]
rig hooks skip <hook> <event> [--repo <dir>]
rig hooks init <hook> [--json] [--repo <dir>]
rig init --template <name> [--out <file>] [--force] [--json]
rig update [--check] [--to <version>] [--json]
rig help [<command> | --all]
```

`rig help`, `rig -h` and `rig --help` print one line per command, under topic
headings. `rig help <command>` and `rig <command> --help` print that command's
forms, for example `rig help task`. `rig help --all` prints every form with its
flags; its text is the stable full list for scripts. Bare `rig`, and a command
group such as `rig task` with no subcommand, print the same help to stderr and
exit 2.

`--actor <name>` (alias `--role <name>`) is accepted by the commands above that
write the store, and by no other. It sets the actor recorded on each event the
command writes: a label for the audit trail, not authentication. The actor is
the flag, else `$RIG_ACTOR`, else git's `user.name`, else `unknown`. The value
is trimmed; an empty one, one with a control character, or `--actor` and
`--role` given with different values is exit 2, with nothing written.

| Command | What it does | Exit codes |
|---|---|---|
| `rig push <task\|branch>` | Pushes one branch to `origin`. A task resolves to its branch: a task in the store (by slug, short id or id) to `task/<slug>` when a task file `<slug>.md` exists, else to the branch recorded on the task, a task file named exactly `<task>.md` to `task/<task>`, and last the old prefix lookup, so `07` still resolves to `task/07-<slug>`. A literal branch name is pushed as it is. | 0 pushed; 1 the push failed; 2 refused, git never ran |
| `rig pr view`, `checks`, `list` | Prints pull requests and their CI state in one neutral form. | 0; 2 on any error |
| `rig pr open` | Opens a pull request for a branch that is already pushed. It never pushes. | 0; 2 on any error |
| `rig pr wait` | Blocks until a pull request's checks, or one CI run, finish. | 0 green; 1 red; 2 error or timeout |
| `rig status` | Prints the handoff note, task files, worktrees and open pull requests, then a view of the store: open tasks with their effective states, and open findings. The store view reads only local data and makes no network call. | 0; 2 on a usage error |
| `rig task`, `rig finding`, `rig note` | Create and read tasks, findings and notes, and move a task between states. `rig task is` answers "is it in this state?" with its exit code. | 0; 1 refused by a workflow gate, nothing written; 2 on any error |
| `rig task claim <task>`, `claim release`, `claim take-over` | A claim says one session owns a task's worker. See [Claims](#claims) below. `claim` records the holder (`--pid` else `RIG_CLAIM_PID`, `--session` else `RIG_CLAIM_SESSION`); `release --claim <id>` clears it; `take-over --expect <id>` replaces a holder that is not provably dead. `task move --claim <id>` carries the claim into a move, and `--release-on-refusal` releases it when the move is refused. | 0; 1 refused (`claim-held`, `claim-superseded`, `holder-invalid`), nothing written; 2 on any error |
| `rig task spend <task> <counter> --reason <text>` | Spends one unit of a counter's budget (the workflow's `budgets` key) with a reason that stays in the log. A counter with no budget is counted like `rig task count`. `--json` prints `{"task","counter","spent","cap","left"}` (`cap` and `left` null with no budget). `rig task count` on a budgeted counter at its cap is refused the same way. | 0; 1 `cap-reached`, `claim-held` or `claim-superseded`, nothing written; 2 on any error, including no `--reason` |
| `rig task situation <task>` | Prints, in one read and as one JSON document with or without `--json`, what a session judges a task from: state, head, evals, blocking findings, claim, budgets and pull request. It reports facts, never a next step, and writes nothing. `--offline` does not ask the forge. See [Situation](#situation) below. | 0; 2 on any error, including an unknown or ambiguous task |
| `rig eval add <task>`, `rig eval list <task>` | `add` records an evaluator's verdict for a workflow stage (the `evals` key), bound to a full commit id with `--sha`, so a gate can tell a result at the head from a stale one. `list` shows every record with `superseded` and `stale` (`older`, `missing` or `no-head`). A fenced stage needs `--claim` when the task is claimed. See [docs/workflows.md](docs/workflows.md#evals). | 0; 1 refused (`eval-refused`, `sha-unknown`, `claim-held`, `claim-superseded`), nothing written; 2 on any error, including a `--sha` that is not 40 or 64 hex characters |
| `rig features` | Lists what this rig can do, one name per line, sorted; `--json` prints `{"features": [...]}`. A caller asks for a feature by name instead of comparing versions. See [Features](#features) below. | 0; 2 on any error |
| `rig finding add --sha`, `rig note add --sha` | Records the commit the finding or note was made at. A `sha` that is not a full commit id here is refused (`sha-unknown`, exit 1; malformed is a usage error, exit 2). `finding list` and `note list` then show `stale: <reason>` (`--json`: `stale`, `staleReason`) when that commit is not the task's branch head. Staleness changes no status: a stale open finding still blocks. | as `rig finding`, `rig note`, and 1 for `sha-unknown` |
| `rig task show --children`, `rig task list --parent`, `--roots`, `--tree` | Show a task with its children; list the children of one task, the tasks with no parent, or all tasks as a forest. | as `rig task` |
| `rig task drop <task> --reason <text>` | Ends a task that will not be merged, by moving it to the workflow's drop state (`"drop": true`, in `basic` it is `dropped`). It is `rig task move <task> <drop-state> --reason <text>`, with the same gates, hooks and output. With no drop state it is refused. | as `rig task move`: 0; 1 refused, nothing written; 2 on any error, and no `--reason` |
| `rig task graph` | Prints the tasks' `depends` links as a graph: indented trees as `text` (the default), or `--format mermaid` or `dot`. It covers tasks not in a final state and what they depend on; `--all` covers every task. A dependency that matches no task, and a cycle, are listed, and the graph is still printed. | 0; 1 a missing dependency or a cycle; 2 on any error |
| `rig task parent <task> <parent\|none>` | Sets or clears a task's parent. A missing parent or a cycle is refused. | 0; 1 refused, nothing written; 2 on any error |
| `rig task new --from [<kind>:]<key>` | Creates a task linked to a tracker issue and copies the issue's fields into it. If the issue is already linked, prints that task, with a note on stderr. `--state` must be one of the workflow's intake states. | 0; 1 refused (`--state`); 2 on any error |
| `rig task link <task> [<kind>:]<key>`, `rig task unlink <task>` | Links an existing task to an issue and refreshes it, or removes the link and keeps the fields. A linked task's owned fields cannot be changed by `rig task set` or `rig task edit`. | 0; 1 refused (issue already linked; task not linked); 2 on any error |
| `rig task start <task>`, `rig task finish <task> --sha <sha>` | `start` makes a git worktree and branch for a task and ties the worktree to a task file. A store task starts on `task/<slug>` when it has a `<slug>.md` task file, and otherwise on the branch it records (for example `task/<short>-<slug>`); a name the store does not know starts on `task/<name>`. With no task file and no `owns` field it is refused.  `finish` merges exactly the verified commit, given as its full id, into the default branch and removes the worktree. | 0; 1 refused, nothing changed (a merge conflict is aborted); 2 on any error |
| `rig tracker pull` | Creates linked tasks from one issue, a search or a label, and with `--children` the issue's sub-issues. | 0; 1 `--state` refused; 2 on any error, or if any issue failed |
| `rig tracker push` | Creates an issue on the tracker for a task that has none, and with `--tree` for its unlinked descendants, then links each. The type comes from the workflow's `tracker.push`. `--dry-run` prints what would be sent. | 0; 1 refused before anything is created; 2 on any other error, including a create that failed part way |
| `rig tracker refresh` | Re-reads linked issues and overwrites the owned fields of their tasks with the tracker's values. `--dry-run` writes nothing. | 0; 2 on any error, or if any task failed |
| `rig tracker report` | Sends a linked task's progress to its issue: a status from the workflow's `tracker.report.status`, then a comment (`pr`, `state` or `summary`; findings and notes only with `--include`). With neither `--status` nor `--comment` it sends the status and a `state` comment. Each send is recorded in a `tracker-report` event (the status as `from`, `to` and the requested `asked`). A repeat that changes nothing is skipped; `--dry-run` prints what would be sent. With `--if-linked`, a task with no tracker link, or a repository with no tracker, sends nothing and exits 0 (`--json` prints `{"skipReason": "not linked"}` or `"no tracker"`). | 0; 1 no status mapped for the state, no such transition, or no pull request for `--comment pr`, with nothing sent; 2 on any other error |
| `rig tracker show`, `rig tracker status` | Prints one issue; or prints the tracker kind and the scope it came from, whether its configuration is trusted, what it supports and whether the login works, and, for Jira, whether the configured project exists. Neither writes. | 0; 2 on any error |
| `rig workflow` | Shows the workflow in effect, or checks a workflow file. `explain` says in plain words what it does; `try` walks every move and reports any that cannot be taken, any state no move reaches or any state with no way out, assuming gates that need the outside world; `diff <file>` lists the tasks a new file would strand. | 0; `validate` 1 invalid; `try` 1 a move cannot be taken, a state is unreached or a dead end; `diff` 1 some task stranded; 2 on any error |
| `rig init --template <name>` | Writes a starter workflow file, `.rig/workflow.json` or `--out`, from `minimal`, `pr-gated` or `kit-loop`, and checks it. It changes no config and prints how to point rig at the file. See [docs/workflows.md](docs/workflows.md). | 0; 1 the file exists and no `--force`; 2 no or unknown template, or an error |
| `rig next`, `rig context` | List what each open task needs, and print a size-limited brief for one task. They never call the forge. | 0; 2 on any error |
| `rig config` | Reads and writes settings in `~/.rig/config.json` (`--global`, `--repo`) or `<repo>/.rig/config.json` (`--local`). `rig config set` needs a scope. | 0; `get` 1 not set; 2 on any error |
| `rig events` | Prints events across all tasks, and notes that belong to no task: plain `rig events` prints the last 20, and `--cursor <name>` keeps a named cursor, from which it prints what is new. `--follow` keeps printing new ones. See [docs/hooks.md](docs/hooks.md). | 0; 2 on any error |
| `rig hooks start` | Starts a program detached, without the `RIG_HOOK_*` variables, so long work outlives the hook that starts it. Prints its process id. | 0; 2 on any error |
| `rig hooks deliver` | Delivers queued hooks' events at least once, one worker per hook. One-shot, it exits 1 when it parked or skipped an event; `--json` lists them. `--follow` runs until interrupted. See [docs/hooks.md](docs/hooks.md). | 0 none parked or skipped; 1 some parked or skipped; 2 on any error |
| `rig hooks status`, `retry`, `skip` | `status` shows each hook's runner, parked events and pending events; `retry` releases a hook's parked events; `skip` drops one for good. | 0; 1 `retry` or `skip` refused (unknown or inline hook; for `skip`, no such parked event or a live runner holds the hook); 2 on any error |
| `rig hooks init <hook>` | Saves a `from: now` hook's place at the current tips, so events written after it are delivered. | 0; 1 the hook has a place, is `from: start`, or is unknown or inline; 2 on any error |
| `rig login`, `rig logout` | `login` hands over to `gh` or `glab` for GitHub and GitLab, and stores a Jira token in the keychain. `rig login status` shows where you are logged in, never a token. | 0; 1 a login failed; 2 on any error |

`--format markdown` (or `--markdown`) prints `rig task show`, `rig task list`
and `rig context` as Markdown, for people and for agents that read prose;
`--format json` is the same as `--json`, and `--format text` is the default.
Naming two different formats, or an unknown one, is exit 2.

An unknown flag always exits 2. `--json` output and the exit codes are a
stable contract, described in [docs/design.md](docs/design.md). The store and
the task commands are described in [docs/phase-2.md](docs/phase-2.md), config
and login in [docs/phase-2.5.md](docs/phase-2.5.md), and the workflow file
format, with a worked example, in [docs/workflows.md](docs/workflows.md).

Tasks live in `refs/rig/` and `.git/rig/` of the clone, so they stay on your
machine: rig does not push or fetch them, and a repository looks the same to
anyone who does not use rig. With no setup, rig uses a small built-in
`basic` workflow (`open`, `active`, `done`).

The command map groups every command by its first word.

```mermaid
%% alt: Every rig command grouped under its first word, with each subcommand as a node under its noun.
flowchart LR
  rig([rig])
  rig --> push["rig push"]
  rig --> status["rig status"]
  rig --> next["rig next"]
  rig --> context["rig context"]
  rig --> version["rig version"]
  rig --> update["rig update"]
  rig --> help["rig help"]
  rig --> init["rig init"]
  rig --> pr
  rig --> task
  rig --> finding
  rig --> note
  rig --> workflow
  rig --> config
  rig --> tracker
  rig --> login
  rig --> logout["rig logout"]
  rig --> events["rig events"]
  rig --> hooks
  subgraph pr [pr]
    pr_view["view"]
    pr_list["list"]
    pr_checks["checks"]
    pr_open["open"]
    pr_wait["wait"]
  end
  subgraph task [task]
    task_new["new"]
    task_show["show"]
    task_edit["edit"]
    task_list["list"]
    task_parent["parent"]
    task_link["link"]
    task_unlink["unlink"]
    task_move["move"]
    task_set["set"]
    task_count["count"]
    task_start["start"]
    task_finish["finish"]
    task_is["is"]
    task_log["log"]
    task_drop["drop"]
  end
  subgraph finding [finding]
    finding_add["add"]
    finding_list["list"]
    finding_set["set"]
  end
  subgraph note [note]
    note_add["add"]
    note_list["list"]
  end
  subgraph workflow [workflow]
    workflow_show["show"]
    workflow_validate["validate"]
    workflow_explain["explain"]
    workflow_try["try"]
    workflow_diff["diff"]
  end
  subgraph config [config]
    config_get["get"]
    config_set["set"]
    config_unset["unset"]
    config_list["list"]
  end
  subgraph hooks [hooks]
    hooks_start["start"]
    hooks_deliver["deliver"]
    hooks_status["status"]
    hooks_retry["retry"]
    hooks_skip["skip"]
    hooks_init["init"]
  end
  subgraph tracker [tracker]
    tracker_pull["pull"]
    tracker_push["push"]
    tracker_refresh["refresh"]
    tracker_report["report"]
    tracker_show["show"]
    tracker_status["status"]
  end
  subgraph login [login]
    login_service["login service"]
    login_status["status"]
  end
```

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
| `head` | `branch` and `sha` (`""` with no branch) |
| `shas` | per state with a recorded sha: `sha`, `atHead`, `staleReason` |
| `evals` | per stage of the workflow's `evals`: `stage`, `status` (`pass`, `fail`, `stale`, `missing`), the deciding `record`, `superseded` |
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
| `situation` | `rig task situation` |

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

## Development

```bash
go vet ./...
```

```bash
go test ./...
```

The tests use throwaway git repositories and stub `gh` and `glab` programs, so
they need no network and no login. The code is in three layers: commands in
`cmd/rig`, the forge interface in `internal/forge`, and one adapter per forge
below it. [docs/design.md](docs/design.md) has the full design and the phases
planned next.

## Releasing

1. Set `version` in `cmd/rig/version.go`. Which part of the version a change
   raises is set out in [docs/release.md](docs/release.md#compatibility).
2. Tag the commit `v<version>` and push the tag.
3. The release workflow builds the binaries and drafts a GitHub release.
4. When the tag is pushed, `release.yml` checks that the tag matches
   `rig version` and runs `go test`. It then builds the binaries, writes the
   checksums and signs them, and drafts a GitHub release. A failing step stops
   the flow and no draft is made.
5. Publish the draft by hand with `gh release edit <tag> --draft=false`.
6. Publishing triggers `site-dispatch.yml`, which sends `rig-release` to
   rig-site, and rig-site rebuilds. Without the `RIG_SITE_DISPATCH_TOKEN`
   secret the dispatch is skipped with a notice and rig-site does not rebuild.

```mermaid
%% alt: A tag push runs release.yml, which stops on any failing step or drafts a release, and publishing the draft sends rig-release to rig-site, which rebuilds unless the secret is absent.
flowchart TD
  tag["Tag v-version pushed"] --> rel["release.yml starts"]
  rel --> match{"Tag matches rig version?"}
  match -- no --> stop["Flow stops, no draft"]
  match -- yes --> test{"go test passes?"}
  test -- no --> stop
  test -- yes --> build["Build binaries"]
  build --> sums["Write checksums and sign them"]
  sums -- fails --> stop
  sums --> draft["Draft GitHub release"]
  draft --> pub["Manual publish: gh release edit --draft=false"]
  pub --> sd["site-dispatch.yml starts"]
  sd --> sec{"RIG_SITE_DISPATCH_TOKEN set?"}
  sec -- no --> skip["Skip with a notice"]
  sec -- yes --> send["Send rig-release to rig-site"]
  send --> site["rig-site rebuilds"]
```

## License

Copyright 2026 Andrew Bannister. Licensed under the Apache License,
Version 2.0; see [LICENSE](LICENSE).
