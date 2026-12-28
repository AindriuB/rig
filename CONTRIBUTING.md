# Contributing to rig

Open an issue or a pull request on
[GitHub](https://github.com/AindriuB/rig/issues). Pull requests go to `main`.

## Development

Building rig needs Go 1.27 or later.

```bash
go vet ./...
go test ./...
```

The tests use throwaway git repositories and stub `gh` and `glab` programs, so
they need no network and no login. CI runs both commands on Linux, macOS and
Windows. It also runs golangci-lint:

```bash
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
```

The code is in three layers: commands in `cmd/rig`, the forge interface in
`internal/forge`, and one adapter per forge below it.

- [docs/design.md](docs/design.md) has the full design and the phases planned
  next.
- [docs/conventions.md](docs/conventions.md) has the code conventions, and the
  tests that a new command, flag or workflow key must keep in step.

## Releasing

For maintainers. [docs/release.md](docs/release.md) is the runbook: the version
bump, the tag, publishing, the checks afterwards, and
[what each kind of release may change](docs/release.md#compatibility).

Every release, patches included, also updates
[rig-skill](https://github.com/AindriuB/rig-skill), and
[rig-claude-plugin](https://github.com/AindriuB/rig-claude-plugin) when a
command, flag or `--json` field it uses changed. The release is not finished
until they are done.

Pushing the tag starts `release.yml`, which builds a draft release. Publishing
that draft by hand starts `site-dispatch.yml`, which rebuilds the website:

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
