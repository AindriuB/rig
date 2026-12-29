# Hooks

A **hook** is a program of your own that rig runs after it writes an event. Use
one to ping a chat, write back to a pull request or tracker, start a preview
environment, or start the next agent. A hook runs after the write is made, so
it can never refuse or undo it. Something that must be able to refuse a move is
a `command` gate (see [workflows.md](workflows.md)).

Hooks are part of the workflow file, which comes only from your own config,
never from a repository. This page is the full reference. It describes rig
0.8.0.

## Configuring a hook

```json
"hooks": [
  { "name": "chat-stopped", "on": "enter:stopped",
    "run": ["notify-chat", "{short}", "--", "{reason}"] },
  { "name": "preview", "on": ["enter:pr_open", "final"],
    "env": ["GH_TOKEN"], "timeout": "20s", "run": ["preview-env", "{id}", "{state}"] }
]
```

Hooks run in file order. `rig workflow validate` checks every key below.

| Key | Values | Meaning |
|---|---|---|
| `name` | Lower-case letters, digits and `-`, starting with a letter or digit, at most 40 characters, unique in the workflow. | Names the hook in `RIG_ACTOR`, `RIG_HOOK_NAME`, messages and the `cause` of what it writes. Optional: a hook without one is called `hook-<n>`, where `n` is its position counting from 1, and rig prints a warning. |
| `on` | One selector, or a list of selectors. Required. | Which events fire the hook. Any selector in a list matching is enough. |
| `run` | A non-empty argument vector. Required. | The program and its arguments. rig never uses a shell. An argument that is exactly `{short}`, `{id}`, `{slug}`, `{state}`, `{reason}` or `{sha}` is replaced by its value. |
| `mode` | `inline` (the default) or `queued`. | `inline` runs the hook after the write, and rig waits. `queued` hands the event to a runner you start, `rig hooks deliver`, which runs the hook later, at least once. See [Queued hooks](#queued-hooks). A queued hook must have a `name`. |
| `timeout` | A Go duration above zero, such as `10s` or `1m`. | How long the hook may run. An inline hook defaults to 30 seconds, which is also its longest. A queued hook defaults to 2 minutes and may have up to 30 minutes. |
| `env` | A list of variable names, or `PREFIX*` entries such as `GH_*`. | Variables of rig's own environment the hook may also see. See [The environment](#the-environment). `*` alone and empty entries are refused. |
| `from` | `start` or `now`. | Where a queued hook begins the first time a runner sees it. `now` (the default) starts at the end of every log, so old events are not delivered. `start` delivers every event already written. Queued hooks only. |
| `maxDepth` | An integer, 1 or more. | The deepest `cause.depth` a queued hook runs for. An event caused at a greater depth is skipped, not run. With no `maxDepth` a queued hook is uncapped. Queued hooks only. |
| `when` | `linked`. | The hook fires only for a task that is linked to a tracker issue. An inline hook does not match an event whose task has no link; a queued hook counts such an event delivered without running the program. An event with no task (a repository note) never matches. Any other value is a validate error at `hooks[<i>].when`. |

### Selectors

| `on` | Fires when |
|---|---|
| `transition` | A `transition` event is written: a task moved. |
| `enter:<state>` | A transition whose target is `<state>`. The state must be declared. |
| `leave:<state>` | A transition whose source is `<state>`. The state must be declared. |
| `final` | A transition into a state marked `"final": true` (`merged` in the kit-loop workflow). |
| `kind:<kind>` | An event of that kind. `<kind>` is one of `created`, `transition`, `field`, `count`, `finding`, `finding-status`, `note`, `parent`, `external`, `tracker-sync`, `tracker-report`, `tracker-push`, `usage`. An older rig refuses the whole workflow file that names `kind:usage`, so name it only after every rig that loads the file, CI included, is upgraded. Only `rig events` and queued hooks see the three `tracker-*` kinds; `rig tracker` runs no inline hooks. |
| `kind:*` | Every event of every kind, bookkeeping kinds such as `count` and `field` included. |

`on` may be a list, such as `["enter:pr_open", "final"]`. One hook then sees
its setup and its teardown events, in the order they were written.

`stopped` is not final, so a teardown hook that must also run when a task is
stopped lists both: `["final", "enter:stopped"]`.

`{state}` is the task's state after the event, for every kind. `{reason}` and
`{sha}` mean something only for a `transition`; a hook that uses one with a
selector that can fire for another kind is refused when the workflow loads.

A reason may start with `-`, and a program may then read it as an option, so put
`--` before `{reason}`. The program must accept `--`; a script that reads its
arguments by position sees it as one of them. rig's own commands take no `--`
(except `rig hooks start`, before the program it starts), so in a hook that runs
`rig`, pass the reason as the value of an option, such as `--text` of
`rig note add`. A task made by an older rig may have a slug that starts with `-`;
`{short}` never does.

### When hooks run

Every event written by a single-task command fires its own hooks, except
`rig tracker` commands, which run no inline hooks (see Known limits). `rig task
move` writes a `transition` and then a `count` when the transition counts
something, and each fires the hooks that match it. A hook for a note is fired
by `rig note add`, one for a finding by `rig finding add` and `set`, and so on.
Hooks run after the store lock is released, so a hook may itself call `rig`.

A hook that fails (non-zero exit, timeout, not found) is reported on standard
error and, for `rig task move --json`, in `hookErrors`. Later hooks still run,
the write stands, and the command's exit code does not change.

## What a hook receives

Standard input is one JSON object:

```json
{"format": 1,
 "event": {"v": 1, "id": "01J...", "seq": 7, "time": "...", "actor": "ann", "kind": "transition", "data": {"from": "reviewed", "to": "verified"}},
 "task": {"id": "...", "short": "07", "slug": "auth", "state": "verified", "...": "..."},
 "effective": "verified"}
```

- `format` is the payload's own version, separate from the event's `v`.
- `event` is the stored event: `{v, id, seq, time, actor, kind, data}`, plus
  `cause` when a hook made the write.
- `task` is the task as recorded right after that event. It is not the task
  now: a delayed `enter:pr_open` reports `pr_open`, not `merged`. It has the
  same fields as `rig task show --json`, `usage` among them when `rig task
  usage` has recorded any.
- `effective` is the task's state after branch-head rules, which only the
  live command can know. It is in the payload of inline hooks only, and
  absent from `rig events`.
- For a repository note that belongs to no task (`kind:note`), `task` is
  `null` and `effective` is absent.

### Findings that change status

The `data` of a `finding-status` event has `finding` (the full id) and `status`,
and each of these fields when it applies:

| Field | Meaning |
|---|---|
| `sha` | The full id of the commit claimed to fix the finding. rig does not check that it does. |
| `reason` | Why the finding was closed. |
| `amends` | The id of the `finding-status` event that closed the finding. This event only sets the `sha`, the `reason` or both on that close, replacing an earlier value; one it leaves out is unchanged. |

An event with `amends` is not a status change: `rig finding set` writes one when
the finding already has that status and `--sha` or `--reason` gives a new value. Its
`status` repeats the one the finding had, so a hook that acts on `data.status`
must skip events that have `amends`, or it takes the change for a new close.

The event's `v` stays 1 because the three fields are optional additions:
`finding` and `status` keep their shape.

### The contract, and what may change

- **New event kinds are additive.** A selector never matches a kind it does
  not name, except `kind:*`. A consumer of `kind:*` must ignore kinds it does
  not know.
- **New event fields are additive**, as `cause` was. Readers ignore fields
  they do not know.
- **Changing the shape of an existing kind's `data` bumps the event's `v`.**
  `format` changes only when the payload's own shape does.

## The environment

A hook gets an allowlisted environment, not rig's. These variables pass when
set (names match case-insensitively on Windows):

| Group | Variables |
|---|---|
| System | `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `TMPDIR`, `TZ`, `LANG`, `LC_*`, `TERM` |
| Windows | `SystemRoot`, `SystemDrive`, `windir`, `ComSpec`, `PATHEXT`, `TEMP`, `TMP`, `USERPROFILE`, `USERNAME`, `HOMEDRIVE`, `HOMEPATH`, `APPDATA`, `LOCALAPPDATA`, `ProgramData`, `ProgramFiles*`, `COMPUTERNAME`, `PROCESSOR_ARCHITECTURE`, `NUMBER_OF_PROCESSORS` |
| Network | `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, in both upper and lower case; `SSL_CERT_FILE`, `SSL_CERT_DIR` |
| Desktop session | `XDG_*`, `DBUS_SESSION_BUS_ADDRESS` (the Linux secret store and the gh keyring need them) |
| Tool config | `GH_CONFIG_DIR`, `GLAB_CONFIG_DIR`, `GIT_CONFIG_GLOBAL`, `GIT_SSH_COMMAND`, `GIT_ASKPASS` |
| rig | `RIG_WORKFLOW` |

Nothing else passes: not `GH_TOKEN`, `RIG_*_TOKEN`, cloud credentials or
`SSH_AUTH_SOCK`. `gh`, `glab` and `git` still find their stored logins through
their config directories. A hook that needs another variable lists it:

```json
{ "name": "pr-comment", "on": "enter:pr_open", "env": ["GH_TOKEN"], "run": ["pr-comment", "{short}"] }
```

An `env` entry is an exact name, or a prefix ending in `*` (`"GH_*"`). It
lets that variable through only if rig has it. It cannot invent a value. Keep
webhook URLs and secrets in the hook program's own config, never in
placeholders.

`command` gates and `exec` tracker programs keep their inherited environment.
Only hooks are allowlisted.

rig then sets these for every hook:

| Variable | Value |
|---|---|
| `RIG_ACTOR` | `hook:<name>`. Anything the hook writes with `rig` is recorded under this actor, unless it passes `--actor`. |
| `RIG_HOOK_NAME` | The hook's name. |
| `RIG_HOOK_EVENT` | The id of the event being handled. |
| `RIG_HOOK_TASK` | The id of that event's task. Unset for a repository note. |
| `RIG_HOOK_DEPTH` | The depth of the event being handled: the `depth` of its `cause`, or 0 when it has none. See [Writing back without looping](#writing-back-without-looping). |

### Time limit

A hook has its `timeout`: 30 seconds by default and at most 30 seconds for an
inline hook, 2 minutes by default and at most 30 minutes for a queued one. At the
limit rig sends the hook's process group SIGTERM (Unix), waits 5 seconds, then
kills it. On Windows the hook is killed at once. Handle SIGTERM to clean up.
A `rig` command the hook started that is killed by SIGTERM releases the store
lock before it exits, so a timed-out write-back does not hold up other writers.

## Writing back without looping

A hook that calls `rig` writes events, and those events fire hooks. rig stops
this from running away.

A write made while `RIG_HOOK_EVENT` is set records a `cause` on its event:
`{"event": <id>, "hook": <name>, "depth": <n>}`. The depth is read from the
log, not from the environment: it is the depth recorded on the cause event plus
1, or 1 when that event has no `cause`. A cause event that cannot be found (a
leaked variable, an event from another clone) counts as depth 1 and is still
recorded, unless `RIG_HOOK_DEPTH` is set: the depth is then its value plus 1.
That is the cross-repository fallback: a hook that writes to another
repository, whose log cannot hold the cause event, keeps the chain bounded
because `RIG_HOOK_DEPTH` is in its environment. A value that is not a
non-negative integer is ignored. Because the chain is on the log, or carried in
`RIG_HOOK_DEPTH`, it is bounded across processes.

A write at depth 3 or more still happens, but runs **no inline hooks**, and rig
prints `hook depth 3 reached: no hooks run for event <id>`. So a hook that
writes can cause at most two further rounds of hooks. This limit is for inline
hooks. A queued hook has no cap unless it sets `maxDepth`: one whose own writes
match its selectors can run for ever, so set `maxDepth`.

### Long work

An agent or a build that a hook starts and that outlives the hook has two
problems:

1. It would inherit `RIG_HOOK_EVENT`, so every write it makes would count as
   caused by the hook. After three rounds its writes would stop firing hooks.
2. The hook's process group is killed when the hook times out or is
   cancelled, so anything still in it dies then. A hook that ends normally
   leaves its descendants running.

Start such work with `rig hooks start`:

```
rig hooks start [--json] [--] <cmd> [args...]
```

It starts `<cmd>` with no `RIG_HOOK_*` variables, detached in its own session
(Unix) or outside the hook's job (Windows), with no standard input or output,
and prints its process id (`{"pid": n}` with `--json`) and returns at once. rig
flags before `<cmd>` belong to rig. Everything after `<cmd>` belongs to the
program. It starts the program in the current directory, so a hook that must
run it elsewhere changes directory first. The program keeps the hook's
allowlisted environment (the `env` names the hook lists) and `RIG_ACTOR`, which
is `hook:<name>`; only the `RIG_HOOK_*` variables are removed. On Windows, if the
hook's job forbids breakaway, rig warns that the child will not outlive the job.

If you start work some other way, clear `RIG_HOOK_*` and detach it yourself
(`setsid`, closing its pipes).

## Recipes

Each recipe is one `hooks` entry. The programs named are yours.

**Ping chat when a task stops or is ready.**

```json
{ "name": "chat", "on": ["enter:stopped", "enter:ready"], "run": ["notify-chat", "{short}", "{state}", "--", "{reason}"] }
```

`{reason}` is empty for a transition that has none. A slow chat call delays
the command, so keep `timeout` short: `"timeout": "5s"`.

**Write back to a pull request or the tracker.** The hook runs under its own
name, so the audit trail shows who wrote what.

```json
{ "name": "pr-label", "on": "enter:stopped", "env": ["GH_TOKEN"], "timeout": "20s",
  "run": ["label-pr", "{short}", "needs-decision"] }
```

Inside, `label-pr` may call `rig note add "$RIG_HOOK_TASK" --kind note --text ...`
or `rig tracker report`. The note records `cause` and actor `hook:pr-label`.
A queued hook can run twice for one event, so make its write-back safe to
repeat: `rig` commands inside a hook take [`--once`](#--once-make-a-write-safe-to-repeat)
by default. A program that does other work, such as a chat call, checks for its
earlier result itself. The event id in `RIG_HOOK_EVENT` is a stable key to
deduplicate by.

**Preview environment up and down.** One hook with a list sees setup and
teardown in order. Stopped tasks are not final, so list both.

```json
{ "name": "preview", "on": ["enter:pr_open", "final", "enter:stopped"], "env": ["GH_TOKEN"],
  "run": ["preview-env", "{id}", "{state}"] }
```

`preview-env` brings the preview up for `pr_open` and down for `merged` or
`stopped`, from `{state}`. It does the work within the timeout, or hands it to
`rig hooks start`.

**Worktree or devcontainer setup and cleanup.**

```json
{ "name": "worktree", "on": ["enter:implementing", "final"], "run": ["setup-or-clean", "{slug}", "{state}"] }
```

It runs on the machine that made the write. It misses a task that drops back to
`implementing` because a commit moved it, which writes nothing (see
[Known limits](#known-limits)).

**Drive the agent loop.** Start the next agent when a task enters `changes` or
`reviewed`. The agent outlives the hook, so use `rig hooks start`:

```json
{ "name": "next-agent", "on": ["enter:changes", "enter:reviewed"],
  "run": ["rig", "hooks", "start", "--", "run-agent", "{short}", "{state}"] }
```

The agent inherits only the variables the hook lists in `env`, so list what it
needs. Its own `rig` writes are recorded with actor `hook:next-agent`, because
the started program keeps `RIG_ACTOR`. They are not counted as hook-caused, so
the loop does not stop after three rounds.

**A dashboard.** Inline hooks can lose an event if the endpoint is down. A
dashboard that must lose none uses a queued hook, or reads the feed instead:

```
rig events --follow --json --cursor-file ~/.rig-dashboard.cursor | send-to-dashboard
```

The cursor file holds the place, so a restart picks up where the last run
stopped. See [rig events](#rig-events).

## Queued hooks

An inline hook runs while the command that wrote the event waits, and a failure
is reported once and forgotten. A **queued** hook (`"mode": "queued"`) is
delivered later by a runner, so it can be slow or fail and still not lose the
event.

```json
{ "name": "report", "mode": "queued", "on": "enter:stopped", "from": "now",
  "maxDepth": 2, "timeout": "5m", "env": ["GH_TOKEN"],
  "run": ["rig-report", "{short}", "{state}"] }
```

- **At least once.** The runner saves its place only after the hook succeeds.
  After a crash between the hook finishing and the save, the hook runs again for
  the same event. Deduplicate by the event id in `RIG_HOOK_EVENT`, or let the
  default `--once` key of a `rig` write-back do it.
- **Order within a task.** A task's events are delivered one at a time, in the
  order they were written. There is no order across tasks.
- **One cursor per hook.** Each queued hook keeps its own place under
  `<common>/rig/hooks/<workflow>/`, where `<common>` is the repository's git
  common directory. The file is named for the hook, so **renaming a hook resets
  its cursor**: it starts again, from `from`, as a new hook.
- **Where it starts.** `from`, as in the key table: `now` by default. A hook
  with `from: now` that you add later starts at the tips the first time a runner
  sees it, so events written before that are not delivered. Run
  `rig hooks init <hook>` when you add the hook to save its place at once; see
  [Operating queued hooks](#operating-queued-hooks).
- **Workflow filter.** A queued hook sees only the events of tasks in its own
  workflow, and repository notes. A task keeps the workflow name it was created
  under, so after you rename a workflow its earlier tasks are not delivered; see
  [The runner](#the-runner) for what rig prints.
- **Payload and environment.** Standard input is `{"format": 1, "event": ...,
  "task": ...}` as `rig events --json` prints it, with no `effective`. The
  allowlisted environment and `RIG_*` variables are an inline hook's.
- **Working directory.** The repository root, the main worktree, not the folder
  the runner was started in.
- **Retries and parking.** A hook that fails (non-zero exit, timeout, not found)
  is run again, 5 attempts in all, waiting 1, 2, 4 and 8 seconds between them,
  about 15 seconds in all, with no longer cap. After the fifth failure the event is
  **parked**: the runner stops delivering that task's later events to that hook,
  so order is kept, and carries on with every other task. A parked event waits
  for you: see [Operating queued hooks](#operating-queued-hooks).
- **`maxDepth`.** An event whose `cause.depth` is greater than `maxDepth` is
  **skipped**, with the reason `depth <n> exceeds maxDepth <m>`. A hook with no
  `maxDepth` is uncapped. A selector error is skipped the same way. Both fail
  the same way on every try, so they are not retried or parked: the runner moves
  past the event, prints `rig hooks deliver: <hook>: skipped <event> of <task>:
  <reason>` on standard error, and the task's later events go on.
- **Parallel.** Each queued hook has its own worker, so a slow or failing hook
  does not hold the others back. Within one hook the order is as above, and its
  place is written only by its own worker.
- **Timeout.** 2 minutes by default, 30 minutes at most.

### The runner

```
rig hooks deliver [--follow | --json] [--repo <dir>]
```

`rig hooks deliver` delivers every queued hook's pending events once and
returns. With `--follow` it delivers every second until interrupted, and with
no queued hooks it waits until interrupted. It holds a lease per hook, so a
second runner skips a hook the first holds, with one warning, and a hook is
never delivered twice at once. The one exception is a lost lease: if another
runner takes the lease over while an event's program is already running, that
program can finish beside the new holder's delivery, but this runner writes
nothing for it and delivers nothing further. Hooks are delivered in parallel,
one worker per hook, each in its own order.

On Unix, SIGHUP (a closed terminal) stops the runner as SIGINT and SIGTERM do:
the running hook's process group is ended, the leases are released and the event
stays undelivered. A runner started with SIGHUP ignored, as `nohup` does, keeps
running.

Output never holds the runner up. When nothing reads its standard error (Ctrl-S
in the terminal, a full pipe to a stalled reader), heartbeats and deliveries go
on, and no lock or lease waits for the reader. The messages are queued and
written in order when the reader takes them again:

| | `rig hooks deliver` | `--follow` |
|---|---|---|
| Queue | no limit, because a pass ends | 1 MiB. Messages past it are dropped until the reader has taken all that is queued |
| Normal end | releases the leases, then waits as long as the reader needs, then prints `--json` | none |
| SIGINT, SIGTERM or SIGHUP, also during that wait | releases the leases, waits at most 2 seconds for output, then exits | the same |
| A state that cannot be written (exit 2) | as a normal end | as for a signal, so a supervisor sees the exit |

Where `--follow` dropped messages, one line says how many:

```
rig hooks deliver: <n> messages were dropped because standard error was not being read
```

What is still queued after the 2 seconds is lost, the `--json` object too, and
rig writes nothing more to standard error.

A run also ends when the reader of its standard error is gone (`2>&1 | less`,
then quit). It learns this from the next message it writes, so a quiet run goes
on until then. It then does what it does on SIGHUP: the running hook programs
are ended, the leases are released, the events stay undelivered, and it exits as
an interrupted run does. Any other write error, such as a full disk behind a log
file, is ignored.

A lease records the id of the machine that took it, `~/.rig/machine-id`. A lease
from this machine, or one that names no machine (an older rig wrote it), is held
while the runner's process runs. When the id cannot be read, every lease is
judged by the process.

A lease from another machine, such as a host and a devcontainer that share a
repository, is held while its heartbeat is less than 2 minutes old. An older one
is not taken at once, because the holder may be alive: this machine may just
have woken from sleep, or the holder's clock may be behind. The runner first
**watches** the lease, looking about once a second, and takes it over when it
has not changed for 45 seconds of the runner's own time. A runner writes its
heartbeat every 30 seconds, so a live one shows itself in that time. Any change
starts the watch again, however old the new heartbeat looks here, and so does a
pause of more than 10 seconds between two looks, because this machine slept. So
after a runner dies, one on another machine takes over in about 3 minutes.

While a lease is watched:

| Command | What it does |
|---|---|
| `rig hooks deliver --follow` | counts the hook as held, with the one warning, and looks again each pass; the other hooks go on |
| `rig hooks deliver` | says that it is watching, waits, then delivers; if the lease changes, it skips the hook as held. Several hooks wait side by side. An interrupt, SIGTERM or SIGHUP ends the wait at once |
| `rig hooks skip` | waits in the same way, then skips the event; if the lease changes, it refuses. An interrupted wait skips nothing and exits 2 |
| `rig hooks status` and the no-runner warning | do not wait: a heartbeat 2 minutes old means no runner |

The two that wait print this on standard error (`skip` begins it with
`rig hooks skip:`):

```
rig hooks deliver: <hook>: watching the lease of another machine for 45 seconds (last heartbeat 2026-12-23T09:00:00Z); it is taken over if it does not change
```

If the holder releases the lease during the wait, the command takes it and goes
on at once.

The limits of this rule:

- Two environments that share one home folder share the id, so each judges the
  other's lease by a process id that means nothing to it.
- A holder that sleeps for longer than the 2 minutes and the watch loses its
  lease, and a program it was running can finish beside the new holder's.
- A dead holder whose clock ran ahead is replaced that much later.
- For a live holder whose clock is 2 minutes or more behind, `rig hooks status`
  and the warning say that there is no runner. Its lease is still not taken.
- A runner that is suspended (Ctrl-Z, a paused container) counts as one that
  sleeps.

A one-shot run exits:

- 0 when nothing was parked or skipped in the pass;
- 1 when at least one event was parked (a program that kept failing) or skipped
  (`maxDepth` or a selector error) in the pass;
- 2 when a hook's lease, state or feed could not be read, or its state could not
  be written after a delivery or a park, because the same event would otherwise
  run again on every pass. The other hooks are still delivered, and 2 wins over
  1.

A program that exits non-zero is retried and then parked; that makes the run
exit 1, so a script can branch on it. `--follow` has no such code: it delivers
until interrupted, and exits 2 when a hook's state cannot be written.

`--json` (one-shot only; with `--follow` it is exit 2) prints one object,
`{"parked": [...], "skipped": [...]}`. Each item is `{"hook", "task", "event",
"attempts", "reason"}`, with `task` the task's slug. An empty list is `[]`.

**rig never starts the runner itself.** A runner started by a write would run
your hook programs, with your credentials, as a side effect of a command that
may be an agent's. You start it, and so decide where and as whom it runs. Give
the service the workflow (`RIG_WORKFLOW`) and the variables the hooks list in
`env`, once.

While no runner is alive, a write that makes an event a queued hook matches
prints this on standard error, once per command and hook:

```
rig task move: warning: queued hook <name> has undelivered events and no runner; start one with rig hooks deliver --follow
```

A hook that has never run, and has no `"from": "start"`, prints this line
instead, because a runner started now begins at the newest events and would not
deliver these. Run `rig hooks init <hook>` to start it at the current tips
before the events you want delivered are written:

```
rig task move: warning: queued hook <name> has not started and no runner, so these events will not be delivered; a runner started now begins at the newest events
```

For the warning, a runner counts as alive while it holds the lease and its
heartbeat is less than 2 minutes old, on this machine too. A runner that is alive
but silent may be hung, so status can say `running` while a write warns.

A write to a task created under another workflow name prints neither line. For
each queued hook that matches, with or without a runner, it prints this, where
`old` is the task's workflow:

```
rig note add: warning: queued hook <name> does not deliver this task, because the task was created under workflow old
```

The runner passes over those events and says so on standard error, once per hook
and run (with `--follow`, at the first pass that has any). The exit code and
`--json` do not change:

```
rig hooks deliver: <name>: passed over 2 matching events of tasks created under another workflow: old
```

The first time a runner sees a `from: now` hook that has no saved place, and the
feed already holds events the hook matches, it starts at the tips and prints
this once, on standard error:

```
rig hooks deliver: <hook>: starting at the current tips; <n> earlier matching events will not be delivered (run rig hooks init <hook> when you add a hook, or set "from": "start")
```

**launchd (macOS).** Save as `~/Library/LaunchAgents/dev.rig.hooks.plist`, with
your own repository, then `launchctl load` it:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.rig.hooks</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/local/bin/rig</string>
    <string>hooks</string>
    <string>deliver</string>
    <string>--follow</string>
    <string>--repo</string>
    <string>/Users/you/work/myrepo</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>/usr/local/bin:/usr/bin:/bin</string>
    <key>RIG_WORKFLOW</key><string>/Users/you/.config/rig/workflow.json</string>
    <key>GH_TOKEN</key><string>...</string>
  </dict>
  <key>KeepAlive</key><true/>
  <key>RunAtLoad</key><true/>
  <key>StandardErrorPath</key><string>/Users/you/Library/Logs/rig-hooks.log</string>
</dict>
</plist>
```

**systemd (Linux, user unit).** Save as `~/.config/systemd/user/rig-hooks.service`,
then `systemctl --user enable --now rig-hooks`:

```ini
[Unit]
Description=rig queued hooks for myrepo

[Service]
ExecStart=/usr/local/bin/rig hooks deliver --follow --repo %h/work/myrepo
Environment=RIG_WORKFLOW=%h/.config/rig/workflow.json
EnvironmentFile=-%h/.config/rig/hooks.env
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
```

Put secrets such as `GH_TOKEN=...` in `hooks.env`, readable only by you. A
restart is safe: the runner picks up from each hook's saved place.

### Operating queued hooks

```
rig hooks status [--json] [--repo <dir>]
rig hooks retry <hook> [--repo <dir>]
rig hooks skip <hook> <event> [--repo <dir>]
rig hooks init <hook> [--json] [--repo <dir>]
```

- **`rig hooks status`** prints one line per queued hook, such as
  `report: runner running (pid 412, last heartbeat ...), started, 1 parked, 2 pending (oldest 2026-11-29T09:00:00Z)`,
  then one line per parked event: task, event id, attempts and the last error.
  `runner none` means no live runner; for a lease from another machine, that is
  a heartbeat 2 minutes old or more. Each line ends with the hook's pending
  work: `, <n> pending (oldest <time>)`, or `, 0 pending`. Pending events are
  the ones after the hook's saved place that it matches and that are not parked;
  with no saved place, `from: start` counts every matching event and
  `from: now` counts 0. A hook with parked events counts as started even with no
  saved place. `--json` prints `{"hooks": [...]}`, and each hook has
  `"pending": {"count": n, "oldest": "<RFC 3339>"}`, with `oldest` left out when
  `count` is 0. Status reads only; it takes no lease and changes no hook state.
- **`rig hooks retry <hook>`** releases every event parked for that hook so the
  runner tries them again, with fresh attempts. It prints
  `<hook>: released <n> parked events`.
- **`rig hooks skip <hook> <event>`** drops one parked event for good: that hook
  never receives it, and the task's later events follow. **Stop the hook's
  runner first.** `skip` refuses while a live runner holds the hook's lease,
  because the runner would undo it. It first watches an old lease of another
  machine, as [the runner](#the-runner) does. With no saved place it starts from where
  the hook's `from` says, so a `from: now` hook never replays history. An
  unknown hook, or an inline hook, exits 1, as `retry` does.
- **`rig hooks init <hook>`** saves a `from: now` hook's place at the current
  tips, so every event written after it is delivered. It prints
  `<hook>: cursor set at the current tips` and exits 0. Run it when you add the
  hook, before the events you want delivered. It exits 1, and changes nothing,
  when the hook already has a place (`<hook> already has a cursor; it delivers
  from there`), when it is `from: start` (it needs no init), and for an unknown
  or inline hook. `--json` prints the result as one object. It takes no lease
  and runs no program.

## rig events

```
rig events [--cursor <name> | --cursor-file <file> | --since <file>] [--from-start] [--follow] [--json] [--repo <dir>]
```

Prints events across all tasks, plus notes that belong to no task. A "cursor
flag" is `--cursor`, `--cursor-file` or `--since`.

- **Output.** One line per event: time, task slug (`-` for a repository note),
  kind and actor. With `--json`, one object per line, in the payload shape
  above: `{"format": 1, "event": ..., "task": ...}`, with no `effective`. The
  `task` is the task as recorded right after that event.
- **Where it starts.**

  | invocation | starts at | prints | writes |
  |---|---|---|---|
  | no cursor flag, no `--follow`, no `--from-start` | n/a | the last 20 events in global time order (all if fewer) | nothing |
  | no cursor flag, `--from-start` | the beginning | every event | nothing |
  | no cursor flag, `--follow` | the current end of every log | new events per scan | nothing |
  | `--cursor <name>`, cursor saved | the saved cursor | events after it | the cursor after every scan |
  | `--cursor <name>`, none saved | the current end, or the beginning with `--from-start` | as `--cursor-file` with a missing file | the cursor after every scan |
  | `--cursor-file`, `--since` | as below | as below | as below |
- **Named cursors.** `--cursor <name>` keeps the cursor in
  `<git common dir>/rig/cursors/<name>`, in the same opaque format as
  `--cursor-file`; the folder is created when missing. All worktrees of a
  repository share it, and `--repo` selects the repository. A name matches
  `^[a-z0-9][a-z0-9-]{0,39}$`. There is no default name: a shared default
  would let one consumer consume another's events. Any two cursor flags
  together, or a name that does not match, exit 2 with code `usage` and write
  nothing.
- **The cursor file.** `--cursor-file <file>` reads the cursor if the file
  exists, and rewrites it after every scan. A missing file starts at the
  current end (or at the beginning with `--from-start`). `--since <file>`
  reads a cursor but never writes it. The cursor is a file because one for
  thousands of tasks is too long for a command line. Its format is opaque: do
  not edit it.
- **`--follow`.** Scans every second until interrupted, so an event written
  while you were busy is seen on the next scan.
- **Held logs.** If a task's log has lines this rig cannot read (written by a
  newer rig), the feed does not advance past that task and prints
  `rig events: <task> held: <n> unreadable lines in its log` on standard error,
  once when the log becomes held. A held log stays held until it can be read:
  after you upgrade, the events are delivered and
  `rig events: <task> no longer held` is printed once. They are never skipped
  silently. `rig hooks deliver` warns the same way, once for each hook. A rig
  that does not know the `usage` event holds a log with one back in this way,
  so upgrade every reader before you record usage
  ([upgrade order](design.md#token-usage)).
- **Order.** Every scan prints in global time order, compared as instants. Each
  task's events keep their write order. Equal times go to the log whose ref
  sorts first in byte order.
- **Delivery.** At least once across a crash between printing and saving. Use
  the event `id` to deduplicate.

## `--once`: make a write safe to repeat

A queued hook can run twice for one event, and a hook that writes back with
`rig` would then write twice. `--once <k>` makes the write happen once:

```
rig note add "$RIG_HOOK_TASK" --kind note --text "preview up" --once preview-1
```

The first run writes the event and stamps it with the key `<k>`. A later run
with the same key for the same task writes nothing and succeeds. It prints
`repeat: --once <k> already recorded`, or with `--json`
`{"repeat":true,"once":"<k>"}`. The key marks that a command **finished**, not
that it started: a command that failed part-way is not stamped, so running it
again finishes the job. A `rig tracker report` that sent only one of its two
parts (status and comment) is not stamped, and `rig task link` is one stamped
write.

Keys are per task for every command except `rig task new`, which checks the key
across every task in the repository: the same key on two different `task new`
calls is a repeat. The key of `rig task new` counts only for `rig task new`, so
the same key on a later command for that task is not a repeat. A key must not be
empty or contain control characters.

- **Commands that take it:** `rig task new`, `edit`, `parent`, `link`, `unlink`,
  `move`, `set`, `count` and `usage` (only a run that wrote records the key);
  `rig finding add` and `set`; `rig note add`; and
  `rig tracker report`. `rig tracker pull`, `push` and `refresh` do not.
- **Inside a hook,** with no `--once`, rig makes a key from the hook's name, the
  event id, the command and its arguments, so a hook that runs twice for one
  event repeats its writes as no-ops. Pass `--once` to choose your own key.
- **Reports are at least once.** The runner delivers at least once, so a
  `rig tracker report` made from a queued hook can still send twice if a crash
  falls after the send and before the stamp. The tracker may see a duplicate
  comment; nothing is lost.

## Known limits

- **`rig tracker` commands run no inline hooks.** Every `rig tracker` command,
  including single-task `report` and `push`, opens the store without hooks, so
  no inline hook fires for the events it writes. `pull`, `refresh`, `report` and
  `push` can write to many tasks in one run, and a 1-second hook would turn a
  500-task sync into minutes. The `tracker-sync`, `tracker-report` and
  `tracker-push` events are seen by `rig events` and by queued hooks.
- **A state change that writes nothing fires nothing.** When a commit lands on a
  task bound to a sha, the task is read as back in `implementing` and nothing is
  written. No hook sees it.
- **Inline hooks are best-effort.** A failed or timed-out inline hook is
  reported once and not retried. Use a queued hook for delivery that retries.
- **Queued hooks need a runner you start.** Nothing is delivered while none is
  running (see [The runner](#the-runner)).
- **No hook can change a command's exit code.**
