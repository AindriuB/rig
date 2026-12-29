# Commands

Every rig command with its flags, in the same groups as `rig help`.

`rig help`, `rig -h` and `rig --help` print one line per command, under topic
headings. `rig help <command>` and `rig <command> --help` print that command's
forms, for example `rig help task`. `rig help --all` prints every form with its
flags; its text is the stable full list for scripts. Bare `rig`, and a command
group such as `rig task` with no subcommand, print the same help to stderr and
exit 2.

`--actor <name>` (alias `--role <name>`) is accepted by the commands that
write the store, and by no other. It sets the actor recorded on each event the
command writes: a label for the audit trail, not authentication. The actor is
the flag, else `$RIG_ACTOR`, else git's `user.name`, else `unknown`. The value
is trimmed; an empty one, one with a control character, or `--actor` and
`--role` given with different values is exit 2, with nothing written.

`--format markdown` (or `--markdown`) prints `rig task show`, `rig task list`
and `rig context` as Markdown, for people and for agents that read prose;
`--format json` is the same as `--json`, and `--format text` is the default.
Naming two different formats, or an unknown one, is exit 2.

An unknown flag always exits 2. `--json` output and the exit codes are a
stable contract, described in [design.md](design.md).

A damaged task log, one with a corrupt git object included, does not stop other
commands: it is left out, and a command that reads it prints `rig: <ref> cannot
be read; it is left out` on stderr. More than 16 corrupt objects in one read, or
any other failure to read them, is still an error.

## Tasks

```text
rig task new                              Create a task from a slug and a title
    --slug <s> --title <text> [--body <text> | --body-file <path>] [--field <name>=<value>]...
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task new                              Create a task from a tracker issue
    --from [<kind>:]<key> [--state <s>] [--slug <s>] [--field <name>=<value>]...
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task show <task>                      Show a task, with its findings, notes or history
    [--findings] [--notes] [--history] [--children]
    [--format <text|json|markdown> | --json | --markdown] [--repo <dir>]
rig task edit <task>                      Edit a task in your editor
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task list                             List tasks, as a flat list or a tree
    [--state <s>]... [--all] [--parent <task> | --roots | --tree]
    [--format <text|json|markdown> | --json | --markdown] [--repo <dir>]
rig task graph                            Show task dependencies, flagging missing ones and cycles
    [--format <text|mermaid|dot>] [--all] [--repo <dir>]
rig task parent <task> <parent|none>      Set a task's parent, or clear it with none
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task link <task> [<kind>:]<key>       Link a task to a tracker issue
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task unlink <task>                    Remove a task's tracker link
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task move <task> <state>              Move a task to another workflow state
    [--sha <sha>] [--pr <n>] [--reason <text>] [--claim <id> [--release-on-refusal]]
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task claim <task>                     Claim a task for a session
    [--pid <n>] [--session <id>] [--expect <claim id>]
    [--actor <name>] [--json] [--repo <dir>]
rig task claim release <task>             Release a claim you hold
    --claim <id> [--reason <text>] [--actor <name>] [--json] [--repo <dir>]
rig task claim take-over <task>           Take a task over from a holder that is not provably dead
    --expect <claim id> [--pid <n>] [--session <id>] [--reason <text>]
    [--actor <name>] [--json] [--repo <dir>]
rig task set <task>                       Set fields on a task
    --field <name>=<value>... [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task count <task> <counter>           Increment a task counter
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task spend <task> <counter>           Spend one unit of a counter's budget, with a reason
    --reason <text> [--claim <id>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task usage <task>                     Record a task's token usage so far, by session and model
    --source <name> --model <id> --session <id> [--agent <id>] [--agent-type <name>]
    --input <n> --output <n> [--cache-read <n>] [--cache-write <n>] [--cache-write-5m <n>]
    [--cache-write-1h <n>] [--reasoning <n>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig task situation <task>                 Report a task's facts in one read
    [--pid <n>] [--session <id>] [--offline] [--json] [--repo <dir>]
rig task start <task>                     Create the task's branch and worktree
    [--task-file <path>] [--json] [--repo <dir>]
rig task finish <task>                    Merge a task's verified commit, remove worktree
    --sha <sha> [--json] [--repo <dir>]
rig task landed <task>                    Exit 0 when a task's commit is on the default branch
    [--sha <sha>] [--online] [--json] [--repo <dir>]
rig task is <task> <state>                Exit 0 when the task is in the given state
    [--repo <dir>]
rig task log <task>                       Show a task's history
    [--json] [--repo <dir>]
rig task drop <task>                      End a task that will not be merged
    --reason <text> [--actor <name>] [--once <k>] [--json] [--repo <dir>]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig task` | Creates and reads tasks, and moves a task between states. `rig task is` answers "is it in this state?" with its exit code. | 0; 1 refused by a workflow gate, nothing written; 2 on any error |
| `rig task new --slug <s> --title <text>` | Creates a task. A slug is 1 to 40 characters of a-z, 0-9 and `-`, not starting with `-`. One that already names a task, closed ones included, as its slug, short id, full id or issue key, is refused. | 0; 2 on any error |
| `rig task new --from [<kind>:]<key>` | Creates a task linked to a tracker issue and copies the issue's fields into it. If the issue is already linked, prints that task, with a note on stderr. `--state` must be one of the workflow's intake states. A `--slug` must have the form above and, for an issue not linked yet, must not be taken; a slug rig makes from the issue, here or in `tracker pull`, gets `-2`, `-3`, … when it is taken. | 0; 1 refused (`--state`); 2 on any error |
| `rig task show --children`, `rig task list --parent`, `--roots`, `--tree` | Show a task with its children; list the children of one task, the tasks with no parent, or all tasks as a forest. | as `rig task` |
| `rig task graph` | Prints the tasks' `depends` links as a graph: indented trees as `text` (the default), or `--format mermaid` or `dot`. It covers tasks not in a final state and what they depend on; `--all` covers every task. A dependency that matches no task, and a cycle, are listed, and the graph is still printed. | 0; 1 a missing dependency or a cycle; 2 on any error |
| `rig task parent <task> <parent\|none>` | Sets or clears a task's parent. A missing parent or a cycle is refused. | 0; 1 refused, nothing written; 2 on any error |
| `rig task link <task> [<kind>:]<key>`, `rig task unlink <task>` | Links an existing task to an issue and refreshes it, or removes the link and keeps the fields. A linked task's owned fields cannot be changed by `rig task set` or `rig task edit`. `link` names each field the issue's value replaced on stderr, and `--json` adds `replaced`, a list of `{field, lost}` with the old values. | 0; 1 refused (issue already linked; task not linked); 2 on any error |
| `rig task claim <task>`, `claim release`, `claim take-over` | A claim says one session owns a task's worker. See [Claims](../README.md#claims). `claim` records the holder (`--pid` else `RIG_CLAIM_PID`, `--session` else `RIG_CLAIM_SESSION`); `release --claim <id>` clears it; `take-over --expect <id>` replaces a holder that is not provably dead. `task move --claim <id>` carries the claim into a move, and `--release-on-refusal` releases it when the move is refused. | 0; 1 refused (`claim-held`, `claim-superseded`, `holder-invalid`), nothing written; 2 on any error |
| `rig task spend <task> <counter> --reason <text>` | Spends one unit of a counter's budget (the workflow's `budgets` key) with a reason that stays in the log. A counter with no budget is counted like `rig task count`. `--json` prints `{"task","counter","spent","cap","left"}` (`cap` and `left` null with no budget). `rig task count` on a budgeted counter at its cap is refused the same way. | 0; 1 `cap-reached`, `claim-held` or `claim-superseded`, nothing written; 2 on any error, including no `--reason` |
| `rig task usage <task> --source <name> --model <id> --session <id> --input <n> --output <n>` | Records the tokens spent on a task, as the total so far for one source, session, agent (`--agent`, `--agent-type` for a subagent) and model. A later call replaces that record whole, even with lower numbers; the same values write nothing and succeed. A count left out means "not reported", not 0. `--input` excludes cached tokens: a harness that counts them inside, such as Codex, must have them subtracted first. A writer of totals must send each request's tokens in exactly one record. `--reasoning` is part of `--output`. It works in any state and needs no claim; no gate or budget reads it. `--once` records its key only when the run wrote an event, so a run that found the same values can later write under that key. `--json` prints `{"task","recorded","usage"}`. `rig task show` then has a `Usage` table with a row for each model and a total, where `-` marks a count no record reported. Before you record: see the [upgrade order](design.md#token-usage). | 0 recorded or already recorded; 2 on any error, never 1 |
| `rig task situation <task>` | Prints, in one read and as one JSON document with or without `--json`, what a session judges a task from: state, head, evals, blocking findings, claim, budgets and pull request. `head.worktree` is the path of the worktree that has the task's branch checked out, or `""`; a worktree in the middle of a rebase or a bisect gives `""`. A folder with no `.git` entry does not count, so a branch checked out in the main checkout of a submodule, or of a repository made with `--separate-git-dir`, gives `""` too. Each eval's deciding `record` includes the `spec`, `run` and `evidence` recorded with it, when given. It reports facts, never a next step, and writes nothing. `--offline` does not ask the forge. See [Situation](../README.md#situation). | 0; 2 on any error, including an unknown or ambiguous task |
| `rig task start <task>`, `rig task finish <task> --sha <sha>` | `start` makes a git worktree and branch for a task and ties the worktree to a task file. A store task starts on `task/<slug>` when it has a `<slug>.md` task file, and otherwise on the branch it records (for example `task/<short>-<slug>`); a name the store does not know starts on `task/<name>`. With no task file and no `owns` field it is refused.  `finish` merges exactly the verified commit, given as its full id, into the default branch and removes the worktree. In a bare repository with linked worktrees, the worktree that has the default branch checked out serves as the main checkout; with none, both are refused. | 0; 1 refused, nothing changed (a merge conflict is aborted); 2 on any error |
| `rig task move <task> <state>` | Moves a task, checking the move's gates. Where the move takes a commit, `--sha` with a short id is recorded as the full id when git, or else the ids already recorded on the task, give one commit that starts with it; any other text, such as a branch or tag name, is recorded as given, with a warning. When the recorded ids decide and another commit fits too, a warning names the id taken. A `--sha`, `--pr` or `--reason` the move does not take is named on stderr and not recorded. | 0; 1 refused, nothing written; 2 on any error |
| `rig task drop <task> --reason <text>` | Ends a task that will not be merged, by moving it to the workflow's drop state (`"drop": true`, in `basic` it is `dropped`). It is `rig task move <task> <drop-state> --reason <text>`, with the same gates, hooks and output. With no drop state it is refused. | as `rig task move`: 0; 1 refused, nothing written; 2 on any error, and no `--reason` |

## Findings and notes

```text
rig finding add <task>                    Record a review finding on a task
    --severity <sev> --summary <text> [--path <p[:line]>] [--key <k>] [--field <name>=<value>]...
    [--sha <sha>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig finding list <task>                   List a task's findings
    [--status <s>]... [--blocking] [--json] [--repo <dir>]
rig finding set <task> <finding>          Change a finding's status
    --status <s> [--sha <sha>] [--reason <text>] [--actor <name>] [--once <k>] [--json]
    [--repo <dir>]; --sha is the commit claimed to fix it, --reason why it was closed
rig eval add <task>                       Record an evaluator's verdict, bound to a commit
    --stage <s> --verdict <v> --sha <sha> [--claim <id>] [--evidence <ref>]... [--base <sha>]
    [--mode full|incremental] [--range <a>..<b>] [--spec <rev>] [--run <id>]
    [--criterion <id>=<verdict>]... [--flake <test>[=<disposition>]]... [--skip <reason>=<n>]...
    [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig eval list <task>                      List a task's evaluator verdicts, flagging stale ones
    [--stage <s>] [--json] [--repo <dir>]
rig eval stats                            Show what each eval stage rejects and others had passed
    [--since <when>] [--ignore <verdict>]... [--json] [--repo <dir>]
rig note add [<task>]                     Add a note to a task
    --kind <k> --text <text> [--sha <sha>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
rig note list [<task>]                    List notes
    [--kind <k>] [--limit <n>] [--json] [--repo <dir>]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig finding`, `rig note` | Create and read findings and notes. `rig note add` with an empty task argument (`""`) is refused; leave it out for a repository note. | as `rig task` |
| `rig finding add --sha`, `rig note add --sha` | Records the commit the finding or note was made at. A `sha` that is not a full commit id here is refused (`sha-unknown`, exit 1; malformed is a usage error, exit 2). `finding list` and `note list` then show `stale: <reason>` (`--json`: `stale`, `staleReason`) when that commit is not the task's branch head. Staleness changes no status: a stale open finding still blocks. | as `rig finding`, `rig note`, and 1 for `sha-unknown` |
| `rig finding set --sha --reason` | Records how a finding was closed (`fixed`, `wontfix` or `deferred`): the commit claimed to fix it (`--sha`, a full commit id) and a reason (`--reason`, not blank). Both are optional and neither is allowed with `--status open`. Given again with the status the finding already has, only a value that differs from the stored one is written, as an addition to that close; otherwise nothing is written. `finding list` and `task show --findings` print `claimed at <short commit>`, the reason, who closed it and who last added to it; `finding list --json` and `finding set --json` carry `resolution`. It is a record: rig checks that the commit exists, not that it fixes anything, no gate reads it, and a bare close still works. `rig features` lists `finding-resolution`. | as `rig finding`; 1 `sha-unknown`, nothing written; 2 a malformed `--sha` or a blank `--reason` |
| `rig eval add <task>`, `rig eval list <task>` | `add` records an evaluator's verdict for a workflow stage (the `evals` key), bound to a full commit id with `--sha`, so a gate can tell a result at the head from a stale one. `list` shows every record with `superseded` and `stale` (`older`, `missing` or `no-head`). A fenced stage needs `--claim` when the task is claimed. A stage with `specField` or `criteriaField` passes a record only if its `--spec` and `--criterion` IDs match the task's fields; `add` stores an incomplete one, and the gate and `rig task situation` give `reason` and `details`. `rig features` lists this as `eval-requirements`. See [workflows.md](workflows.md#evals). | 0; 1 refused (`eval-refused`, `sha-unknown`, `claim-held`, `claim-superseded`), nothing written; 2 on any error, including a `--sha` that is not 40 or 64 hex characters |
| `rig eval stats` | For each declared stage: its records, the tasks they are on, those set aside by `--ignore`, the commits it rejected and which other stages had already passed them. It reads every task, final ones included, judges by the workflow in effect now, and writes nothing. `--since` takes `YYYY-MM-DD` (UTC) or an RFC 3339 time. `rig features` lists this as `eval-stats`. The rules and what the numbers do not say are in [workflows.md](workflows.md#what-each-stage-catches). | 0; 2 on any error. A task log that cannot be read is named on stderr and left out |

## Planning

```text
rig workflow show                         Show the workflow definition
    [--tree | --graph | --json] [--repo <dir>]
rig workflow validate [<file>]            Check a workflow file for errors
    [--json] [--repo <dir>]
rig workflow explain [<file>]             Say in plain words what a workflow does
    [--json] [--repo <dir>]
rig workflow try [<file>]                 Walk every move; report any that cannot be taken
    [--json] [--repo <dir>]
rig workflow diff <file>                  List tasks a new workflow file would strand
    [--json] [--repo <dir>]
rig next                                  List the tasks that are ready to work on
    [--who agent|human] [--limit <n>] [--json] [--repo <dir>]
rig context <task>                        Print the context an agent needs for a task
    [--budget <tokens>] [--format <text|json|markdown> | --json | --markdown] [--repo <dir>]
rig status                                Show a summary of tasks by state
    [--json]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig workflow` | Shows the workflow in effect, or checks a workflow file. `explain` says in plain words what it does; `try` walks every move and reports any that cannot be taken, any state that neither a move nor a new commit reaches (it does not report a state only a new commit reaches) or any state with no way out, assuming gates that need the outside world; `diff <file>` lists the tasks a new file would strand. | 0; `validate` 1 invalid; `try` 1 a move cannot be taken, a state is unreached or a dead end; `diff` 1 some task stranded; 2 on any error |
| `rig next`, `rig context` | List what each open task needs, and print a size-limited brief for one task. They never call the forge. | 0; 2 on any error |
| `rig status` | Prints the handoff note, task files, worktrees and open pull requests, then a view of the store: open tasks with their effective states, and open findings. The store view reads only local data and makes no network call. | 0; 2 on a usage error |

## Branches and pull requests

```text
rig push <task|branch>                    Push a task or record branch to origin
    [--worktree <path>]
rig clean                                 Remove stale worktrees, branches and build output
    [--apply] [--online] [--fetch] [--dropped] [--min-age <dur>] [--keep <branch>]...
    [--include-ignored] [--no-open-files-check] [--no-sizes] [--json] [--repo <dir>]
    [--branch <exact> [--sha <sha>]]
rig pr view                               Show a pull request
    [<pr|branch> | --task <id>] [--json] [--repo <dir>]
rig pr list                               List pull requests
    [--mine] [--head <branch>] [--state open|closed|merged] [--limit <n>] [--json] [--repo <dir>]
rig pr checks                             Show a pull request's CI checks
    [<pr|branch> | --task <id>] [--json] [--repo <dir>]
rig pr open                               Open a pull request
    --head <branch> --title <text> [--base <branch>] [--body <text>] [--draft] [--repo <dir>]
rig pr wait                               Wait for CI on a pull request or run to finish
    <pr-number | --run <run-id> | --commit <rev>> [--repo <dir>]
    [--workflow <file or name>] [--event <event>] [--branch <name>]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig push <task\|branch>` | Pushes one branch to `origin`. A task resolves to its branch: a task in the store (by slug, short id or id) to `task/<slug>` when a task file `<slug>.md` exists, else to the branch recorded on the task, a task file named exactly `<task>.md` to `task/<task>`, and last the old prefix lookup, so `07` still resolves to `task/07-<slug>`. A literal branch name is pushed as it is. | 0 pushed; 1 the push failed; 2 refused, git never ran |
| `rig pr view`, `checks`, `list` | Prints pull requests and their CI state in one neutral form. | 0; 2 on any error |
| `rig pr open` | Opens a pull request for a branch that is already pushed. It never pushes. | 0; 2 on any error |
| `rig pr wait` | Blocks until a pull request's checks, or one CI run, finish. `--commit` finds the run by its commit, and waits up to three minutes for a matching one to appear; GitHub needs `--workflow` (a file name or the workflow's name), GitLab takes none, and `--event` and `--branch` narrow the match. A pull request with no checks yet is waited on for up to three minutes for them to appear. On GitHub a pull request is green only after two matching looks ten seconds apart, with no check pending, because more checks can be created as jobs end, so keep `CI_WAIT_TIMEOUT` (seconds, default 3600) well above 10, for example 30. | 0 green; 1 red; 2 error or timeout |

## Tracker

```text
rig tracker pull                          Import tracker issues as tasks
    <key> | --query <q> | --label <l> [--children[=<depth>]] [--limit <n>] [--state <s>]
    [--actor <name>] [--json] [--repo <dir>]
rig tracker push <task>                   Create or update tracker issues from tasks
    [--tree] [--dry-run] [--actor <name>] [--json] [--repo <dir>]
rig tracker refresh                       Refresh tasks from their tracker issues
    [<task> | --all] [--dry-run] [--actor <name>] [--json] [--repo <dir>]
rig tracker report <task>                 Post a task's status or a comment to its tracker issue
    [--status] [--comment pr|state|summary] [--include findings|notes]... [--dry-run]
    [--actor <name>] [--once <k>] [--if-linked] [--json] [--repo <dir>]
rig tracker show <key>                    Show a tracker issue
    [--json] [--repo <dir>]
rig tracker status                        Check the tracker connection and configuration
    [--json] [--repo <dir>]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig tracker pull` | Creates linked tasks from one issue, a search or a label, and with `--children` the issue's sub-issues. | 0; 1 `--state` refused; 2 on any error, or if any issue failed |
| `rig tracker push` | Creates an issue on the tracker for a task that has none, and with `--tree` for its unlinked descendants, then links each. The type comes from the workflow's `tracker.push`. `--dry-run` prints what would be sent. | 0; 1 refused before anything is created; 2 on any other error, including a create that failed part way |
| `rig tracker refresh` | Re-reads linked issues and overwrites the owned fields of their tasks with the tracker's values. `--dry-run` writes nothing. | 0; 2 on any error, or if any task failed |
| `rig tracker report` | Sends a linked task's progress to its issue: a status from the workflow's `tracker.report.status`, then a comment (`pr`, `state` or `summary`; findings and notes only with `--include`). With neither `--status` nor `--comment` it sends the status and a `state` comment. Each send is recorded in a `tracker-report` event (the status as `from`, `to` and the requested `asked`). A comment the same as the last one of its kind is skipped. For a status the same as the last one reported, rig reads the issue: another status there is overwritten if the task has moved since, and otherwise left alone (`--json` has `trackerStatus`; unread, nothing is sent and rig warns). The wanted status found there after a move is recorded as an event with equal `from` and `to`, and not sent. `--dry-run` prints what would be sent and writes nothing. With `--if-linked`, a task with no tracker link, or a repository with no tracker, sends nothing and exits 0 (`--json` prints `{"skipReason": "not linked"}` or `"no tracker"`). | 0; 1 no status mapped for the state, no such transition, or no pull request for `--comment pr`, with nothing sent; 2 on any other error |
| `rig tracker show`, `rig tracker status` | Prints one issue; or prints the tracker kind and the scope it came from, whether its configuration is trusted, what it supports and whether the login works, and, for Jira, whether the configured project exists. Neither writes. | 0; 2 on any error |

## Hooks

```text
rig hooks start <cmd> [<args>...]         Start long-running work that outlives the hook
    [--json]
rig hooks deliver                         Deliver queued hooks' events, at least once
    [--follow | --json] [--repo <dir>]
rig hooks status                          Show queued hooks' runners and parked events
    [--json] [--repo <dir>]
rig hooks retry <hook>                    Release a hook's parked events for another try
    [--repo <dir>]
rig hooks skip <hook> <event>             Drop a parked event so it is never delivered
    [--repo <dir>]
rig hooks init <hook>                     Start a new hook's cursor at the current tips
    [--json] [--repo <dir>]
rig events                                List events across all tasks, from a cursor
    [--cursor <name> | --cursor-file <file> | --since <file>]
    [--from-start] [--follow] [--json] [--repo <dir>]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig hooks start` | Starts a program detached, without the `RIG_HOOK_*` variables, so long work outlives the hook that starts it. Prints its process id. | 0; 2 on any error |
| `rig hooks deliver` | Delivers queued hooks' events at least once, one worker per hook. One-shot, it exits 1 when it parked or skipped an event; `--json` lists them. `--follow` runs until interrupted. See [hooks.md](hooks.md). | 0 none parked or skipped; 1 some parked or skipped; 2 on any error |
| `rig hooks status`, `retry`, `skip` | `status` shows each hook's runner, parked events and pending events; `retry` releases a hook's parked events; `skip` drops one for good. | 0; 1 `retry` or `skip` refused (unknown or inline hook; for `skip`, no such parked event or a live runner holds the hook); 2 on any error |
| `rig hooks init <hook>` | Saves a `from: now` hook's place at the current tips, so events written after it are delivered. | 0; 1 the hook has a place, is `from: start`, or is unknown or inline; 2 on any error |
| `rig events` | Prints events across all tasks, and notes that belong to no task: plain `rig events` prints the last 20, and `--cursor <name>` keeps a named cursor, from which it prints what is new. `--follow` keeps printing new ones. See [hooks.md](hooks.md). | 0; 2 on any error |

## Setup

```text
rig init --template <name>                Write a starter workflow file
    [--out <file>] [--force] [--json]
rig config get <key>                      Print a config value
    [--global|--repo|--local] [--json]
rig config set <key> <value>              Set a config value
    --global|--repo|--local
rig config unset <key>                    Remove a config value
    --global|--repo|--local
rig config list                           List config values
    [--global|--repo|--local] [--show-origin] [--json]
rig login                                 Log in to the forge, then Jira when tracker.kind is jira
rig login <service>                       Log in to github, gitlab or jira; the flags are for jira
    [--url <site>] [--user <email>] [--token] [--repo] [--store keychain|file]
rig login status                          Show which services you are logged in to
    [--json]
rig logout <service>                      Log out of jira; github/gitlab print the gh/glab command
    [--url <site>] [--repo]
rig update                                Update rig to the latest release
    [--check] [--to <version>] [--json]
rig version                               Print the rig version
rig features                              List what this rig can do, by name
    [--json]
```

| Command | What it does | Exit codes |
|---|---|---|
| `rig init --template <name>` | Writes a starter workflow file, `.rig/workflow.json` or `--out`, from `minimal`, `pr-gated` or `kit-loop`, and checks it. It changes no config and prints how to point rig at the file. See [workflows.md](workflows.md). | 0; 1 the file exists and no `--force`; 2 no or unknown template, or an error |
| `rig config` | Reads and writes settings in `~/.rig/config.json` (`--global`, `--repo`) or `<repo>/.rig/config.json` (`--local`). `rig config set` needs a scope. | 0; `get` 1 not set; 2 on any error |
| `rig login`, `rig logout` | `login` hands over to `gh` or `glab` for GitHub and GitLab, and stores a Jira token in the keychain. `rig login status` shows where you are logged in, never a token. For Jira, `--token` stores a personal access token, with no user; `--pat` is its 0.4.0 name and still works. | 0; 1 a login failed; 2 on any error |
| `rig features` | Lists what this rig can do, one name per line, sorted; `--json` prints `{"features": [...]}`. A caller asks for a feature by name instead of comparing versions. See [Features](../README.md#features). | 0; 2 on any error |
