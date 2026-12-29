# Release runbook

<!-- Read by /ship. Keep the runbook sections above Compatibility under 40 lines: commands and checks, no prose. -->
## Version bump
- File: `cmd/rig/version.go` — set `version` to `<version>`.
- Changelog: in the release commit, move `## [Unreleased]` entries of `CHANGELOG.md` under `## [<version>] - <date>` and add its compare link, before the tag.
- Commit: `release: <version>` on a `task/release-<version>` branch; PR to `main`.
- Wait: CI `ci.yml` green on the PR, then merge.
- Skip when `go run ./cmd/rig version` on `main` already prints `<version>`.

## Tag
- After the merge, `git fetch origin main`, then find the commit the PR's CI tested. It is GitHub's test merge of the PR into `main`, not the PR's head:
  `run=$(gh run list --workflow ci.yml --event pull_request --commit <PR head sha> --status success -L 1 --json databaseId --jq '.[0].databaseId')`
  `tested=$(gh run view "$run" --log | grep -Eo '[0-9a-f]{40}:refs/remotes/pull/<PR number>/merge' | sort -u | cut -d: -f1)`
- Compare the files: `gh api "repos/AindriuB/rig/git/commits/$tested" --jq .tree.sha` and `git rev-parse 'origin/main^{tree}'`.
  Same hash: tag now, without waiting for CI on `main`. Different, or either is missing: wait until `ci.yml` is green on `main`'s head.
- `git tag -a v<version> -m "<version>"` on `main`'s head, then `git push origin v<version>`; `release.yml` refuses a tag that does not match `rig version`.

## Publish targets
| Target | Triggered by | Workflow | Secret it needs |
|---|---|---|---|
| GitHub release (draft, 5 binaries + SHA256SUMS + SHA256SUMS.sig) | tag push | `release.yml` | `RIG_SIGNING_KEY` (Ed25519 seed, base64; make with `go run ./tools/rigsign keygen <dir>`) |
| GitHub release published | `gh release edit v<version> --draft=false --latest` | none (manual) | none |
| rig-site rebuild | GitHub release published | `site-dispatch.yml` | `RIG_SITE_DISPATCH_TOKEN` |
| [rig-skill](https://github.com/AindriuB/rig-skill) updated, on every release | by hand once the GitHub release is published: its README "Maintain" steps, by PR; done when `KNOWN_RIG` in `skills/rig/scripts/lib.sh` on its `main` is `<version>` | none (manual) | none |
| [rig-claude-plugin](https://github.com/AindriuB/rig-claude-plugin) updated, when a command, flag or `--json` field it uses changed | by hand once the GitHub release is published, by PR | none (manual) | none |

## Verify the published state
- `gh release view v<version> --json isDraft,assets --jq '.isDraft, [.assets[].name]'`
  prints `false` and `rig-{linux-amd64,linux-arm64,darwin-amd64,darwin-arm64,windows-amd64.exe}`, `SHA256SUMS`, `SHA256SUMS.sig`.
- `gh release download v<version> -D <dir>` to a temp dir, then `go run ./tools/rigsign verify <dir>` prints `verified 5 assets`.
- `go install github.com/AindriuB/rig/cmd/rig@v<version>` in a temp `GOBIN`, then `rig version` prints `<version>`.
- `GOPROXY=https://proxy.golang.org GOPRIVATE= GONOPROXY= go list -m github.com/AindriuB/rig@v<version>` prints `github.com/AindriuB/rig v<version>` (no fallback to direct).
- `gh run list -R AindriuB/rig-site --event repository_dispatch -L 1 --json workflowName,createdAt` shows a `pages` run created after the release was published.

## Finish
- Upgrade the installed rig, keeping the old one: `cp "$(command -v rig)" <dir>/rig-<old version>.bak`, then `rig update`; `rig version` prints `<version>`. To go back: `rig update --to <old version>`, or the `.bak` if the new rig does not run.
- Check that machine's relays before and after the upgrade: on macOS `launchctl list | grep rig-relay` shows a process id for each, and `~/Library/Logs/rig-relay/*.log` has no new kind of warning or error. They call the installed rig, so they need no restart.
- For an `x.y.0` release, write the after-action report (`/aar <version>`). It is not committed.

## If a step fails
- Do not delete or move a pushed tag. Fix forward with `<version+patch>`.

## Compatibility
From 1.0.0 these stay stable within a major version:
- command and subcommand names, and their flags;
- exit codes and their meanings;
- `--json` field names and types (fields may be added);
- `--format markdown` output: sections and fields may be added, not removed or reordered;
- the `kit-task` marker file format;
- config keys, their scopes and meanings;
- the workflow file format: a file that loads keeps loading.

A major bump removes or renames any of those, changes an exit code's meaning or a JSON field's type, makes a loading workflow file fail, or removes or reorders `--format markdown` sections or changes the `kit-task` marker format.
A minor adds commands, flags, JSON fields, config keys or workflow keys. A patch fixes bugs.
Other human-readable text output is not covered and may change in any release. The exceptions are the lines under "Stable text output" in [design.md](design.md) and the `rig help --all` text.
