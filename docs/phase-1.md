# Phase 1

## BLUF

Phase 1 sets up the repository for skill and agent development and distribution.
All features of the phase are done, except the workstation mockup of scuq-go-spa-stack.
GitHub releases distribute the skills and agents, and `ai-skillsctl update` installs them.

## Features

| Feature | Purpose | Status |
|---|---|---|
| `CLAUDE.md` | Gives the rules for Claude Code in this repository. | done |
| `CHANGELOG.md` | Records the changes for each version. | done |
| scuq-scraibe import | Makes this repository the source of the scuq-scraibe skill and agent. | done |
| `VERSION` | Holds the release version. | done |
| scuq-nagios-plugin skill | Gives the plugin API rules and a Go template for a static plugin binary. | done |
| scuq-nagios-plugin agent | Writes, changes, and reviews plugins with the scuq-nagios-plugin skill. | done |
| scuq-hmi-semantics skill | Gives the rules for the meaning of a state, an alert, and a control in an operator interface. | done |
| scuq-hmi-semantics agent | Builds and reviews operator interfaces with the scuq-hmi-semantics skill. | done |
| scuq-hmi-semantics data-workspace rules | Adds rules for severity, view truth, bulk changes, and adaptive layout. | done |
| scuq-hmi-semantics action summary line | Keeps a button to one short verb, and shows the effect beside the button. | done |
| scuq-hmi-semantics filter and modal rules | Gives the rules for client and server filters, and for modal dialogs. | done |
| scuq-hmi-semantics web design | Gives the layout workflow and examples for operator web interfaces. | done |
| Codex skill installation | Installs and updates shared skills in `~/.agents/skills`. | done |
| scuq-hmi-semantics micro-parts | Gives small HTML and CSS parts that hold the semantics, with registry tokens only. | done |
| scuq-go-spa-stack skill | Gives the rules and a suggested stack for a single-page application with a Go server, WebSocket push, and no database, PostgreSQL 18, or MongoDB 8. | done |
| scuq-go-spa-stack agent | Plans, writes, extends, and reviews such applications with the scuq-go-spa-stack skill. | done |
| scuq-chaoz-brain skill | Makes chaoz the central memory for code across all repositories. It gives a search before new code, evidence lines for tests, use, and security, and one repository note for each repository. | done |
| scuq-chaoz-brain reference tags | Claude records a good solution without a question, with a language tag and topic tags from one table, and each session refines the notes. | done |
| scuq-chaoz-brain agent | Finds and records code in chaoz, and keeps the repository note in line with the repository, with the scuq-chaoz-brain skill. | done |
| scuq-chaoz-brain new chaoz tools | Uses `index`, a read of one section, a note by title, the AI memory list at connect, and file attachments of chaoz server 0.3.17. | done |
| scuq-ctl skill | Gives the rules and a Go template for a ctl binary: commands, exit codes, Quadlet units, image pins, secrets, and update with rollback. The template also makes a backup of the databases and loads it again. | done |
| scuq-ctl agent | Plans, writes, extends, and reviews ctl binaries with the scuq-ctl skill. | done |
| scuq-go-spa-stack workstation mockup | Shows the workstation profile: a 30-column inventory grid, a dockable inspector, tabbed vulnerability details, a persistent bulk-edit panel, and a command palette. | planned |
| `ai-skillsctl` | Installs and updates the skills and agents of a release in `~/.claude`. | done |
| Release workflow | Publishes the `ai-skillsctl` binaries and the skill bundle for a version tag. | done |
| CI workflow | Tests the Go modules and lints the documentation on each branch push. | done |
| `scuq-` name prefix | Prevents a conflict with a skill or an agent of the user with the same name. `scripts/test.sh` checks it. | done |
| ASD-STE100 attribution | Gives the copyright, trade mark, and non-endorsement statement that ASD asks for. | done |
| scraibe word-choice patterns | Gives the agent 12 patterns for the choice of a word without the dictionary, and an advisory lint rule for Latin verb suffixes. | done |
| scraibe BLUF | Every prose document starts with a BLUF section (bottom line up front). The agent checks on every task if the BLUF of the top-level `README.md` is true, and `ste-lint.py` tests the shape of the section. | done |
| scraibe freshness lint | `ste-lint.py` flags a command in the prose that the Usage section does not have, as a deterministic check next to the BLUF review. | done |
| scraibe lint rules | `ste-lint.py` tests the delete list, Latin abbreviations, contractions, parenthetical plurals, dashes, and a numeral at a sentence start, with directive comments for quotations. | done |
| scraibe ghost-flag | `ste-lint.py` flags a flag in the prose that the Usage and Options sections do not have. | done |
| scraibe glossary | `.scraibe.json` at a repository root gives the preferred terms, the disabled rules, and the baseline. | done |
| scraibe-init.sh | Installs the linter, the glossary, a pre-commit hook, and a CI job in a repository. | done |
| scraibe reference files | Keeps `SKILL.md` under 500 lines. Seven reference files hold the detail, one level deep. | done |
| scraibe fix mode | `ste-lint.py --fix` applies the mechanical fixes: semicolons, marketing adjectives, and soft phrasal verbs. | done |
| scraibe information tests | The standard asks three questions about each comment, and tests each sentence for information that is specific to the project. | done |
| scraibe evaluations | Four evaluation tasks with fixtures and a runner test the skill after a change to the rules, with and without the skill. | done |
| scraibe first-run suggestion | The agent and the hook suggest `scraibe-init.sh` once when a repository has no `.scraibe.json`. | done |
| `scripts/sync-chezmoi.sh` | Copied the skills and agents into the chezmoi source directory. `ai-skillsctl` replaces it. | done |

## Distribution

This repository is the source.
GitHub releases distribute the skills and agents to each computer.

1. A push of a version tag starts the release workflow.
2. The workflow publishes the `ai-skillsctl` binaries, `ai-skills-bundle.tar.gz`, and `SHA256SUMS`.
3. On each computer, `ai-skillsctl update` installs the skills in `~/.claude/skills/` and `~/.agents/skills/`. It installs Claude agents in `~/.claude/agents/`.

chezmoi no longer distributes `~/.claude/skills/` and `~/.claude/agents/`.
The chezmoi file `.chezmoiignore` excludes them.
