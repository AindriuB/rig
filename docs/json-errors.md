# `--json` failures

With `--json`, a failed rig command prints one JSON document on standard
output. The exit code and the prose on standard error are as without `--json`.
A caller reads `error.code` instead of parsing prose. Check
`rig features` for `error-codes` before relying on it.

```json
{"error": {"code": "gate-refused", "message": "...", "task": "my-task",
           "gates": [{"gate": "noOpenFindings", "ok": false, "code": "findings-open", "message": "..."}],
           "details": {}}}
```

| Key | Content |
|---|---|
| `code` | one of the top-level codes below |
| `message` | the same text as on standard error |
| `task` | the task's slug, when known (omitted otherwise) |
| `gates` | only for a gate refusal: every gate's result, with `gate`, `ok`, `code` (failing results only) and `message`; an `evals` gate adds an `evidence` list of `stage`, `sha` and `problem` |
| `details` | extra facts, when there are any (omitted otherwise): `ambiguous-task` has `ref` and `matches`; a refused `rig task claim` has `holder` and `judgement` |

## Top-level codes

| Code | Exit | Meaning |
|---|---|---|
| `usage` | 2 | bad arguments, including bad argument values (a `--sha` that is not 40 or 64 hex characters) |
| `unknown-task` | 2 | a reference matches no task |
| `unknown-finding` | 2 | the task exists but the finding id matches none of its findings |
| `unknown-note` | 2 | the task exists but the note id matches none of its notes |
| `ambiguous-task` | 2 | a reference matches several tasks |
| `workflow-invalid` | 2 | the workflow in effect breaks the format |
| `no-transition` | 1 | no transition from the task's state to the target |
| `gate-refused` | 1 | one or more gates failed; `gates` lists them |
| `conflict` | 2 | the task changed under a write and the retries ran out |
| `forge-unavailable` | 2 | the forge is not configured or cannot be reached |
| `cap-reached` | 1 | a spend or count past the counter's budget |
| `claim-held` | 1 | another holder's claim is current, or the task is claimed and no `--claim` was given |
| `claim-superseded` | 1 | the given claim id is not the current claim |
| `holder-invalid` | 1 | no pid, or no running process for it |
| `eval-refused` | 1 | the stage is not in `evals`, or the actor or verdict is not allowed for it |
| `sha-unknown` | 1 | a well-formed `--sha` that is not a commit in this repository |
| `error` | 2 | anything else |

Exit 1 is a refusal, with nothing written. Exit 2 is an error.

## Gate codes

Each result in `gates` that fails carries one of these. `cap-reached`,
`claim-held` and `claim-superseded` are also top-level codes, with the same
meaning.

| Code | Gate | Meaning |
|---|---|---|
| `history-unreadable` | implicit | the task's history could not be read |
| `findings-open` | `noOpenFindings` | a finding of a named severity is open |
| `head-moved` | `shaIsHead`, `evals` | the `--sha` given is not the branch head |
| `sha-mismatch` | `shaIs` | the `--sha` given is not the one recorded for that state |
| `depends-waiting` | `dependsIn` | a task in `depends` is not yet in a named state |
| `field-unset` | `fieldSet` | the field has no value |
| `cap-reached` | `counterBelow`, budget | the counter is at its maximum or its budget |
| `command-refused` | `command` | the program exited non-zero or could not run |
| `gate-invalid` | any | the gate is malformed |
| `evidence-missing` | `evals` | a stage has no record at any commit |
| `evidence-stale` | `evals` | a stage has records only at other commits |
| `evidence-failed` | `evals` | a stage's deciding record does not pass |
| `claim-held` | `claim` | the task is claimed and the move gave no `--claim` |
| `claim-superseded` | `claim` | the move's `--claim` is not the current claim |

## Commands with their own JSON

These keep their own failure output and get no second document: `rig clean`,
`rig update`, every `rig tracker` command, `rig hooks deliver` and
`rig task landed`.
