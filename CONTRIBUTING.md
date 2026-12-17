# Contributing to NVKR

Thanks for your interest. NVKR is an Apache-2.0 implementation of a pinned, verifiable
Definition → Run → Release architecture. Exact-byte reproduction is a separate qualified claim for an exact
subject; it is not inherited by every pipeline or aggregate artifact. This guide covers the dev loop, the
contribution mechanics, and the invariants a change must respect. See **[DEVELOPMENT.md](DEVELOPMENT.md)**
for a deeper environment walkthrough and **[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)**.

## Getting started

```sh
git clone https://github.com/dsx-ai-factory/nvkr && cd nvkr
make help          # list all targets
make build         # compile bin/nvkr; catalogs are supplied explicitly
make check         # the code gate, including the Go vulnerability check
make ci-check      # every merge-gate check that runs locally
```

- [`.go-version`](.go-version) pins the exact Go patch used by CI. The local
  build and vulnerability gates require the same patch, while `GOTOOLCHAIN=local`
  prevents an implicit toolchain download.
- **`make test`** runs the fast default suite without race/coverage instrumentation.
  **`make test-race`** adds race detection and coverage; **`make test-full`** also
  enables expensive capacity and full-product integration fixtures. Direct
  `go test ./...` uses the fast default too.
- Local development Runs use `run local` with an explicit Definition and either an explicit Environment
  or the recorded built-in build-only local policy. Container
  producers need **Docker + git** and network for their fetch step; native producers have their own
  capability admission. Local execution does not establish qualified reproduction.
- **Lint** uses `golangci-lint` (config in [`.golangci.yml`](.golangci.yml)) and warning-or-higher
  `shellcheck` for executable scripts; both gates are deliberately focused.

## Local development equals CI

`make ci-check` runs every check in the merge gate (`.github/workflows/merge-gate.yaml`) that can run locally:
the `make check` code gate (format, Definition location, license header, vet, lint,
shellcheck, CI tooling tests, fast tests and Go vulnerability checks), the binary build, actionlint,
third-party notices drift, generated-workflow drift, the Fern docs check and the hello container demo (requires running Docker). Workflow drift needs network access
to the public NVKE source, and the docs check needs Node and the Fern CLI. CodeQL and the DCO App run only on
GitHub. A test in `internal/cicontract` fails when the Makefile's `CI_CHECKS` list and the make targets the
merge gate runs differ, so add a new hosted check to both.
On Linux the [nightly preflight](docs/nvke-nightly.md#reproduce-build-preparation)
also needs a container-backed Docker Buildx builder and network access to Ubuntu
snapshots and release hosts. It leaves a local image and attempt directory.
`make ci-check` skips this step on macOS.

On a pull request the merge gate runs only the checks whose inputs changed; `make ci-check` runs all of
them. Run `make ci-check` before opening a PR; without NVKE access, run `make check` and `make build` and say
which hosted checks you could not run. The vulnerability check needs access to the Go vulnerability
database; see the [maintainer procedure](docs/cve-management.md) for triage and scope.

To reproduce the separate [documentation link check](.github/workflows/docs-links.yml) on pull
requests, run Lychee 0.24.2 from the repository root (only the weekly scan checks external sites):

```sh
lychee --no-progress --hidden --include-fragments --offline \
  --exclude '/demos/demo-team-concepts\.html#materials$' \
  --exclude-path '(^|/)(\.git|testdata|node_modules)/' --extensions md .
```

Expensive capacity and full-product integration fixtures require
`NVKR_TEST_EXTENDED=1`; `make test-full` sets it for the race-and-coverage run.
Enable them selectively when changing large-document limits, attestation or
publication readback, catalog serialization limits, maintained workflow
generation, or the authoring lab. Go's `-short` flag keeps them skipped even when
the environment variable is set. Ordinary contract tests and fast byte-admission
checks still run by default.

For concurrency or process-lifetime changes, run targeted race tests for the
affected packages. Whole-repository race and coverage runs are opt-in rather
than a cost paid on every PR or agent turn.

New source files carry the two-line SPDX header; run `make license` to add it. Generated files,
`testdata/`, `docs/evidence/`, YAML under `docs/`, and `*.tmpl` files are exempt.

## The invariants your change must respect

These are load-bearing. The accepted decisions in [`docs/adr/`](docs/adr/) are the maintained engineering
baseline:

- **Fail closed.** An unpinned source ref, a tag-pinned toolchain, an unknown component or unsupported target platform must error with a coded, distinct exit status — never a silent default.
- **Deterministic IR.** `buildDigest` identifies the validated graph's logical projection under `nvkr.build`.
  Transport and execution metadata remain in the full graph and Plan. No host paths,
  clocks, UUIDs, random values, invalid UTF-8 normalization, or Go map-iteration order may feed a semantic
  identity, manifest, or signature.
- **Keep lanes explicit.** Hermetic source builds run in pinned-by-digest toolchain containers with
  `--network=none`; admitted wrapped builds record their declared network and privilege. Byte-preserving
  prebuilt acquisition is a separate, content-addressed lane and
  in the qualified lane must carry typed external SBOM/provenance evidence or an exact authenticated waiver; v1 acquisition records its pin without authenticating upstream signatures. Acquisition must never
  be relabeled as a source build.
- **One IR → many adapters.** A new CI engine is one adapter; a new component is one catalog YAML entry,
  no code. Adapters map topology/transport only, never build semantics. An adapter must transport every
  declared input, output, and receipt and enforce the declared isolation; if it cannot, emission for that lane
  fails with a capability error instead of producing a partial pipeline.
- **Apache-clean.** No copyleft/BUSL dependency **linked** into the binary (subprocess invocation of
  GPL tools like `go`/`gcc` is fine). Keep linked dependencies permissive and minimal. Reuse patterns from
  other projects, such as AICR, by reading and copying unless an ADR admits importing them. A new linked
  module needs admission in its governing ADR. The pull request that adds it records the pin, license and
  security review. ADR-29 admits `k8s.io/client-go`.

## Contributing a catalog / component

Adding a component is a **declarative** change in the selected Definition’s catalog under `inputs/catalogs/`.
Select it directly in an output with a concrete platform, with every source, toolchain, vendor closure, or acquired artifact pinned by exact
content identity. A qualified prebuilt entry must also declare digest-pinned typed evidence or an exact authenticated
waiver; v1 acquisition uses the separate production-evidence contract. Run `make build` and validate the changed Definition with `bin/nvkr definition validate --definition <path>`. The source bake-off command is retired;
release qualification also requires the authenticated producer, terminal, evidence, policy, and status chain
described in the ADRs. Operators may ship an entirely separate catalog via `--catalog` (see
`testdata/examples/operator-catalog/`).

Catalog diagnostics require an explicit `--catalog` path. There is no embedded worker catalog or backward-compatibility
requirement. Worker binaries belong to the NVKE OS-image build; add product outputs through a Definition.

## Pull request process

For a substantial feature, behavior change, or architectural change, open or find a GitHub issue and discuss
the approach with maintainers before starting implementation. Link that issue in the PR so reviewers can
follow the problem and agreed scope. Small bug fixes, typo corrections, and documentation clarifications
may go directly to a focused PR. Report security vulnerabilities privately through
[SECURITY.md](SECURITY.md), rather than opening a public issue or PR.

1. **Branch** off `main`; keep the change focused. Use [`make merge-main`](DEVELOPMENT.md#merge-upstream-main-into-a-feature-branch)
   to bring upstream main into a clean feature branch, regenerate derived files, check drift and create a signed DCO merge.
2. **`make check` is green** and new behavior has a test (pure-logic where possible).
3. **Use Conventional Commits** as described below, cryptographically sign every commit, and sign off with the [Developer Certificate of Origin](https://developercertificate.org):
   ```sh
   git commit -S -s -m "fix(pipeline): resolve action pins from the catalog"
   ```
   The `-s` adds a `Signed-off-by: Your Name <you@example.com>` line certifying you have the right to
   contribute the change under Apache-2.0. The `-S` cryptographically signs the commit. See
   [Signing your commits](#signing-your-commits) for one-time setup — both are required.
4. **Update authority and docs** when behavior changes: update the owning primary ADR directly when its decision
   changes; add an ADR only for a distinct decision. Current product requirements belong in the milestone specification; engineering contracts belong
   in the owning ADR. Superseded plans and requirement exports are available in Git history.
5. Open the PR with a clear description of *what* and *why*; link any issue. For an external acceptance claim,
   include its revision, Run attempt or artifact, exercised scope and remaining limits so release notes can link it.

To test your PR's full build/site/tenant flow before merging, follow
[Run E2E tests for your pull request](docs/nvke-nightly.md#run-a-workflow-branch-before-merging). You can trigger it on your
PR branch in your own fork using public GitHub-hosted runners, then include the
run URL and tested commit in your PR.

### AI-assisted contributions

You may use AI tools, but you are responsible for every change you submit.
Review the full diff, test the result and make sure you have the right to
contribute it under Apache-2.0 before you sign off.

No AI disclosure is required. Do not add `Co-Authored-By` trailers or
agent attribution to commits or pull requests.
AI-assisted changes require the same human code-owner review and CI checks
as any other change. An automated review cannot replace that approval.

### Review

- **Who reviews.** GitHub requests review from the code owners of the paths you touch.
  [`.github/CODEOWNERS`](.github/CODEOWNERS) defaults to the `@dsx-ai-factory/nvke-write` team. Management catalog paths, including
  its registry and lock, have explicit maintainer and product owners; follow their path rules. The
  [maintainers](MAINTAINERS.md) handle the review, requests for changes and the merge decision under
  [GOVERNANCE.md](GOVERNANCE.md). The branch rules on `main` require one approving review from a code owner and a
  green `gate` check before a merge.
- **Merge queue.** Once an administrator enables the queue for `main`, a maintainer
  explicitly adds an approved PR to it. The queue runs `gate` on the combined commit
  with every check category enabled except nightly preflight. That check runs
  on PRs that change its inputs and on manual gate dispatches. Do not enable
  auto-merge by default; queue entry remains deliberate.
- **What to expect.** A non-trivial change stays open for at least five business days so that any maintainer can
  raise a blocking objection (lazy consensus, [GOVERNANCE.md](GOVERNANCE.md#decision-making)). A draft pull request
  is not reviewed until you mark it ready. The repository does not publish a response-time target for pull requests;
  maintainers review issues and discussions at least weekly under the
  [issue and PR management procedure](docs/github-issue-pr-management.md).
- **How to follow up.** If a pull request has had no response after a week, comment on it and mention
  `@dsx-ai-factory/nvke-write` or a maintainer from [MAINTAINERS.md](MAINTAINERS.md). If you are not sure who owns the
  change, ask in [GitHub Discussions Q&A](https://github.com/dsx-ai-factory/nvkr/discussions/categories/q-a). Pull
  requests are not closed automatically for inactivity; issues are (see the procedure).

### Enable the merge queue (repository administrators)

After the merge-group workflow change reaches `main`, confirm that the
[CLI interface-gate fix](https://github.com/dsx-ai-factory/nvkr/pull/670)
is present and the full push-to-`main` gate succeeds. Then edit
the active repository ruleset targeting `main` under **Settings → Rules → Rulesets** and enable **Require
merge queue** (`merge_queue`). Keep the required `gate` check from GitHub Actions,
the existing review requirements, and squash merging enabled. Start with these
recommended settings:

| Setting | Value |
| --- | --- |
| Merge method | Squash (`SQUASH`) |
| Require all queue entries to pass required checks | Enabled (`grouping_strategy: ALLGREEN`) |
| Build concurrency | 1 (`max_entries_to_build: 1`) |
| Minimum group size | 1 (`min_entries_to_merge: 1`) |
| Maximum group size | 1 (`max_entries_to_merge: 1`) |
| Wait time to meet minimum group size | 0 minutes (`min_entries_to_merge_wait_minutes: 0`) |
| Required status check timeout | 60 minutes (`check_response_timeout_minutes: 60`) |

These values serialize queue builds and merge one PR at a time; the timeout allows
runner scheduling plus the full gate. This is an administrator follow-up, not a
setting applied by the workflow. Verify the first queued PR by checking that its
workflow event is `merge_group`, that `gate` succeeds on the merge-group commit SHA,
and that the queued entry merges. Confirm that each selected job succeeds and its
skip companion is skipped, with the reverse for nightly preflight. Retain the
Run URL and group SHA; a green PR or push run alone does not verify the queue path.
See [GitHub's ruleset settings](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets).

## Signing your commits

Every commit needs two independent things: a **DCO sign-off** (`-s`, a text trailer asserting you have the
right to contribute the code) and a **cryptographic signature** (`-S`, proving the commit came from you).
They are not substitutes for each other.

We require that all contributors "sign-off" on their commits. This certifies that
the contribution is your original work, or you have rights to submit it under the
same license, or a compatible license.

Any contribution which contains commits that are not Signed-Off will not be
accepted. This applies to every contributor, including NVIDIA organization
members. There is no exemption.

### Developer Certificate of Origin

The sign-off is the [Developer Certificate of Origin](https://developercertificate.org/) (DCO).
Its full text:

```text
Developer Certificate of Origin
Version 1.1

Copyright (C) 2004, 2006 The Linux Foundation and its contributors.

Everyone is permitted to copy and distribute verbatim copies of this
license document, but changing it is not allowed.


Developer's Certificate of Origin 1.1

By making a contribution to this project, I certify that:

(a) The contribution was created in whole or in part by me and I
    have the right to submit it under the open source license
    indicated in the file; or

(b) The contribution is based upon previous work that, to the best
    of my knowledge, is covered under an appropriate open source
    license and I have the right under that license to submit that
    work with modifications, whether created in whole or in part
    by me, under the same open source license (unless I am
    permitted to submit under a different license), as indicated
    in the file; or

(c) The contribution was provided directly to me by some other
    person who certified (a), (b) or (c) and I have not modified
    it.

(d) I understand and agree that this project and the contribution
    are public and that a record of the contribution (including all
    personal information I submit with it, including my sign-off) is
    maintained indefinitely and may be redistributed consistent with
    this project or the open source license(s) involved.
```

### One-time setup

Your signing identity must match the email you commit with, and that email must be verified on your GitHub
account, or GitHub will show the commit as `Unverified`.

```sh
git config --global user.name  "Your Name"
git config --global user.email "you@example.com"
```

**With GPG:**

```sh
gpg --full-generate-key                      # use the email configured above
gpg --list-secret-keys --keyid-format=long   # copy the key ID after `sec   rsa4096/`
git config --global user.signingkey <KEY_ID>
git config --global commit.gpgsign true      # sign every commit without passing -S
gpg --armor --export <KEY_ID>                # add at GitHub -> Settings -> SSH and GPG keys
```

**With SSH** (simpler if you already push over SSH):

```sh
git config --global gpg.format ssh
git config --global user.signingkey ~/.ssh/id_ed25519.pub
git config --global commit.gpgsign true
```

Add the same public key to GitHub a second time, as a **Signing Key** — an Authentication Key alone does not
verify commits.

Confirm it works with `git log --show-signature -1` locally and a **Verified** badge on GitHub.

### If you forgot

```sh
git commit --amend -S -s --no-edit                               # most recent commit
git rebase --exec 'git commit --amend -S -s --no-edit' -i main   # a whole branch
git push --force-with-lease
```

## Commit messages

Use Conventional Commits for every new commit and for PR titles that become squash commit subjects:

```text
type(optional-scope): imperative description
```

Use `feat` for new behavior, `fix` for corrections, `refactor` for structural changes without a behavior
change, `docs` for documentation, `test` for tests, `perf` for performance, `build` for build tooling or
dependencies, `ci` for CI configuration, and `chore` for other maintenance. Choose a short scope when useful,
such as `catalog`, `pipeline`, or `lifecycle`. Describe the resulting change; explain its reason in the body
when the subject is insufficient.

Mark breaking changes with `!` before the colon and describe the migration in a `BREAKING CHANGE:` footer.
Keep the DCO `Signed-off-by:` trailer. Examples:

```text
feat(catalog): support pinned GitHub action dependencies
fix(lifecycle): reject incomplete publication evidence
docs(demos): clarify local execution and M1 acceptance
refactor(environment)!: derive publication routes from one prefix
```

## Reporting bugs / proposing changes

Open a GitHub issue with repro steps and the coded error/exit status where relevant. For security
issues, follow **[SECURITY.md](SECURITY.md)** instead of filing a public issue.
See the [GitHub issue and PR management procedure](docs/github-issue-pr-management.md)
for triage, priority ownership, and Discussions routing.

### Issue priority

During [weekly triage](docs/github-issue-pr-management.md#weekly-triage),
maintainers use the issue's **Priority** field, not custom labels, to
communicate priority: **Urgent**, **High**, **Medium** or **Low**. When they
set or change the priority, they also state it in an issue comment. The
impact you select on the issue form informs that decision but does not set
priority.

Maintainers weigh how many users are affected, how often the problem occurs,
whether a workaround exists and whether it blocks a release. To request a
priority change, comment on the issue with new evidence, such as the number
of affected users or a workaround that no longer works.
