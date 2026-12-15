# Maintainers

This document lists the maintainers of the NVIDIA NVKR project.

## Current Maintainers

This list is the authoritative maintainer roster. The `@dsx-ai-factory/nvke-write` GitHub
team grants repository access and is referenced by
[`.github/CODEOWNERS`](.github/CODEOWNERS), but it is an organization-wide team
with a far broader membership than this roster; it does not define who the
maintainers are.

| GitHub | Name | Areas of ownership |
|---|---|---|
| [@bmcadams1](https://github.com/bmcadams1) | Byron McAdams | All project areas; shared review of management cluster scripts |
| [@njhensley](https://github.com/njhensley) | Nathan Hensley — **lead maintainer** | All project areas; shared review of management cluster scripts |
| [@xdu31](https://github.com/xdu31) | Jayson Du | All project areas; shared review of management cluster scripts |

All three maintainers share responsibility for the [six project areas](GOVERNANCE.md#areas-of-ownership):
definitions, catalog and evidence; the core engine; the CLI; toolchains; supply chain and CI;
and documentation and design records. [CODEOWNERS](.github/CODEOWNERS) names all three
as reviewers for the management cluster checks, image values scripts and render
contract filter.

Service accounts (for example `svcsectool`) are not maintainers. See
[GOVERNANCE.md](GOVERNANCE.md#maintainer-roster).


## Maintainer Responsibilities

Maintainers are responsible for:

- Reviewing and merging pull requests
- Triaging issues and discussions
- Ensuring code quality and test coverage
- Making release decisions
- Upholding the [Code of Conduct](CODE_OF_CONDUCT.md)

## Becoming a Maintainer

Maintainers are selected based on:

1. **Sustained contributions** - Regular, quality contributions over time
2. **Code review quality** - Thoughtful, constructive reviews
3. **Community engagement** - Helping others, answering questions
4. **Domain expertise** - Deep understanding of the codebase

To be considered, contributors should:

1. Have made significant contributions to the project
2. Demonstrated understanding of the [Design Principles](AGENTS.md#design-principles)
3. Been nominated by an existing maintainer
4. Received approval from a two-thirds supermajority of current maintainers (see [GOVERNANCE.md](GOVERNANCE.md#adding-and-removing-maintainers))

## Emeritus Maintainers

Maintainers who are no longer actively maintaining the project:

_None yet_

## Governance

Project decision-making, tie-breaking, the maintainer add/remove and emeritus
processes, and areas of ownership are documented in [GOVERNANCE.md](GOVERNANCE.md).
Path-level review ownership is defined in [`.github/CODEOWNERS`](.github/CODEOWNERS).
