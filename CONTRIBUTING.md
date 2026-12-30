# Contributing

Open an issue or a pull request on
[GitHub](https://github.com/Haibread/godisco). A change lands once the checks
below are green.

## Development setup

Install [mise](https://mise.jdx.dev/installing-mise.html): it installs Go,
[Task](https://taskfile.dev/) and every tool the hooks and checks call, at the
versions pinned in [`mise.toml`](mise.toml). Two things come from the system: a
C compiler, for the race detector, and Python 3, for pre-commit.

```bash
git clone https://github.com/Haibread/godisco.git
```

```bash
cd godisco
```

```bash
mise trust
```

```bash
mise install
```

```bash
task setup
```

`task setup` downloads the Go modules and installs the git hooks. With
[`mise activate`](https://mise.jdx.dev/getting-started.html) in your shell, it
also runs each time you enter the repository. Without it, prefix the commands
with `mise exec --`, as in `mise exec -- task setup`.

`task build` succeeding means the setup works, and `task --list` shows the other
commands. See the [README](README.md#getting-started) for running the bot.

## Running the tests

The whole suite, which must pass before a pull request:

```bash
task test
```

A single test:

```bash
task test -- -run TestReconcile_MissingChannelDropsRecordOnly
```

The tests are unit tests against an in-memory SQLite database, isolated per
test. They need cgo but neither a Discord token nor network access.

`task coverage` runs the suite with coverage, prints the summary and writes
`coverage.out`.

New behaviour comes with tests, and a fix comes with a regression test.

## Pre-commit hooks

Hooks must pass before a commit is pushed. `--no-verify` and `SKIP=` are not the
fix: correct the code, or change the configuration in the same pull request and
say why.

```bash
task lint
```

```bash
pre-commit run gofmt --all-files
```

| Hook | Checks | Fix |
| --- | --- | --- |
| `trailing-whitespace`, `end-of-file-fixer` | whitespace | re-run, fixes itself |
| `check-yaml`, `yamllint` | YAML validity and style, see [`.yamllint.yaml`](.yamllint.yaml) | edit the file |
| `check-added-large-files`, `check-merge-conflict` | accidental content | remove it |
| `detect-private-key` | committed private keys | remove it and rotate the key |
| `check-taskfile` | [`Taskfile.yml`](Taskfile.yml) against its schema | edit the file |
| `renovate-config-validator` | [`.github/renovate.json`](.github/renovate.json), strictly | edit the file |
| `mise-fmt` | `mise.toml` formatting | re-run, fixes itself |
| `actionlint` | GitHub Actions workflows | edit the workflow |
| `shellcheck` | shell scripts, such as `scripts/release.sh` | edit the script |
| `hadolint`, `trivy-dockerfile` | `Dockerfile` lint and misconfigurations | edit the `Dockerfile` |
| `gofmt` | Go formatting | re-run, fixes itself |
| `go-vet` | suspicious Go constructs | edit the code |
| `no-co-authors` | `Co-Authored-By` and `Generated with` lines in commit messages | rewrite the message |

The hooks run in CI too, except `no-co-authors`: `pre-commit run` skips
`commit-msg` hooks.

## Continuous integration

| Workflow | Purpose | Reproduce locally |
| --- | --- | --- |
| [`quality.yaml`](.github/workflows/quality.yaml) | quality gate: pre-commit, build and tests with `-race`, `golangci-lint` | `task lint`, `task build`, `task coverage`, `task lint:go` |
| [`build.yaml`](.github/workflows/build.yaml) | image build and Trivy scan; pushes only when called by `release.yaml` or run by hand with `push` on `main` | `task build:image`, then `trivy image --severity HIGH,CRITICAL --ignore-unfixed godisco:dev` |
| [`security.yaml`](.github/workflows/security.yaml) | Trivy scan of the dependencies, CodeQL, and a daily scan of the latest released image | `trivy fs --severity HIGH,CRITICAL --ignore-unfixed .` |
| [`release.yaml`](.github/workflows/release.yaml) | on a `v*` tag: version check, image publish, GitHub release | none |
| [`scorecard.yaml`](.github/workflows/scorecard.yaml) | OpenSSF Scorecard grading of the repository | none |

`build.yaml` only runs when Go code, `go.mod`, `go.sum`, the `Dockerfile`,
`.dockerignore`, `mise.toml` or `mise.lock` change, so only `quality` and
`security`, which run on every pull request, can be required checks. `security`
also runs daily, and goes red without any change when a new fixable `HIGH` or
`CRITICAL` CVE appears.

The workflows use no secret: pushing to GHCR uses the workflow's
`GITHUB_TOKEN`, and signing the attestations uses its OIDC identity. Code
scanning uploads are skipped on pull requests from forks, whose token is
read-only.

## Submitting a change

- Commit subjects are short and imperative, see `git log --oneline`.
- Update the documentation in the same pull request as the code it describes.
- Dependency updates come from [Renovate](https://docs.renovatebot.com/),
  configured in [`.github/renovate.json`](.github/renovate.json). To change a
  tool by hand, edit `mise.toml` and run `mise lock`. Go is also in the
  `Dockerfile`: change both together.
- Label the pull request with one category from
  [`.github/release.yaml`](.github/release.yaml), plus `breaking` when it
  breaks something: the release notes are generated from these labels.

## Releasing

Releases are cut with [`scripts/release.sh`](scripts/release.sh), the only
supported way: it writes the version into
[`app/godisco/version.go`](app/godisco/version.go), commits on `main`, tags
`v<version>`, then asks before pushing.

```bash
task release -- 1.2.0
```

```bash
task release -- --dry-run 1.2.0
```

The pushed tag runs [`release.yaml`](.github/workflows/release.yaml), which
refuses a tag that disagrees with `version.go`, publishes
`ghcr.io/haibread/godisco:<version>`, moves `:latest`, and creates the GitHub
release with generated notes and the SBOM. A pre-release such as
`1.3.0-rc.1` publishes `ghcr.io/haibread/godisco:1.3.0-rc.1` only: no
`:latest`, no GitHub release.
