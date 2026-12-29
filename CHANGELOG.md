# Changelog

All notable changes to rig are recorded in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.6.0] - 2026-12-29

### Added

- After a write to a repository's task store, rig records the repository in a small file under `~/.rig/repos`; the file stays on the machine and deleting it is safe.

### Changed

- `rig next` reads the store and the branch heads once each, so it is much faster on a repository with many open tasks; its output is unchanged.

## [1.5.0] - 2026-12-29

### Before you upgrade

- **Upgrade every reader before you record usage.** A rig that does not know the `usage` event counts it as unreadable and refuses every gated move on that task with "upgrade rig", `rig events` and queued hooks hold that log back, and an older rig-hq stops showing workflow checks for it. Upgrade rig-hq and run `rig-hq admin reproject` first, then every rig that shares the task logs, CI included, and only then record usage. Nothing records usage by itself, so upgrading rig alone is safe.
- **The hook selector `kind:usage`:** an older rig refuses a whole workflow file that names it, so add it only after every rig that loads the file, CI included, is upgraded.

### Added

- `rig task usage <task> --source <name> --model <id> --session <id> --input <n> --output <n>` records the tokens a task has used so far, with `--agent`, `--agent-type`, `--cache-read`, `--cache-write`, `--cache-write-5m`, `--cache-write-1h` and `--reasoning` when known. A later call with the same source, session, agent and model replaces the record; the same values write nothing. `--input` excludes cached tokens (subtract them first for a harness that counts them inside, such as Codex), and a writer of totals must put each request's tokens in exactly one record. `--once` records its key only when the run wrote. It needs no claim and no gate or budget reads it. `rig features` lists `usage`, and hooks can select `kind:usage`.
- `rig task show` has a `Usage` section in text and Markdown, one row for each model and a total, with `-` for a count no record reported. Task JSON gains `usage`, the records, when there are any.
- `rig finding set` takes `--sha`, the commit claimed to fix the finding, and `--reason`. A later call adds to them. `finding list` and `task show --findings` show them with who closed the finding and who added to it, and `--json` gains `resolution`. It is a record: no gate reads it and a bare close still works. `rig features` lists `finding-resolution`. An older rig reading the same log can show a finding as closed after it was reopened, when the addition sorts after the reopen.
- `rig eval stats` shows, for each eval stage, how many commits it rejected and which other stages had already passed them. It takes `--since`, `--ignore <verdict>` and `--json`, and `rig features` lists `eval-stats`. See [docs/workflows.md](docs/workflows.md#what-each-stage-catches).
- `rig task situation` gains `head.worktree`, the path of the worktree that has the task's branch checked out (`""` when there is none).
- Each eval's deciding record in `rig task situation` gains `spec`, `run` and `evidence`, each when it was recorded.

## [1.4.0] - 2026-12-24

### Before you upgrade

- **The new workflow keys `specField` and `criteriaField`** are optional: a workflow file without them works as before. rig 1.3.0 and older refuse the whole file that has either key, so upgrade every machine, CI included, that reads the file before you add one. `rig features` lists `eval-requirements` where they work.

### Added

- A workflow stage can require more of the record that decides it: `specField` names a task field its `--spec` must equal, and `criteriaField` a list field holding exactly its `--criterion` IDs, each passing. See [docs/workflows.md](docs/workflows.md#requiring-the-spec-revision-and-the-criteria).
- `rig task situation --json` gains `reason` on every failing stage, and `details` when one of these two checks fails. The `evals` gate's `evidence` entries gain the same `details`.
- `rig workflow explain` names the fields a stage requires.
- [docs/workflows.md](docs/workflows.md#checking-the-report-behind-a-record) shows how a `command` gate can check the report behind a record, with an example verifier.

## [1.3.0] - 2026-12-24

### Before you upgrade

- **Several list items in one `--field`:** `--field tags=a,b` now stores one item, `a,b`. Repeat `--field` or pass a JSON array.
- **A `repos` section in `~/.rig/config.json` that differs from `origin` only in upper and lower case** is now used. Check it: a mistake in it stops rig.
- **Scripts that run `rig task new`:** a slug that already names a task, or that starts with `-`, is refused (exit 2). For a task that may exist, look for it first, or give the same `--once` key on every run.
- **An `origin` address with an `@` after its host or a `?` in its path** has no repo key. A `repos` section named after it stops every command that reads the config until you correct the address (in one with `://`, write the `@` as `%40`), which can bring the section back into use, or delete that section by hand. While the address stays as it is, a GitHub or GitLab tracker needs `tracker.url`, and `tracker.project` where that is not set.
- **`rig push` with a name or token in an http or https address of `origin`** no longer shows why a push failed; run `git push` for that. It also refuses a `remotes.origin` group, an address with a line break, and a missing or address-less `origin`.
- **`rig task start` in a bare repository where no worktree has the default branch checked out** now exits 1. Add one with `git worktree add <dir> <branch>`.

### Added

- `rig pr wait --commit <rev> --workflow <file or name>` finds the CI run of a commit, waits up to three minutes for it to appear, then waits for it as `--run <id>` does. `--event` and `--branch` narrow the match. GitHub needs `--workflow`; GitLab finds the pipeline by commit and takes none. `rig features` lists it as `wait-commit`.

### Changed

- A plain value of a `list` or `paths` field is now one item, commas included, in `rig task new`, `task set`, `task edit` and `finding add`; `--field acceptance="Returns 200, not 500"` used to be stored as two. For several, repeat `--field` or pass a JSON array (`--field 'tags=["a","b"]'`). `tasks` fields still split at commas, stored values are not touched, and a script passing `a,b` now stores one item. `rig finding add` keeps every value of a repeated list field, not only the last, and `rig task edit` shows a list of several items as a JSON array.
- `rig tracker report` lets the newest change win; it never sent the status it had reported last a second time, even after the task had moved away and back. Now it reads the issue: another status there is overwritten if the task has moved since that report. If the task has not moved, the issue changed last: the report is skipped, rig says what the tracker shows, and `--json` gains `trackerStatus`. A status rig cannot read is then not sent, with a warning. When a moved task's issue already shows the status, rig records a `tracker-report` event with equal `from` and `to`, which queued hooks and `rig events` see.
- `rig task new` refuses, with exit 2, a slug that already names a task (its slug, short id, full id or issue key, closed tasks included); it used to make a second task by that name. A slug rig makes from an issue gets `-2`, `-3` and so on instead.
- `rig task new` refuses a slug that starts with `-`, which a hook's program could read as an option.
- `rig task new`, `task set`, `task edit` and `finding add` warn on stderr when a plain value of a `paths` field holds a comma and matches no tracked file, and `rig task edit` when several lines typed into a `paths` section become one item. The value is stored as given and the exit code does not change.
- The release workflow pins the actions that run beside the signing key to full commit ids, not tags that can move.

### Fixed

- The `--once` key given to `rig task new` no longer counts for later commands on that task: `rig task move` with the same key reported a repeat and did not move it.
- A task ref with no `log.jsonl` no longer makes every read and write of every task fail. It is left out, with one line on stderr that names it.
- A task log whose `created` line rig cannot read no longer drops the task without a word, which also let a second task be made for its issue. It is named on stderr, and linking an issue it may hold is refused (exit 2).
- One corrupt git object behind one task log no longer stops every rig command that reads the tasks. That task is left out and its ref is named on stderr. Nothing in its log can be read, so rig cannot refuse a second link to its issue, and `rig task new --once` does not see the task.
- Task logs that together pass 64 MiB no longer make every command that reads the store fail.
- A relative program such as `./scripts/h.sh` is now looked up in the folder it starts in, not the folder rig runs in.
- A hook or other program that exited in time, but left something holding its output open past its timeout, is no longer reported as timed out, and a hook no longer runs again for it. Its exit status decides.
- Closing the terminal no longer leaves a `rig hooks deliver` hook program running while the next runner starts the same event again: SIGHUP now stops the run as an interrupt does. A runner started with `nohup` keeps running.
- A host and a devcontainer that share a repository no longer both deliver one queued event. A lease names its machine, and another machine's lease is taken over only once its heartbeat is over 2 minutes old and then stays unchanged for 45 seconds, so a dead runner there takes about 3 minutes to replace. Both machines need this version.
- After a workflow rename, rig no longer says that queued hooks will deliver a write to an older task. It says that the hook does not, and why, and the runner reports how many events it passed over.
- The example review loop in docs/workflows.md let a task at its round cap return to `implementing` uncounted. Every move back now counts a round. A copy of the old example keeps the old moves.
- `rig workflow validate` now warns on stderr about a move that enters a sha-bound state without recording a sha, after which the task could drop out of it with no hint why. The exit code does not change.
- A workflow with a state that only a new commit reaches is no longer refused as unreachable.
- `rig task move` no longer drops a `--sha`, `--pr` or `--reason` that the move does not take without saying so: stderr names each one.
- `rig task move` recorded a short `--sha` as typed, so the task could leave a commit-bound state at once. It now records the full id when git, or else the ids already recorded on the task, give one commit that starts with it. Any other text, such as a branch or tag name, is recorded as given, with a warning.
- The `shaIs` gate now accepts the full id of a commit that an older rig recorded short or in upper case.
- `rig task move` warns when a short `--sha` fits more than one commit and it takes the one already recorded on the task, and names the full id.
- `rig note add ""`, as from an unset shell variable, wrote a repository note; it now exits 2 and writes nothing.
- A `rig tracker push` followed by a refresh no longer overwrites fields that push never sent, such as priority or labels. A mapped field the task had a value for and push did not send now stays with the task, so `rig task set` can change it. A task pushed by an older rig keeps its old owned list; `rig tracker refresh --dry-run` shows what a refresh would replace.
- Text pushed to Jira Server or Data Center came back with backslashes before `*`, `_`, `{` and `[`, a `{color:red}` typed as plain text was lost, and `rig tracker refresh` wrote the result into the task. Such text now comes back as it was sent, except that a name with double underscores, such as `__init__.py`, comes back changed (on Jira Cloud too), and bold text that ends in a backslash, such as `**C:\dir\**`, loses its bold. Backslashes stay in code, and otherwise only in a paragraph, heading, list item or quote that would mean something else in Markdown without them, and there all of them stay. Elsewhere one you typed yourself before such a character is dropped too: `C:\temp\*.txt` comes back as `C:\temp*.txt`. The first refresh of a task that holds such backslashes may rewrite it once.
- `rig tracker push` sent each run of white space in an acceptance criterion as one space. It now keeps white space, on Jira Cloud too; only a line break, with the white space around it, becomes one space, and a tab or other white space beside a `*` or `_` is sent as a space.
- `rig tracker push` accepts a task's own type named in `tracker.push.types` or `tracker.push.levels`, in any letter case, and refuses any other. The task may take the tracker's spelling of it.
- `rig task link` replaced a task's title and body with the issue's without a word. It now prints a line on stderr for each replaced field, and `--json` gains `replaced` with the old values.
- `rig tracker refresh` ignored a parent added or changed on the issue after the link. It now gives a task with no parent the issue's current one, unless you cleared it, and records the parent the tracker showed. It never moves a task's parent, but warns when the issue is under another, or under none after the tracker once showed it under that one. It says to run `rig tracker push` for an issue push has not attached yet, and "not checked" when it cannot tell; if the old Jira parent could not be read, that warning ends with the parent the issue is under now. A resumed push no longer moves a GitLab issue out of an epic in a higher-level group.
- A failed GitLab lookup no longer makes `rig tracker refresh` report an epic as `gone`: the task is an `error` and the exit code is 2.
- A wrong `tracker.url` path for Jira, or a GitLab network error that happened to contain 404, no longer makes `rig tracker refresh` report tasks as `gone` with exit 0. Only an answer that says the issue does not exist means that; anything else is an `error` and exit 2. A missing or inaccessible GitLab project is an `error` too.
- `rig task finish` with a detached main checkout and no default branch merged onto no branch and deleted the task branch. It now exits 1 and changes nothing.
- `rig task finish` exited 2 after merging a task branch that had been pushed and then committed to again. It now deletes the local branch and exits 0.
- `rig task start` and `finish` now work in a bare repository with linked worktrees, also with `safe.bareRepository=explicit`: the worktree on the default branch serves as the main checkout. `start` used to make the new worktree inside the bare directory, and `finish` stopped with exit 2.
- A `repos` section of `~/.rig/config.json` whose name differs from the `origin` address only in upper and lower case was ignored, `push.prefixes` included. It is now used when no section matches exactly, so an unknown key or a bad value in it now stops rig with an error naming the file, the section and the key, and must be fixed after upgrading. `rig config unset --repo` leaves a section it empties as `{}` while another differs from it only in case.
- `rig init --template` told you to add a `repos` section also when `~/.rig/config.json` already had one for the repository. Added under the same name, it replaced that section without a warning, `push.prefixes` and tracker included. The hint now names the section in use and says to set `workflow` in it.
- A config key written twice, flat (`"tracker.kind"`) and nested, read as either value at random. The nested one now wins, `rig config list` warns, and `set` and `unset` clean up both.
- `rig login jira --store file` said "Logged in" while rig went on using an older keychain token for the account. It now removes that keychain entry once the new token is checked and stored, and exits 2 if that entry cannot be removed.
- Nothing that happens to the standard error of `rig hooks deliver`, such as a paused terminal, stops its heartbeats, holds a lock or keeps it from ending on a signal, and a reader that goes away ends the run cleanly. Before, the same event could run a second time.
- `rig push` says why it failed: it printed only git's last line, often just advice, which could hold a token. A failed push prints the reason git or a hook gave, without a server's empty lines. When an address of `origin` holds a user name (except `git`, and except any name in an ssh address), a password or a query, rig prints a fixed message instead and says to run `git push` for the reason. So **with a name or token in an http address you no longer see the reason from rig**, and a valid address with an `@` in its path, a local path included, gets the fixed message too.
- `rig push` exits 2, saying which, when there is no remote called `origin` or it has no URL, also where git would have taken the name for a folder or a rewrite rule and pushed there (an `origin` with no URL but a rewrite rule for that word is still pushed). It does the same for an address with a line break, and for a group of remotes also called `origin` (`remotes.origin`), to which newer versions of git push instead. An `origin` set only in your own git config counts; one set up only through `remote.origin.vcs` is refused although `git push` works.
- `rig push` turns git's tracing (`GIT_TRACE` and the like) off, also to a file. For a trace, run `git push`.
- rig's messages about `~/.rig/config.json`, and those of `rig login`, `rig logout` and the tracker, no longer print a user name, password, token or query from the address of `origin`. An address with an `@` after its host, or a `?` in what would be its key, has no repo key, also when it works (an `@` in its path): so no `--repo` section and no Jira login of its own. A section under the old name stops every command that reads the config until you correct the address or delete the section by hand, and a GitHub or GitLab tracker with such an address needs `tracker.url`, and `tracker.project` where that is not set. `rig login` and `rig logout` for GitHub and GitLab take no host from it: they use `forge.host` where it fits the service, or else github.com or gitlab.com. Usual https and ssh addresses keep their key.

## [1.2.2] - 2026-12-22

### Fixed

- `rig pr wait` on a GitHub pull request no longer prints `CI green` while more checks are coming: it needs two matching looks ten seconds apart with no check pending, so a green result takes about 10 s longer. Keep `CI_WAIT_TIMEOUT` well above 10 seconds, for example 30, or a green pull request times out.

## [1.2.1] - 2026-12-22

### Fixed

- `rig pr wait` on a gh without `gh pr checks --json` (such as Ubuntu's 2.46) reports red CI with exit 1 and the failed checks, instead of exiting 2 with gh's help text.
- `rig pr wait` on a pull request with no checks yet waits up to three minutes for them to appear, instead of exiting 2 at once.
- `rig pr wait` on a pull request with a cancelled check and no failed one reports red CI with exit 1, instead of `CI green`.

## [1.2.0] - 2026-12-08

### Added

- `rig features [--json]` lists what this rig can do by name: `budgets`, `claims`, `error-codes`, `evals`, `head-awareness`, `situation`.
- Every `--json` failure prints one document, `{"error": {"code", "message", "task", "gates", "details"}}`, with a stable `code`; the exit code and stderr are unchanged. The codes are in [docs/json-errors.md](docs/json-errors.md).
- `rig eval add <task> --stage <s> --verdict <v> --sha <sha>` records an evaluator's verdict bound to a commit, and `rig eval list <task> [--stage <s>]` lists the records with their staleness.
- `rig task claim <task> [--pid <n>] [--session <id>] [--expect <claim id>]`, `rig task claim release` and `rig task claim take-over` give a session a claim on a task. The holder comes from `--pid` or `RIG_CLAIM_PID` and `--session` or `RIG_CLAIM_SESSION`. A claim never expires with time.
- `rig task move --claim <id>` carries a claim into a move, and `--release-on-refusal` releases it when the move is refused.
- `rig task spend <task> <counter> --reason <text> [--claim <id>]` spends one unit of a counter's budget.
- `rig task situation <task> [--pid <n>] [--session <id>] [--offline]` reports a task's state, head, evals, blocking findings, claim, budgets and pull request in one read.
- `--sha <sha>` on `rig finding add` and `rig note add` records the commit; `rig finding list` and `rig note list` mark an item stale (`stale`, `staleReason` in `--json`) when it is not at the branch head.
- Workflow key `evals` declares evaluation stages (`actors`, `verdicts`, `pass`, `fenced`, `criteria`, `failSkips`), and the `evals` gate asks for a passing record at the head.
- Workflow gate `claim` passes only for the task's current claim.
- Workflow key `budgets` caps a counter; a move or `rig task count` past the cap is refused `cap-reached`.
- `rig events --cursor <name>` keeps a named cursor, so a later run prints only the events since the last one.

### Changed

- Plain `rig events`, with no cursor flag, `--follow` or `--from-start`, now prints the last 20 events; it printed nothing.
- `rig events` prints events in global time order, compared as instants; each task's events keep their write order, and equal times go to the log whose ref sorts first in byte order.

Apart from the two changes above, nothing existing changed meaning: every addition is a new command, flag, key or JSON field.

## [1.1.0] - 2026-12-03

### Added

- `rig workflow show --tree` prints the workflow as an indented tree and `--graph` as a box-drawing graph. Each is exclusive with `--json` and with the other (exit 2) (#154, #155).
- `rig workflow validate` now says where each problem is and what was probably meant: text output adds `(line N, column M)` and `did you mean "x"?`, and `--json` problems gain `line`, `column` and `suggestion` (omitted when they do not apply). A file that does not parse is still exit 2.
- The workflow JSON Schema is published at `schema/workflow.schema.json` (`https://raw.githubusercontent.com/AindriuB/rig/main/schema/workflow.schema.json`), and a workflow file may carry a top-level `"$schema"` key, which rig accepts and ignores.
- `rig task graph [--format text|mermaid|dot] [--all]` prints the tasks' `depends` links as a graph and flags missing dependencies and cycles (exit 1).
- `rig clean` previews, and with `--apply` removes, stale task worktrees, their branches, stale worktree metadata and build folders, only when every guard passes, and reports the space freed. It deletes a branch only on proof that it landed (git ancestry, or with `--online` a merged forge PR) or with `--dropped`. See [docs/design.md](docs/design.md).
- `rig task landed <task> [--sha <sha>] [--online] [--json]` exits 0 when the task's commit is on the default branch, 1 when it is not and 2 on an error. It works as a `command` gate on the merged transition (offline it refuses squash merges; use `--online` for those).
- `clean.buildDirs` and `clean.disposable` config keys name the build folders and ignored paths `rig clean` may remove. They are read only from the global config.

### Fixed

- A `rig tracker push` resume no longer replaces an existing `tracker-sync` snapshot, so a later refresh still compares against the values the task was last synced with. It writes one from its last read only when the link has none and the read has a revision.
- A resume writes its parent record only while the attach is still pending, checked under the lock, so a link changed during the push is refused instead of overwritten.
- A GitHub issue whose parent is in another repository resumes as `wrong-parent` and is not moved.

## [1.0.1] - 2026-11-30

### Fixed

- Jira no longer refuses (HTTP 400) a description where inline code sits inside emphasis, bold or strikethrough, for example after a bare `*` in `O(n*m)`: code text now keeps only its code mark and any link.
- A failed Jira request now shows Jira's own error messages and field errors, with control characters dropped and capped at 300 bytes, instead of a bare HTTP status.

## [1.0.0] - 2026-11-30

### Added

- The 1.0 compatibility promise: [docs/release.md](docs/release.md#compatibility) lists what stays stable within a major version and what a major, minor and patch release may change.

### Changed

- **Breaking:** a tracker is now on only where a repository opts in. A `tracker.kind` at the top level of the global config, or in `.claude/rig.json`, no longer turns a tracker on: the tracker commands exit 2 as with no tracker, and rig prints the command to run. Migrate by running `rig config set tracker.kind <kind> --repo` (or `--local`) in each repository that used the global kind. `rig tracker status` now prints `kind: <kind> (<scope>)`, the scope the kind came from, and `rig tracker status --json` gains a `kindScope` field with the same value.
- `rig pr wait` now waits up to 3600 seconds by default (was 1800).

### Fixed

- `rig hooks deliver` no longer runs a hook's program after another runner has taken over its lease: it checks the lease before each try and writes nothing for a lost one.
- `rig hooks deliver --follow` with no queued hooks now waits until interrupted instead of returning.

## [0.10.0] - 2026-11-29

### Added

- `rig task drop <task> --reason <text>` ends a task that will not be merged by moving it to the workflow's drop state, as `rig task move` does. A workflow marks one final state `"drop": true`; with none, the command exits 1 and writes nothing.
- `rig workflow explain [<file>]` says in plain words what a workflow's states, moves, gates and hooks do. `rig workflow try [<file>]` walks every move on a scratch task in memory and exits 1 when a move cannot be taken, a state is not reached or a state has no way out. `rig workflow diff <file>` exits 1 when a new workflow file would strand a task in flight.
- `rig init --template minimal|pr-gated|kit-loop [--out <file>] [--force] [--json]` writes a starter workflow file, `.rig/workflow.json` by default, checks it and prints how to point rig at it. It exits 1 when the file exists without `--force`, and 2 for a missing or unknown template or a file that fails the check.
- `rig tracker report --if-linked` exits 0 and sends nothing when the task has no tracker link or no tracker is configured; `--json` prints `skipReason`. A hook with `"when": "linked"` fires only for a task linked to a tracker issue.
- `rig hooks init <hook> [--json]` saves a `from: now` hook's cursor at the current tips, so events written after it are delivered. It exits 1 and writes nothing when the hook already has a cursor, is `from: start`, or is unknown or inline.
- `rig hooks deliver --json` (one-shot only) prints `{"parked":[…],"skipped":[…]}`. With `--follow` it exits 2.
- `rig hooks status` shows each hook's pending events, as `<n> pending (oldest <time>)` in text and `"pending": {"count", "oldest"}` in `--json`.
- The first `rig hooks deliver` pass on a `from: now` hook with no cursor warns once when earlier matching events will not be delivered.

### Changed

- The text output of `rig next`, `rig status`, and the `rig task` and `rig finding` commands names a task by its slug first, as `<slug> (<short>)`, and a finding by its title, as `<title> (<f-short>)`, with the full summary on the next line when the title is cut. `--json` and markdown output are unchanged.
- `rig task start <task>` takes any task the store knows, by ULID, short id or slug. A store task starts on `task/<slug>` when it has a `<slug>.md` task file, else on the branch it records. A store task with no task file uses its `owns` field, and exits 1 when it has neither.
- `rig push <task|branch>` resolves a store task by ULID, short id or slug, and a task file named exactly `<task>.md` to `task/<task>`, before the old prefix lookup. A slug two store tasks share, with no such task file, exits 2.
- A one-shot `rig hooks deliver` exits 1 when it parked or skipped an event (it exited 0). An exit 2 still wins.
- `rig hooks deliver` runs each queued hook in its own worker, so a failing hook no longer holds the others back. A one-shot run exits with the highest worker's exit code.
- An event past a queued hook's `maxDepth`, or one whose selector fails, is skipped instead of parked: the runner prints `rig hooks deliver: <hook>: skipped <event> of <task>: <reason>` and goes on with the task's later events.
- `rig tracker push` resumes a parent attach that failed on an earlier push instead of listing the task `skipped`. The child is listed `created-not-attached`, and the next push lists it `verified`, `attached`, `attach-failed`, `not-verified` or `wrong-parent` without creating a second issue; the last three exit 2.
- The `basic` workflow preset gains a final `dropped` state that needs a reason, and `rig next` leaves drop states out when it works out how near a task is to done.

### Fixed

- `rig hooks skip` on a hook with no saved cursor starts where the hook's `from` says, so skipping on a `from: now` hook no longer replays earlier history.
- `rig hooks deliver` saves its cursor per log, so it no longer undoes a `rig hooks skip`.
- A `from: now` hook with parked events and no saved cursor starts before its earliest parked event, so changing `from` from `start` to `now` after a park no longer loses the parked event.
- `rig hooks status` shows a hook with parked events but no saved cursor as started.

## [0.9.0] - 2026-11-28

### Added

- `rig help <group>` lists that group's subcommands, and `rig help --all` prints the full help text.

### Changed

- rig needs Go 1.27 or later to build (was 1.24). Go 1.21 and later download the newer toolchain for `go install` unless `GOTOOLCHAIN=local` is set.
- `rig task finish --sha` takes only a full commit id (40 or 64 lowercase hex), compared with the branch tip as text. `--sha HEAD`, a branch name or a short id now exits 2 naming the rule.
- `rig help` lists the command groups instead of the full text. A group command run bare or with an unknown subcommand prints its group's help.
- `rig hooks deliver` delivers the other hooks past one hook's lease, state or feed error. A one-shot run exits 2 after the pass when any hook failed; `--follow` logs each failure once and keeps looping. A failed park or cursor save is fatal: the runner releases its leases and exits 2. A runner whose lease is taken over stops before the hook's next program and writes no state for it.
- Releases are built with the latest Go 1.27 patch, and the signed assets are verified before the GitHub release is created.

### Fixed

- `rig hooks status` and the no-runner warning no longer suggest that a hook that has not started will have its events delivered.
- A hook state file whose cursor has an unknown format is refused instead of crashing the runner.
- A repeated `rig task new --from <key> --once <k>` prints the repeat line, not the existing task.
- `rig task link` on a task already linked to the same issue keeps the link's stored owned list, so a later `rig tracker refresh` no longer writes another sync.
- A feed started without a cursor walks each log's history in batches.

## [0.8.0] - 2026-11-28

### Added

- Queued hooks (`"mode": "queued"`) are delivered, and `from` and `maxDepth` are acted on. `rig hooks deliver [--follow]` is the runner: it delivers at least once, in order within a task, keeps one cursor per hook, makes 5 attempts in all (waiting 1, 2, 4 and 8 seconds between them) and then parks the event. rig never starts the runner; `docs/hooks.md` has a launchd plist and a systemd unit. A write a queued hook matches warns when no runner is alive.
- `rig hooks status [--json]`, `rig hooks retry <hook>` and `rig hooks skip <hook> <event>` show a hook's runner and parked events, release them for another try, or drop one. `skip` refuses while a live runner holds the hook.
- `--once <k>` on the write commands (`rig task new|edit|parent|link|unlink|move|set|count`, `rig finding add|set`, `rig note add`, `rig tracker report`) makes a write happen once per key and reports a repeat. Inside a hook the key is made from the hook, event and command by default.
- `RIG_HOOK_DEPTH` is set for every hook. A write whose cause event is not in the log, as across repositories, takes its depth from it.

### Changed

- A queued hook with no `maxDepth` is uncapped.
- `rig events` holds a log it cannot read until it can be read, and warns once when it is held and once when it is released. A `--cursor-file` saved by 0.7.0 may already record such a log at its tip; delete the cursor file once after upgrading so the log is re-read and reported.

## [0.7.0] - 2026-11-27

### Added

- Hooks have a `name`, a per-hook `timeout` (up to 30 seconds), `env` and a `mode`. Selectors are `transition`, `enter:<state>`, `leave:<state>`, `final`, `kind:<kind>` and `kind:*`, and `on` may be a list. `queued` mode and the `from` and `maxDepth` keys are accepted but not acted on yet. A hook without a name is called `hook-<n>` with a warning.
- Hooks run for every event a single-task write produces, not only the first event of `rig task move`. Their payload is `{"format":1,"event","task","effective"}`. No `rig tracker` command runs inline hooks, including single-task `report` and `push`; `rig events` sees their events.
- Hooks run as `RIG_ACTOR=hook:<name>`, with `RIG_HOOK_NAME`, `RIG_HOOK_EVENT` and `RIG_HOOK_TASK`. A write a hook makes records a `cause` with a depth read from the log, and a write at depth 3 runs no inline hooks. A hook that times out gets SIGTERM and 5 seconds before it is killed (Unix).
- `rig events [--since <file> | --cursor-file <file>] [--from-start] [--follow] [--json]` lists events across all tasks and repository notes, from a cursor.
- `rig hooks start [--json] [--] <cmd> [args...]` starts long work that outlives its hook, without the `RIG_HOOK_*` variables.
- `docs/hooks.md`: the hook reference, with recipes.

### Changed

- Hooks now get an allowlisted environment instead of rig's whole environment. `PATH`, `HOME`, locale, proxy, desktop-session and tool-config variables and `RIG_WORKFLOW` pass; `GH_TOKEN`, `RIG_*_TOKEN`, cloud credentials and `SSH_AUTH_SOCK` do not. A hook that relied on one lists it, for example `{ "on": "enter:pr_open", "env": ["GH_TOKEN"], "run": ["pr-comment", "{short}"] }`. `command` gates and `exec` tracker programs are unchanged.

## [0.6.0] - 2026-11-26

Tracker create and push have been tested against fakes only. A live check against GitHub, GitLab and Jira Cloud is planned for 0.7.0.

### Added

- `rig tracker push` creates issues in the linked tracker for tasks that have none, and sub-issues under a parent. It works with Jira, GitHub, GitLab and `exec` trackers. A retry does not create a duplicate: each attempt is recorded as an intent event and the issue carries a marker label `rig/<repo>/<slug>-<8 hex>` that a retry searches for. A partial failure returns the created key and URL with the error. It writes a `tracker-push` event, which older versions skip. (#78, #80)
- The workflow file's `tracker` key gains `push` with `levels` and `types`, which choose the issue type for each task level. `rig workflow show` prints them, and validation names the path of a bad value. (#69)
- The tracker port gains `Create` and `IssueTypes`, with a contract test suite that adapters must pass. (#70)
- GitHub adapter creates issues and sub-issues, with labels and, when the organisation has them, issue types. (#71)
- Jira adapter creates issues on Cloud and on Server/Data Center, including a parent through `fields.parent` or an Epic Link field. (#73)
- GitLab adapter creates project work items with a parent, creating missing labels first, and group epics are keyed `epic-<iid>`. (#74, #76)
- The `exec` tracker protocol gains the ops `create` and `types`. A program that answers `unsupported` keeps working, and the protocol version stays 1. (#72)
- Release runbook and site: a rig-site rebuild is dispatched on release. (#68)
- Docs: `rig tracker push` in the README, `docs/design.md`, `docs/workflows.md` and `docs/phase-3.5.md`, and Mermaid diagrams for the release flow, the command map, task moves, the review loop and tracker links. (#81, #82, #83)

### Changed

- `rig` with no command or an unknown one prints an indented usage screen with one-line descriptions, at most 100 columns wide. `rig tracker` usage lists `push`. (#79)
- Pushing a task under a parent already on the tracker picks the issue type by one rule: the task's own type, else its own issue's type, else one level below the parent. Push refuses only when the parent's type is not a known level. (#80)
- The CI `go test` step runs with a 20 minute timeout on all three operating systems. (#77)

### Fixed

- GitHub create sends the body and acceptance checklist exactly, and returns the created parent. When attaching or re-reading fails after the issue was created, it returns the issue's key and link with the error. (#75, #80)
- The `exec` adapter reports `create` and `types` only when the program supports them, validates the key a create returns, and returns `ErrUnsupported` for `types` when the program has none. (#75)

## [0.5.0] - 2026-11-24

### Added

- `rig tracker report <task>` sends a linked task's progress to its issue: a status change from the workflow's `tracker.report.status`, then a comment from a fixed template (`--comment pr|state|summary`). Findings and notes are sent only with `--include`. `--dry-run` prints exactly what a real run would send, and a repeated report is skipped. It exits 1, sending nothing, when the state has no mapping or the tracker has no such transition. It writes a `tracker-report` event, which older versions skip. (#47, #48)
- `--actor <name>` (alias `--role`) on the commands that write the store (`task new`, `edit`, `move`, `set`, `count`, `parent`, `link`, `unlink`; `finding add`, `set`; `note add`; `tracker pull`, `refresh`). Precedence: the flag, then `$RIG_ACTOR`, then git `user.name`. An empty value, a control character, or `--actor` and `--role` with different values exits 2. (#45)
- `rig login jira --token` as the new name for `--pat`; `--pat` still works. (#48)

### Changed

- `--actor` also rejects invisible formatting characters (bidi overrides, zero-width characters, line and paragraph separators). (#46)
- `rig task finish` refuses with exit 1 and changes nothing when the main checkout has uncommitted changes to tracked files, or a merge, cherry-pick, revert, rebase, bisect or sequencer operation in progress. (#46, #48)
- `rig version` with an argument exits 2. (#48)
- In `rig tracker report`, a dry run honours trackers that cannot comment, and a status the tracker does not support is dropped before the skip check. (#48)

## [0.4.0] - 2026-11-24

### Added

- `rig tracker pull | refresh | show | status` link tasks to issues in an external tracker. (#38)
- Tracker adapters: GitHub issues through `gh` (#35), GitLab issues through `glab` (#36), Jira Cloud REST v3 and Server/Data Center REST v2 (#37), and `exec`, which runs a program of your own over a JSON protocol (#34).
- Config keys `tracker.command` (global only), `tracker.jira.api` and `tracker.jira.epicField`, and the `exec` tracker kind. A `tracker.url` from a committed or unverifiable `.rig/config.json` is dropped. (#27)
- An optional top-level `tracker` key in the workflow file (`intake.states`, `map`, `report.status`), and `parent`, `external` and `drift` in the task view. (#30)
- Task hierarchy and external links: `task new --from`, `task parent`, `task link`, `task unlink`, `task list --parent`, `--roots` and `--tree`, and `task show --children`. Fields owned by a tracker link cannot be changed with `task set` or `task edit`. (#28, #40)
- `--format text|markdown|json` (aliases `--json`, `--markdown`) on `task show`, `task list` and `context`, with a stable Markdown rendering. (#33)
- `rig task start <slug>` and `rig task finish <task> --sha <sha>` create and merge task worktrees under `worktrees.root`. (#42)
- `rig status` gains a store section (`STORE TASKS`, `STORE FINDINGS`) and a `store` field in `--json`. (#41)

### Changed

- `rig push <task-id>` finds the task file in the enclosing workspace repository when the code repository is a child clone. (#39)
- Token environment variables (`RIG_<X>_TOKEN`) are removed from the environment of the `gh`, `glab` and tracker programs rig runs. (#31, #35, #36)

### Fixed

- A task with no external link no longer gets an invalid branch such as `rig/` from a branch template containing `{key}`; the short id is used instead. (#29)

## [0.3.0] - 2026-11-23

### Added

- A generic task store kept in git refs under `refs/rig/tasks`, with findings and notes. (#9, #11)
- `rig task new | show | list | move | set | count | is | log | edit`. Moves are checked against the workflow's gates, and a refused move exits 1 with no event written. (#18)
- `rig finding add | list | set` and `rig note add | list`. (#17)
- `rig workflow show | validate`, and the built-in `basic` workflow. Workflow files define states, gates and hooks, and are chosen by `$RIG_WORKFLOW`, the `workflow` config key, or the preset. (#10, #13, #14)
- `rig next [--who] [--limit] [--json]` lists the tasks that can move, human first. (#15)
- `rig context <task> [--budget] [--json]` prints a task's brief within a size budget. (#16)
- `rig config get | set | unset | list` with `--global`, `--repo` and `--local` scopes, `--json` and `--show-origin`. Layered config reads global, repository, local and `.claude/rig.json` files. `pushPrefixes`, `push.prefixes`, `workflow` and `jira.token` cannot be set this way. (#8, #12)
- `rig login github | gitlab | jira | status` and `rig logout`. Jira tokens are kept in the OS keychain or a `0600` file and are never taken from the command line. (#7, #19)
- `docs/workflows.md` describes the workflow file format. (#22)

### Fixed

- `rig login jira` refuses a `tracker.url` from a tracked `.rig/config.json`, including a tracked `.RIG` directory, a gitlink, or a symlinked `.rig`, and exits 2 before any prompt. (#21, #23)
- `rig login github` and `gitlab` name the host before running `gh` or `glab auth login`, and use `forge.host` only when it fits the forced kind. (#21)

## [0.1.0] - 2026-11-20

### Added

- `rig push <task-id|branch> [--worktree <path>]` pushes one branch to `origin`. It refuses the default branch, tags, refspecs and force pushes, and pushes only branches whose prefix is in `pushPrefixes` (default `task`, `record`).
- `rig pr view`, `rig pr list`, `rig pr checks`, `rig pr open` and `rig pr wait` give GitHub and GitLab one output form, with `--json` and stable exit codes. They run `gh` or `glab` and use your existing login.
- `rig status [--json]` prints the handoff note, task files, worktrees and open pull requests.
- `rig version`.
- Optional `.claude/rig.json` with the keys `forge`, `host` and `pushPrefixes`.

[Unreleased]: https://github.com/AindriuB/rig/compare/v1.6.0...HEAD
[1.6.0]: https://github.com/AindriuB/rig/compare/v1.5.0...v1.6.0
[1.5.0]: https://github.com/AindriuB/rig/compare/v1.4.0...v1.5.0
[1.4.0]: https://github.com/AindriuB/rig/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/AindriuB/rig/compare/v1.2.2...v1.3.0
[1.2.2]: https://github.com/AindriuB/rig/compare/v1.2.1...v1.2.2
[1.2.1]: https://github.com/AindriuB/rig/compare/v1.2.0...v1.2.1
[1.2.0]: https://github.com/AindriuB/rig/compare/v1.1.0...v1.2.0
[1.1.0]: https://github.com/AindriuB/rig/compare/v1.0.1...v1.1.0
[1.0.1]: https://github.com/AindriuB/rig/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/AindriuB/rig/compare/v0.10.0...v1.0.0
[0.10.0]: https://github.com/AindriuB/rig/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/AindriuB/rig/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/AindriuB/rig/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/AindriuB/rig/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/AindriuB/rig/compare/v0.5.3...v0.6.0
[0.5.0]: https://github.com/AindriuB/rig/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/AindriuB/rig/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/AindriuB/rig/compare/v0.1.0...v0.3.0
[0.1.0]: https://github.com/AindriuB/rig/releases/tag/v0.1.0
