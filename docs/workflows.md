# Writing a workflow

A **workflow** tells rig what states a task moves through, which moves are
allowed, and what must be true before each move. rig has no lifecycle of its
own: the rules live in a JSON file you choose. This page is the reference for
that file. [phase-2.md](phase-2.md) explains why the store and workflows
exist; this page explains how to write one.

## Choosing the workflow rig uses

rig loads one workflow per command, from the first of these that is set:

1. `RIG_WORKFLOW`, a preset name or an absolute path to a file.
2. The `workflow` config key (a preset name or an absolute path). It is read
   only from the global file, `~/.rig/config.json`, and `rig config set`
   refuses it: you edit the file by hand.
3. The built-in preset `basic`.

A relative path is refused. rig never looks for a workflow inside a
repository, so cloning a repository never makes rig run its programs.

`rig workflow show` prints the workflow in effect and where it came from.
`--tree` prints the states as an indented tree from the initial state, with
each transition's guards in brackets, its counters in parentheses and the
program that runs in the right-hand column. A `↩` marks a state already shown
higher up. A state that only a new commit reaches is drawn, with its moves,
under the `on new commit` line. `--graph` prints a box-drawing graph of the same states, with the
guards under each state and the edges that cross the picture listed at the
end. The two flags and `--json` are mutually exclusive: giving more than one is
exit 2. This is the start of `--tree` on the `kit-loop` workflow:

```text
planned (start)                                          fanout
├─ intake                                                plan
│  └─ planned [owns set, spec set] ↩
└─ implementing [deps merged]                            review
   ├─ reviewed [no open findings]                        verify
   │  ├─ changes (rounds += 1)                           fanout
   │  │  └─ implementing [rounds < 4] ↩
   │  └─ verified [sha is head, takes sha]               record
…
```

and this is the start of `--graph`:

```text
    ● intake                                plan
    ⇅    ↓ owns set, spec set
    ● planned  (start)                      fanout
    │    deps merged
┌─┬▶● implementing ───────────────────────┐ review
│ │ │    no open findings                 │
│ │ ● reviewed ───────────────────────────┤ verify
│ │ │    sha is head, takes sha           │
…
```
`rig workflow validate [<file>]` checks a file, or the one in effect, and
reports any task that is in a state the workflow does not have. It exits 0 when
valid, 1 when invalid and 2 on an error. To see what a file does before you
use it, see [Checking a workflow](#checking-a-workflow) below.

Each problem names its JSON path and, where the file is known, the line and
column of the value, and a `did you mean` when a name is close to a valid one:

```text
workflow demo is invalid:
  transitions[0].to: state "dnoe" is not declared (line 6, column 44); did you mean "done"?
```

With `--json` each entry of `problems` has `path` and `message`, and gains
`line`, `column` (both 1-based) and `suggestion`; each is left out when it does
not apply. A file that does not parse at all is still exit 2, with the line and
column of the syntax error in the message.

A workflow file may start with a `"$schema"` key. rig accepts it and reads it
for nothing; an editor uses it for completion and checks. The schema is
published at
`https://raw.githubusercontent.com/AindriuB/rig/main/schema/workflow.schema.json`
(`schema/workflow.schema.json` in the repository):

```json
{ "$schema": "https://raw.githubusercontent.com/AindriuB/rig/main/schema/workflow.schema.json", "name": "mine", "version": 1 }
```

## The `basic` preset

```text
open -> active -> done        any -> stopped        stopped -> (the state before)
                              any -> dropped
```

States are `open` (action `start`), `active` (action `finish`), `done` (final),
`stopped` (action `decide`, for a human) and `dropped` (final, the drop state).
Moving to `stopped` or `dropped` needs a reason. There are no gates.
Findings have two severities, `blocking` and `info`. Use
`rig workflow show --json` to see the exact file.

## The file

A workflow is one JSON object. rig refuses a key it does not know, so a typo is
an error and not a silent no-op.

| Key | Meaning |
|---|---|
| `name`, `version` | A label and a positive integer. A task records both when it is created. |
| `initial` | The state a new task starts in. |
| `branch` | Branch name template; `{short}`, `{slug}`, `{id}` and `{key}` are replaced. Optional. A task made from an issue (`rig task new --from`, `rig tracker pull`) has its branch stamped at creation, but only when the workflow has a `branch` template (with none, nothing is stamped), with `{key}` as the issue's key, lowercased, with every run of characters outside `a-z`, `0-9` and `-` turned into one `-`; a later change to the template or the issue does not rename it. Other tasks derive the branch from the template whenever it is read, and there `{key}` is the task's short id, even after `rig task link`, so linking never renames a branch. 0.3.0 cannot load a file whose template uses `{key}`. |
| `states` | An object: state name to `{action, who, final, shaBound, drop}`, all optional. |
| `onNewCommit` | The state a sha-bound task counts as in when its branch has moved on. Needed if any state is sha-bound. |
| `transitions` | The allowed moves, in order (see below). |
| `fields` | Typed fields on tasks. |
| `findings` | `{severities: [...], fields: {...}}`. |
| `counters` | Names of counters a task can carry. |
| `hooks` | Programs to run after a move. |
| `tracker` | How issues from a tracker become tasks. Optional. See "Linking tasks to a tracker": 0.3.0 cannot load a file that has this key. |

### States

- `action` is a label that `rig next` prints for a task in this state, such as
  `review` or `merge`. rig attaches no meaning to it.
- `who` is `agent` (the default) or `human`. `rig next --who human` lists the
  tasks waiting on a person.
- `final: true` means no transition leaves the state, and `rig task list`
  hides tasks in it unless you pass `--all`. A final state cannot be sha-bound.
- `drop: true` marks the workflow's drop state, where `rig task drop <task>
  --reason <text>` sends a task that will not be merged. The state must be
  `final`, and at most one state may set it; `rig workflow validate` names
  `states.<name>.drop` for either breach. rig hardcodes no state name. A drop
  state is not counted as a way to finish: `rig next` leaves it out when it
  works out how near a task is to done. `rig task drop` is exactly
  `rig task move <task> <drop-state> --reason <text>`: the same transition
  lookup, gates, event, hooks, `--actor`, `--once`, `--json` and exit codes, so
  you need a transition into the drop state from the task's state, for example
  `{ "from": "*", "to": "dropped", "takes": "reason" }`. With no drop state it
  exits 1 and writes nothing. A dropped task is final: there is no revival, so
  create a new task.
- `shaBound: true` ties a task to the commit it was moved in at. When the
  task's branch head is no longer that commit, the task's effective state is
  `onNewCommit`. This is worked out when the task is read; nothing is written.
  `onNewCommit` itself must be neither final nor sha-bound.

State names may not be empty, `*`, or start with `$`.

### Transitions

```json
{ "from": ["a", "b"], "to": "c", "takes": "sha", "count": "rounds", "gates": [ ... ] }
```

- `from` is a state, a list of states, or `*` for every non-final state other
  than the target. `to` is a state, or `$previous`.
- `$previous` means the state the task was in before its latest move. A task
  that has never moved has none, and the move is refused. `rig next` shows
  such a move as blocked by `previous`.
- `takes` names an argument the move records: `sha` (`--sha`), `pr` (`--pr`) or
  `reason` (`--reason`). A move that takes one refuses to run without it.
- `count` adds one to the named counter when the move is written.
- A move into a sha-bound state that takes no sha inherits the sha of the
  sha-bound state it came from, so `verified -> pr_open` carries `verified`'s
  sha. Otherwise it records none and the state keeps the sha it was last
  entered at.
- `gates` are checked in order before anything is written. Every gate is
  evaluated and the move happens only if all pass. A refusal is exit 1 and
  writes nothing. There is no `--force`: to get past a gate, change the file.

**Routes must be unique.** After `from` lists and `*` are expanded, no two
transitions may take the same state to the same target, and one transition may
not name a route twice. So `{"from": "*", "to": "X"}` beside
`{"from": "a", "to": "X"}` is refused, because `*` already covers `a`.
`rig workflow validate` reports each clash as
`route a -> X is also taken by transitions[N]`. To give one state different
rules from the rest, list the other states explicitly instead of using `*`.

Validation also requires that every transition names declared states, that no
transition leaves a final state, and that every state can be reached from
`initial`. A state that only a new commit reaches (`onNewCommit`, from a
reached sha-bound state) counts as reached. Each problem is reported with its JSON path, for example
`transitions[3].gates[0].shaIsHead`.

### Gates

A gate is an object with one key, the gate's name.

| Gate | Passes when |
|---|---|
| `{"noOpenFindings": {"severity": ["P1", "P2"]}}` | no finding with one of those severities is `open`. Each severity must be declared in `findings.severities`. |
| `{"shaIsHead": true}` | the `sha` the move was given is the branch head. The move must take `sha`. |
| `{"shaIs": "<state>"}` | the `sha` the move was given is the one recorded when the task entered `<state>`. The move must take `sha`. |
| `{"dependsIn": ["merged"]}` | every task named in the `depends` field is in one of those states. The workflow must declare a `depends` field of type `tasks`. A dependency in a sha-bound state is judged by its effective state. |
| `{"fieldSet": "<field>"}` | the field has a value. `title` and `body` count as fields. |
| `{"counterBelow": {"counter": "rounds", "max": 4}}` | the counter is below `max`. `max` is at least 1. |
| `{"command": ["program", "arg", "{short}"]}` | the program exits 0. |
| `{"evals": ["tester", "code-review"]}` | each named stage, declared in the top-level `evals`, has a passing record at the branch head. See [Evals](#evals). |
| `{"claim": true}` | the task has no current claim, or the move was given `--claim <id>` with that claim's id. See [Claims](../README.md#claims). |

A `command` gate gets the task as JSON on standard input and has 30 seconds.
`rig next` never runs one: it reports the move's `ok` as `null` and the gate
as `"ok": null`, meaning "not run". Only `rig task move` runs them.

To refuse a move to `merged` unless the commit landed on the default branch,
gate it with `rig task landed`:

```json
{"command": ["rig", "task", "landed", "{slug}", "--sha", "{sha}"]}
```

The move must take `sha`. Offline, `rig task landed` proves a landing only by
git ancestry, so this gate refuses every squash merge: only the forge can prove
one. A repository that squash-merges needs `--online` in the argv:

```json
{"command": ["rig", "task", "landed", "{slug}", "--sha", "{sha}", "--online"]}
```

The forge answer has to arrive within the gate's 30 seconds.

### Fields, severities and counters

Task fields have a type: `string`, `text`, `int`, `bool`, `list`, `enum`
(with `values`), `paths` (file globs) or `tasks` (task references). `title`
and `body` are built in and cannot be declared. Two flags change how a field
is used:

- `context: true` prints the field in the fixed part of `rig context`.
- `owns: true` marks the one `paths` field `rig context` uses to find the
  task's files. At most one task field may carry it.

`findings.fields` are the extra fields a finding takes, such as a `route`
enum. They cannot carry `owns`. A finding's severity must be one of
`findings.severities`; `NOTE` or any severity no `noOpenFindings` gate names
never blocks anything.

**Writing a value.** `--field <name>=<value>` on `rig task new`, `task set` and
`finding add` reads a `list`, `paths` or `tasks` value like this:

- **One item.** A plain `list` or `paths` value is one item, commas included:
  `--field 'acceptance=Returns 200, not 500'`. A `tasks` value is split at
  commas, and empty items are dropped.
- **Several items.** Repeat `--field`, or give a JSON array of strings:
  `--field 'tags=["a","b"]'`.
- **No items.** An empty value, as in `--field tags=`, is an empty list.
- **White space** at the ends of a plain value is cut, and of each part of a
  split `tasks` value. Items of a JSON array are kept as written; a blank one in
  `paths` or `tasks` is refused (exit 2).
- **An item that starts with `[`.** A value that starts with `[` is read as a
  JSON array, and is refused (exit 2) if it is not one. Put such an item inside
  an array: `--field 'tags=["[draft] title"]'`.

`rig task edit` uses the same form for the text of a section: a `list` or
`paths` section typed over several lines is one item, line breaks included. It
shows a `list` or `paths` value of several items as a JSON array, and leaves a
section you did not change alone.

A plain `paths` value can look like several items. rig stores it as given, with
the same exit code, and warns on stderr, also with `--json`:

- `rig task new`, `task set` and `finding add`, for a value that holds a comma
  and matches no tracked file:
  `rig task set: warning: field owns: "a.go,b.go" is one item, commas included; for several, repeat --field or pass a JSON array`
- `rig task edit`, for a changed section: the same with
  `for several, write a JSON array` at the end, and, for one typed over several
  lines, `line breaks included` in place of `commas included`, whatever files it
  matches.

There is no warning for a JSON array, or for a one-line value with a comma that
matches a tracked file. `{a,b}` is not expanded, so `src/{a,b}.go` is one glob.

### Evals

The top-level `evals` key declares the stages an evaluator can record with
`rig eval add`, and who may record them. The `evals` gate then asks for a
passing record at the head.

```json
"evals": {
  "build":  { "actors": ["implementer", { "name": "orchestrator", "evidence": "import:" }],
              "verdicts": ["done", "failed"], "pass": ["done"], "fenced": true },
  "tester": { "actors": ["tester"], "verdicts": ["pass", "fail"], "pass": ["pass"],
              "failSkips": ["no-runner"] },
  "acceptance": { "actors": ["acceptance"], "verdicts": ["met", "unmet"], "pass": ["met"],
              "criteria": true }
}
```

| Stage key | Rule |
|---|---|
| `actors` | Required, not empty. Each is a name, or `{"name": n, "evidence": p}`, which allows `n` only when one `--evidence` ref starts with `p`. |
| `verdicts` | Required, not empty: the verdicts `--verdict` may take. |
| `pass` | Required: the verdicts that pass, a subset of `verdicts`. |
| `fenced` | `true`: recording needs the current `--claim` when the task has a claim. |
| `criteria` | `true`: a record passes only with one or more `--criterion <id>=<verdict>`, each verdict in `pass`. |
| `failSkips` | Skip reasons (`--skip <reason>=<n>`) that stop a record passing. |
| `specField` | A declared task field of type `string`. A record passes only if the field and the record's `--spec` both hold a revision that is not blank, and the two are equal byte for byte. |
| `criteriaField` | A declared task field of type `list`. A record passes only if the field holds one or more IDs, none blank or repeated, the record's `--criterion` IDs are the same set, and each has a verdict in `pass`. It includes the `criteria` rule; giving both is allowed. |

A record passes when its verdict is in `pass`, the `criteria`, `specField` and
`criteriaField` rules the stage sets hold, no `--flake` has an empty disposition,
and no skip reason is in `failSkips`.

The gate `{"evals": ["tester", "code-review"]}` takes the branch head. If the
move takes `sha` and `--sha` is not the head, it fails with `head-moved`. For
each stage, the newest record at the head decides; older ones at the head are
superseded. A stage fails with:

| Code | When |
|---|---|
| `evidence-missing` | there is no record at any commit |
| `evidence-stale` | the records are only at other commits |
| `evidence-failed` | the deciding record does not pass |

The message names the stage and the commit. A record whose commit is not in
this repository is stale, never an error.

#### What each stage catches

`rig eval stats [--since <when>] [--ignore <verdict>]... [--json]` reads every
task, final ones included, and judges each record by the workflow in effect now.

```text
stage        records  tasks  ignored  rejected  had passed
acceptance        43     36        0         2  build 2, code-review 2
build            109     36        0         0  -
code-review      107     36        0        59  build 59, test 1
```

- A record **rejects** when its verdict is declared for the stage and is not in
  `pass`. Rejections count once for each stage, task and commit, and stay
  counted when a later record there passes.
- A record **passes** when it would satisfy the gate on its own: verdict,
  criteria, flakes and `failSkips`. `specField` and `criteriaField` are not
  compared with the task, whose fields may have changed; a stage with either
  `criteria` or `criteriaField` needs one or more criteria, each passing.
- Another stage **had passed** a rejected commit when its newest record there
  before the stage's first rejection of it, in log order, passes.
- `--ignore <verdict>` sets records with that verdict aside, as if not in the
  log, for a verdict that means "could not judge". It can be repeated.
- `--since` limits which records, tasks and rejections are counted, by time. A
  rejection counts if the stage's first one of that commit is at or after it.
  Earlier passes still count for "had passed".
- A record whose stage or verdict is no longer declared is counted only under
  `undeclared`, by stage.

The numbers have three limits:

- They count rejected commits, not defects. One rejection can hold five findings.
- "Had passed" is not always a miss. A `build` stage may only say the work was
  finished, and a test run cannot see a design fault. Stages that run side by
  side are in the order they were written.
- Only the same commit counts. A fault that a later stage finds after a merge
  from main is not set against the earlier stage.

#### Requiring the spec revision and the criteria

Without `specField` and `criteriaField`, a passing record counts for any
revision of the requirements, and for whatever criteria the evaluator sent.
This workflow requires both. The task's `specRev` names the revision and its
`requiredCriteria` lists the IDs:

```json
{
  "name": "eval-binding",
  "version": 1,
  "initial": "open",
  "onNewCommit": "open",
  "branch": "task/{slug}",
  "states": {
    "open": { "action": "verify" },
    "verified": { "action": "finish", "shaBound": true },
    "done": { "final": true }
  },
  "fields": {
    "specRev": { "type": "string" },
    "requiredCriteria": { "type": "list" }
  },
  "evals": {
    "acceptance": {
      "actors": ["acceptance"],
      "verdicts": ["pass", "fail"],
      "pass": ["pass"],
      "specField": "specRev",
      "criteriaField": "requiredCriteria"
    }
  },
  "transitions": [
    { "from": "open", "to": "verified", "takes": "sha", "gates": [{ "evals": ["acceptance"] }] },
    { "from": "verified", "to": "done", "gates": [{ "evals": ["acceptance"] }] }
  ]
}
```

Load refuses, at `evals.<stage>.<key>`, an empty name, an undeclared field,
`title`, `body` and a field of another type. `null` is the same as no key.
Nothing is trimmed or case-folded, and blank means only white space. The field's
value is checked when the gate runs, not when it is written.

The newest record at the head decides, judged against the task's fields as they
are now; rig never looks back for an older record that would pass.
`evidence-missing` and `evidence-stale` are decided first. A record that fails
has the code `evidence-failed`, and every fault is reported at once: first the
older rule that broke, then the spec, then the criteria, joined with `, `.

| Fault | Text in the reason | In `details` |
|---|---|---|
| revisions differ | `recorded spec "A" is not field specRev "B"` | `spec.expected`, `spec.recorded` |
| the record has none | `no spec recorded` | `spec.recorded` left out |
| field without a value, blank, or with no items | `field specRev is not set` | `fieldFault: "unset"`; for the spec, `spec.expected` left out |
| value of another type | `field specRev is not a string`, `field requiredCriteria is not a list of strings` | `fieldFault: "type"` |
| required ID not recorded | `missing criteria "AC2"` | `criteria.missing` |
| recorded ID not required | `unexpected criteria "AC3"` | `criteria.unexpected` |
| recorded verdict not in `pass` | `failed criteria "AC2"` | `criteria.failed` |
| blank or repeated ID in the field | `field requiredCriteria has a blank ID`, `field requiredCriteria repeats "AC1"` | `criteria.blankRequired` (a count), `criteria.repeatedRequired` |

With `fieldFault` on the criteria, `missing` and `unexpected` are left out. With
blank or repeated IDs, the rest of the list is still compared. Lists are sorted
by byte.

```text
acceptance: record at head <sha> fails: recorded spec "A" is not field specRev "B", missing criteria "AC2"
```

`rig task move --json` puts `details` on the stage's `evidence` entry, and `rig
task situation` on the stage, beside `reason`:

```json
"details": {
  "spec": {"field": "specRev", "expected": "B", "recorded": "A"},
  "criteria": {"field": "requiredCriteria", "missing": ["AC2"]}
}
```

`spec` and `criteria` appear only when that check fails, and empty members are
left out.

Before you use these keys:

- A revision is an identifier, such as a content hash, not a path whose
  contents can change.
- A sha-bound state does not notice a changed revision or criterion list: the
  task stays `verified`. Repeat the `evals` gate on every later move that must
  be fenced, as `verified` to `done` does above.
- rig does not limit who sets a field. The caller protects both fields, also
  from `tracker.map`.
- A criterion ID cannot hold `=`, because `--criterion` is cut at the first one.
- A task without the fields is refused as soon as the keys are on.
- rig 1.3.0 and older refuse the whole file. Check `rig features` for
  `eval-requirements` first.

#### Checking the report behind a record

rig records what the evaluator says. It does not open the report that
`--evidence` or `--run` points to. A `command` gate can: put it next to the
`evals` gate and let a verifier you trust compare the report with the record.

```json
{ "from": "open", "to": "verified", "takes": "sha",
  "gates": [
    { "evals": ["acceptance"] },
    { "command": ["/opt/trusted/verify-report", "acceptance", "/srv/manifests", "/srv/reports", "{sha}"] }
  ] }
```

The task on standard input has the fields and the branch head (`headSha`), but
no evaluations. The verifier reads those with `rig eval list`. In this example
the test runner writes `<run>.json` twice: the report, with `verdict` and
`criteria`, and a manifest with the report's `run`, `commit`, `spec` and
`sha256`.

```python
#!/usr/bin/env python3
import hashlib, json, subprocess, sys


def refuse(code, detail):
    sys.exit(f"{code}: {detail}")


stage, manifests, reports, sha = sys.argv[1:5]
task = json.load(sys.stdin)
head = task.get("headSha")
if sha != head:
    refuse("sha-not-head", f"{sha} is not {head}")

listed = subprocess.run(["rig", "eval", "list", task["id"], "--stage", stage, "--json"],
                        check=True, capture_output=True)
records = [r for r in json.loads(listed.stdout) if r["sha"] == head]
if not records:
    refuse("no-record", f"{stage} at {head}")
record = records[-1]  # the newest at the head, as the evals gate picks it

run = record.get("run", "")
if not run.replace("-", "").isalnum():
    refuse("bad-run", repr(run))
try:
    with open(f"{manifests}/{run}.json") as f:
        manifest = json.load(f)
    with open(f"{reports}/{run}.json", "rb") as f:
        data = f.read()
except (OSError, ValueError) as e:
    refuse("unreadable", e)
if hashlib.sha256(data).hexdigest() != manifest.get("sha256"):
    refuse("digest-mismatch", run)
for key, want in (("run", run), ("commit", head), ("spec", record.get("spec"))):
    if not want or manifest.get(key) != want:
        refuse(f"{key}-mismatch", f"{manifest.get(key)!r} is not {want!r}")
try:
    report = json.loads(data)
except ValueError as e:
    refuse("malformed", e)
for key in ("verdict", "criteria"):
    if report.get(key) != record.get(key):
        refuse(f"{key}-mismatch", f"report {report.get(key)!r}, record {record.get(key)!r}")
```

- **What a refusal looks like.** Every refusal, a missing program and a run over
  30 seconds have the code `command-refused`. rig keeps the first line of
  standard error, up to 200 bytes, in the message and drops standard output, so
  start that line with a word a program can read.
- **`{sha}` is not `headSha`.** `{sha}` is what the caller gave the move. A
  `command` gate alone does not compare them; the `evals` gate does when the move
  takes `sha`.
- **A record added while the verifier runs is safe.** rig sees that the task
  changed and checks every gate again.
- **A report that changes afterwards is not noticed.** rig does not watch files
  outside the task. Keep reports where nothing overwrites them.
- **Who must be trusted.** Only the test runner may write the manifests. A file
  name, an actor or an evidence prefix proves nothing, because whoever records the
  evaluation types it.
- **The caller's environment decides which programs run.** Whoever sets
  `RIG_WORKFLOW` or `PATH` for the move can go round the gate. Make a move that
  must be trusted where the evaluated agent controls neither, such as in CI.

### Claim gate

`{"claim": true}` passes when the task has no current claim, or the move was
given `--claim <id>` with the current claim's id. Otherwise it fails with
`claim-held` (no `--claim`) or `claim-superseded` (another id). Independently
of the gate, a move given a `--claim` that is not the current one is always
refused `claim-superseded`. Put the gate on every move a worker makes, so a
session that lost its claim cannot move the task:

```json
{ "from": "implementing", "to": "reviewed", "gates": [ { "claim": true } ] }
```

Claims, the holder inputs and the judgement table are in
[the README](../README.md#claims). A claim never expires with time.

### Budgets

The top-level `budgets` key caps a counter at a positive integer. The counter
must be listed in `counters` or be a transition's `count`.

```json
"counters": ["rounds"],
"budgets": { "rounds": 4 }
```

A move whose `count` is a budgeted counter is refused with `cap-reached` and
`budget rounds is spent: 4 of 4` once the counter has reached its cap. This is
an implicit check on every such move, not a gate. `rig task spend <task>
<counter> --reason <text>` spends one unit with no move, and is refused the
same way at the cap; so is `rig task count`. A `counterBelow` gate is unchanged
and a workflow may use both. `rig workflow show`, `explain` and `try` report
the budgets, and `rig task situation` shows what is spent and left.

### Hooks

```json
{ "on": "enter:stopped", "run": ["notify-user", "{short}", "--", "{reason}"] }
```

A hook is a program rig runs after it has written an event. `on` is a selector
or a list of them: `transition`, `enter:<state>`, `leave:<state>`, `final`,
`kind:<kind>` or `kind:*`. Hooks run in file order, for every event a single-task
write produces, not only for the first. No `rig tracker` command runs
inline hooks. A hook gets
`{"format":1,"event","task","effective"}` as JSON on standard input, runs with
an allowlisted environment (add what it needs with `"env": ["GH_TOKEN"]`) and
has 30 seconds by default. A hook that fails is reported on standard error, and
in `hookErrors` with `--json`, but it never undoes the write. Something that
must be able to refuse a move is a `command` gate, not a hook.

A hook may also set `"when": "linked"`, the only value, so that it fires only
for a task that is linked to a tracker issue. A hook that reports to a tracker
then skips a task with no link, instead of failing for it. An inline hook does
not match an event whose task has no link, a queued hook counts that event
delivered without running its program, and an event with no task never matches.
Any other value is a validate error at `hooks[<i>].when`. For one command, the
same check is `rig tracker report <task> --if-linked`, which exits 0 and sends
nothing when the task is not linked or no tracker is configured.

Names, selectors, the payload, the environment, the loop guard, `rig hooks
start`, `rig events` and recipes are in [hooks.md](hooks.md).

What `rig task move` does, in order:

1. It looks up the transition from the task's effective state to the target.
   With no such transition the move is refused. A target of `$previous` on a
   task that has never moved is refused too.
2. It evaluates every gate of that transition, not stopping at the first
   failure.
3. If any gate failed, the move is refused: exit 1, and nothing is written.
4. Otherwise it writes the move. If the task, its findings or its branch head
   changed since they were read, it starts again from step 1, a few times, and
   then gives up with a conflict.
5. Only after the write do the hooks run, once for each event the move wrote
   (the `transition`, and a `count` when the transition counts something). A
   hook that fails is reported, and the move stands.

```mermaid
%% alt: A task move looks up the transition, checks every gate, refuses and writes nothing if one fails, otherwise writes (retrying if the task changed) and then runs hooks whose failures never undo the move.
flowchart TD
  A["rig task move"] --> B{"Transition from the effective state to the target?"}
  B -- "none, or $previous with no previous state" --> R["Refused: exit 1, nothing written"]
  B -- "found" --> C["Evaluate every gate"]
  C --> D{"All gates passed?"}
  D -- "no" --> R
  D -- "yes" --> E{"Task, findings and branch head unchanged since read?"}
  E -- "changed: retry" --> B
  E -- "changed too often" --> X["Conflict error: nothing written"]
  E -- "unchanged" --> F["Write the move"]
  F --> G["Run hooks in file order, for every event the move wrote"]
  G --> H{"A hook failed?"}
  H -- "yes" --> I["Report it on standard error and in hookErrors; the move stands"]
  H -- "no" --> J["Done"]
  I --> J
```

### Arguments and placeholders

`command` gates and hooks are argument vectors. rig runs the program directly
and never through a shell. An argument that is exactly `{short}`, `{id}`,
`{slug}`, `{state}`, `{reason}` or `{sha}` is replaced by that value, and the
value stays one argument whatever it contains, spaces and `;` included. A
placeholder inside longer text, such as `--to={state}`, is refused by
validation. In a hook `{state}` is the task's state after the event, and
`{reason}` and `{sha}` are refused when the hook's `on` selector can fire for a
kind other than `transition`; in a gate `{state}` is the state the move leaves.

## Linking tasks to a tracker

A **tracker** is an issue tracker: Jira, GitHub issues, GitLab issues, or any
other that you reach through a program of your own (`exec`). A task can be
*linked* to one issue. The tracker then owns the task's planning fields, such
as its title and description, and rig owns everything about the work itself:
state, findings, notes, counters, shas, branch and pull request. Nothing is
sent back to the tracker in 0.4.0. `rig tracker pull`, `rig task new --from`
and `rig task link` are the commands that use this; see
[commands.md](commands.md#tracker).

### The `tracker` key

The optional top-level `tracker` key says how an issue maps to a task. Like the
rest of the workflow file, it comes from the global file, so a cloned
repository cannot change it.

```json
"tracker": {
  "intake": { "states": ["design", "ready"] },
  "map": {
    "title": "title", "body": "description", "acceptance": "acceptance",
    "priority": "priority", "assignee": "assignee",
    "labels": "labels", "type": "type"
  },
  "report": { "status": { "review": "In Review", "done": "Done" } }
}
```

- `intake.states` lists the states a task may be created in from an issue. The
  default is the workflow's `initial` state alone. `--state` outside the list
  is refused (exit 1). A listed state must be declared and must not be final.
- `map` goes from a rig field to one attribute of the issue. The attributes
  are `title`, `description`, `acceptance`, `priority`, `assignee`, `labels`
  and `type`. The mapped fields are the **owned fields**: the tracker supplies
  them, and `rig task set` and `rig task edit` refuse to change them on a
  linked task (exit 1). A link that `rig tracker push` makes owns less: a
  mapped field the task had a value for and push did not send is not owned, so
  `rig task set` can change it. A key of `map` is a field the workflow declares, or
  `title`, or `body`. An owned field is not `owns: true`. `labels` and
  `acceptance` need a `list` field; every other attribute needs a `string` or
  `text` field. Each attribute is mapped from at most one field. With no `map`,
  the owned fields are `title` and `body`.
- `report.status` goes from a rig state to the name of a tracker status. rig
  checks that the states are declared and the names are not empty. `rig tracker report` sends the entry
  for the task's current state as the issue's status; a state with no entry
  sends no status (exit 1).

- `push` says which issue type `rig tracker push` gives a task. It has two
  lists of the tracker's own type names:
  - `levels` is ordered from the top. The pushed task takes the first name;
    each child, one deeper, takes the next; with `--tree` a task's depth
    chooses its type. A task that has a `type` field, or a linked issue with a
    type, uses that instead, and its children continue from it. A task deeper
    than the list is refused (exit 1).
  - `types` lists the names a task's own `type` field may choose. A name in
    `levels` is accepted too, because push itself writes those to tasks.
    Letter case is ignored, and any other name is refused.
  - rig hardcodes no type names: it neither knows `Epic`, `Story` nor `Task`.
    The names are whatever your tracker calls them, and rig checks them
    against the tracker's list before it creates anything. A tracker that lists
    no types is sent none. If `push` is present, `levels` must name at least
    one type; no name may be empty or repeated.

  A four-level list, for Jira:

  ```json
  "push": {
    "levels": ["Initiative", "Epic", "Story", "Sub-task"],
    "types": ["Bug", "Story", "Sub-task"]
  }
  ```

  A two-level list, for a GitHub organisation with issue types:

  ```json
  "push": { "levels": ["Feature", "Task"] }
  ```

`rig workflow validate` reports each broken rule with its JSON path, for
example `tracker.map.priority`.

`tracker.push` is new in 0.6.0; older rigs reject it.

**0.3.0 cannot load a workflow file that has a `tracker` key, or a `branch`
template that uses `{key}`.** It rejects the unknown key or placeholder and
exits 2. If one global file is shared between machines, update rig on all of
them before you add either. Stores are not affected: 0.3.0
still reads a store that 0.4.0 wrote, and sees the current title and body of a
linked task; it skips the events it does not know and shows a task made from an
issue without its link or parent.

### Where the tracker is

These config keys (set with `rig config`) say which tracker and where:

| Key | Meaning |
|---|---|
| `tracker.kind` | `local` (no tracker, the default), `jira`, `github`, `gitlab` or `exec`. |
| `tracker.url` | The tracker's address, `https://` only. Jira needs it; GitHub and GitLab need it only for a self-hosted server. |
| `tracker.project` | The Jira project key, or `owner/name` (`group/.../name` on GitLab). For GitHub and GitLab the default is the origin remote's path. |
| `tracker.command` | For `exec`: the program and its arguments, a list. Global file only. |
| `tracker.jira.api` | `auto` (default), `v2` (Server or Data Center) or `v3` (Cloud). |
| `tracker.jira.epicField` | The Server or Data Center "Epic Link" field id. Found by name when unset. |
| `tracker.jira.acceptanceField` | The id of the Jira field that holds acceptance criteria. Without it, an issue has none. |

**A repository opts in.** A tracker is on only where `tracker.kind` is set at
local scope (`.rig/config.json`) or repo scope (the repository's section in the
global file). A `tracker.kind` at the top level of the global file is inert:
the tracker commands exit 2 as with no tracker, and rig prints
`tracker.kind "<kind>" in the global config does not turn on a tracker; turn it
on for this repository with: rig config set tracker.kind <kind> --repo`.
`tracker.kind` `local` at local or repo scope turns a tracker off. The global
file may still hold defaults (`tracker.url`, `tracker.project`,
`tracker.jira.*`) and credentials; they apply beneath a kind set in a
repository. `rig tracker status` shows which scope the kind came from. Moving
from 0.x: run `rig config set tracker.kind <kind> --repo` (or `--local`) in each
repository that used the global kind.

**Trust.** `tracker.url` decides where a login token is sent, so a repository
cannot supply it. If `.rig/config.json` is tracked by git (or is a symlink, or
rig cannot tell), rig ignores a `tracker.url` in it and the tracker commands
stop with an error; `rig tracker status` still exits 0 and reports
`trusted: false`. Set it in the global file or an untracked local file.
`tracker.command` is a program rig would run, so it is read only from the
global file.

**GitHub and GitLab hosts.** For `github` and `gitlab` rig takes the host from
`tracker.url`. With no `tracker.url`, it takes the host from the `origin`
remote, but only if that host is `github.com` (for GitHub), `gitlab.com` (for
GitLab), or the host you named in `forge.host`. Any other host is refused, and
the message says `set tracker.url to the tracker's address`. This is on
purpose: a guessed host could read or link an issue on the wrong server.

### Linking, refreshing, unlinking

A task is unique by its link: one issue is linked from one task. The link is
identified by the tracker kind, the host, the key and, for GitHub and GitLab,
the project. Keys match whatever their case. Creating a task from an issue
that is already linked (`rig task new --from`, `rig tracker pull`) returns the
task that has it; `rig task link` on an issue another task has is refused
(exit 1).

A worked example, with a GitHub repository:

```text
rig config set tracker.kind github --repo        # use this repository's issues
rig tracker pull 42                               # make a task from issue 42
rig tracker pull --label ready --children        # make tasks from a label, and their sub-issues
rig tracker refresh --all                         # re-read every linked issue
rig tracker refresh --all --dry-run               # show what a refresh would change
rig task link 07 43                               # link the existing task 07 to issue 43
rig task unlink 07                                # drop the link; the fields stay
```

`pull` and `task new --from` copy the owned fields from the issue into a new
task. `refresh` copies them again. The tracker wins: a refresh overwrites an
owned field you edited locally, and lists it under `replaced` in `--json` with
the value that was lost. A deleted issue is reported as `gone` and nothing is
written. `task unlink` leaves the fields as they are; from then on they are the
task's own.

In steps:

1. `rig tracker pull` and `rig task new --from` look for a task that has the
   issue. If one does, they return it; if not, they create a linked task with
   the owned fields copied from the issue.
2. `rig task link` is refused (exit 1) if another task has the issue;
   otherwise it links the task.
3. `rig tracker refresh` reads the issue again. If the issue is gone it is
   reported as `gone` and nothing is written. Otherwise the owned fields are
   overwritten, and any a local edit changed are listed as `replaced`.
4. `rig task unlink` drops the link and leaves the fields as they are.

```mermaid
%% alt: Pull and task new from an issue return the task that already has it or create a linked one, task link is refused if another task has the issue, refresh overwrites owned fields or reports gone and writes nothing, and unlink drops the link and keeps the fields.
flowchart TD
  P["rig tracker pull, rig task new --from"] --> Q{"Does a task already have the issue?"}
  Q -- "yes" --> RT["Return that task"]
  Q -- "no" --> NT["Create a linked task with the owned fields copied"]
  L["rig task link"] --> M{"Does another task have the issue?"}
  M -- "yes" --> RF["Refused: exit 1"]
  M -- "no" --> LK["Task linked to the issue"]
  F["rig tracker refresh"] --> G{"Does the issue still exist?"}
  G -- "gone" --> GN["Reported as gone, nothing written"]
  G -- "yes" --> OW["Owned fields overwritten; locally edited ones listed as replaced"]
  U["rig task unlink"] --> UL["Link dropped, fields left as they are"]
```

## Starting from a template

`rig init --template <name> [--out <file>] [--force] [--json]` writes a starter
workflow file. There are three templates:

- `minimal`: `open`, `done` and `dropped`.
- `pr-gated`: `planned`, `implementing`, `pr_open`, `merged`, `stopped` and
  `dropped`, with `takes sha` into `implementing` and `merged` and `takes pr`
  into `pr_open`.
- `kit-loop`: the kit's own review loop.

`minimal` and `pr-gated` mark `dropped` with `"drop": true`. The file goes to
`.rig/workflow.json` in the main checkout unless you give `--out`, and the
missing directories are made. `.rig/` is added to `.gitignore` unless something
under it is already tracked. An existing file is refused (exit 1) unless you
pass `--force`. After writing, init checks the file as `rig workflow validate`
does; if that fails it exits 2 and removes the file. With no template, or an
unknown one, it exits 2 and lists the three.

Templates are not presets. `workflow: pr-gated` in config does not load one:
only `basic` is a preset, and a template is a file you own once it is written.
Init changes no config. It prints the next steps: point rig at the file by
adding `"repos": {"<repoKey>": {"workflow": "<path>"}}` to `~/.rig/config.json`
by hand (or, with no origin, the top-level `"workflow": "<path>"`, which applies
to every repository), then run `rig workflow show` and `rig task new --slug <s>
--title <t>`. When `"repos"` already has a section for the repository, under
origin's name or one that differs only in case, the first step is instead `set
"workflow": "<path>" by hand in the section "<name>" that "repos" in
~/.rig/config.json already has`. With `--json` it prints `{"template", "path", "next"}`.

## Checking a workflow

Three read-only commands take an optional file, or default to the workflow in
effect, and each takes `--json` and `--repo <dir>`:

| Command | Prints | Exit |
|---|---|---|
| `rig workflow explain [<file>]` | Each state (initial, final, drop, who, action, sha-bound), each move with its gates in plain words, and each hook. | 0; 2 invalid or error |
| `rig workflow try [<file>]` | Each move as `ok`, or `unreachable` with why, each state that neither a move nor a new commit reaches (one only a new commit reaches counts as reached), and each non-final state with no way out. | 0 every move can be taken, every state is reached and none is a dead end; 1 otherwise; 2 error |
| `rig workflow diff <file>` | Each non-final task the file would strand, with the reason. | 0 none stranded; 1 some; 2 error |

`try` starts at the initial state and takes every move in turn on a scratch
task held in memory. It never opens the real store for writing and never runs a
hook. It makes the gates that look only at the task true: `fieldSet` by
writing the field, `counterBelow` by leaving the counter low, and
`noOpenFindings` by adding no finding. A gate that needs the outside world
cannot be tried, so `try` assumes it passes and reports the move as `ok
[assumed gates: ...]` naming it. Those gates are `shaIsHead`, `shaIs`,
`dependsIn` and `command`. `diff` strands a task whose state is missing from
the file, or is not final in the file and has no move out, `*` included.

## Worked example: a review loop

An example review workflow: plan, implement, review, verify, pull request,
merge. It is one workflow among others. The file below is the fixture rig
tests against (`internal/workflow/testdata/review-loop.json`); a project that
uses it keeps its own copy.

```json
{
  "name": "review-loop",
  "version": 1,
  "initial": "planned",
  "branch": "task/{short}-{slug}",
  "states": {
    "planned":      { "action": "implement" },
    "implementing": { "action": "review" },
    "reviewed":     { "action": "verify" },
    "verified":     { "action": "open-pr",  "shaBound": true },
    "pr_open":      { "action": "wait-ci",  "shaBound": true },
    "ci_green":     { "action": "mark-ready", "shaBound": true },
    "ready":        { "action": "merge", "who": "human", "shaBound": true },
    "merged":       { "final": true },
    "stopped":      { "action": "decide", "who": "human" }
  },
  "onNewCommit": "implementing",
  "transitions": [
    { "from": "planned", "to": "implementing",
      "gates": [{ "dependsIn": ["merged"] }] },
    { "from": "implementing", "to": "reviewed",
      "gates": [{ "noOpenFindings": { "severity": ["P1", "P2", "STYLE", "SPEC"] } }] },
    { "from": "reviewed", "to": "verified", "takes": "sha",
      "gates": [{ "shaIsHead": true }] },
    { "from": "reviewed", "to": "implementing", "count": "rounds",
      "gates": [{ "counterBelow": { "counter": "rounds", "max": 4 } }] },
    { "from": "verified", "to": "pr_open", "takes": "pr" },
    { "from": "pr_open", "to": "ci_green", "takes": "sha",
      "gates": [{ "shaIs": "verified" }] },
    { "from": "ci_green", "to": "ready" },
    { "from": "ready", "to": "merged", "takes": "sha" },
    { "from": ["verified", "pr_open", "ci_green", "ready"], "to": "implementing", "count": "rounds",
      "gates": [{ "counterBelow": { "counter": "rounds", "max": 4 } }] },
    { "from": "*", "to": "stopped", "takes": "reason" },
    { "from": "stopped", "to": "$previous" }
  ],
  "fields": {
    "acceptance": { "type": "list", "context": true },
    "owns":       { "type": "paths", "context": true, "owns": true },
    "depends":    { "type": "tasks" }
  },
  "findings": {
    "severities": ["P1", "P2", "P3", "STYLE", "SPEC", "NOTE"],
    "fields": { "route": { "type": "enum", "values": ["implementer", "orchestrator"] } }
  },
  "counters": ["rounds"],
  "hooks": [
    { "on": "enter:stopped", "run": ["notify-user", "{short}", "--", "{reason}"] }
  ]
}
```

```mermaid
%% alt: States of the review-loop workflow from planned to merged, with the gates on each move, the round counter on each move back to implementing, a stop route from every non-final state, and stopped returning to the state it left.
stateDiagram-v2
  [*] --> planned
  planned --> implementing: gate dependsIn merged
  implementing --> reviewed: gate no open P1, P2, STYLE or SPEC finding
  reviewed --> verified: takes sha, gate shaIsHead
  reviewed --> implementing: counts rounds, gate rounds below 4
  verified --> pr_open: takes pr
  pr_open --> ci_green: takes sha, gate shaIs verified
  ci_green --> ready
  ready --> merged: takes sha
  merged --> [*]
  verified --> implementing: counts rounds, gate rounds below 4
  pr_open --> implementing: counts rounds, gate rounds below 4
  ci_green --> implementing: counts rounds, gate rounds below 4
  ready --> implementing: counts rounds, gate rounds below 4
  planned --> stopped: takes reason
  implementing --> stopped: takes reason
  reviewed --> stopped: takes reason
  verified --> stopped: takes reason
  pr_open --> stopped: takes reason
  ci_green --> stopped: takes reason
  ready --> stopped: takes reason
  note right of stopped
    stopped returns to $previous,
    the state the task left
  end note
```

Reading it through:

- **Starting.** A task begins in `planned`. It cannot move to `implementing`
  until every task in its `depends` field is `merged`.
- **Review.** `implementing -> reviewed` is refused while any P1, P2, STYLE or
  SPEC finding is open. P3 and NOTE findings never block.
- **Verifying.** `reviewed -> verified` takes the sha that was reviewed and
  needs it to be the branch head. `verified`, `pr_open`, `ci_green` and
  `ready` are sha-bound, so a new commit on the branch drops the task back to
  `implementing` with no one having to notice. `rig task is <t> verified`
  answers "was this verified at the current head?" with one exit code.
- **Rounds.** A move back to `implementing`, from `reviewed`, `verified`,
  `pr_open`, `ci_green` or `ready`, counts a round and is refused once `rounds`
  reaches 4. A new commit also returns a verified task to `implementing`, with
  no move, so it is not counted.
- **Pull request.** `verified -> pr_open` records the pull request number and
  carries `verified`'s sha. `pr_open -> ci_green` needs the sha it is given to
  be the one recorded at `verified`.
- **Merge.** `ready` is for a human. `ready -> merged` is final.
- **Stopping.** From any state but `merged`, a task can be stopped with a
  reason, which runs the `notify-user` hook. `stopped -> $previous` returns it
  to the state it left.

## When the workflow changes under a task

A task records the workflow's name and version when it is created, but gates
use the workflow loaded now. A task in a state the current workflow lacks is
reported by `rig workflow validate`, and by `rig next` with the action
`unknown-state`. A `*` transition can still move it.
