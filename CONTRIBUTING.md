# Contributing to Synnax

How a change gets into `main`. Setup lives in the package guides
([Core](core/CONTRIBUTING.md), [Console](console/CONTRIBUTING.md),
[Pluto](pluto/CONTRIBUTING.md), [TypeScript client](client/ts/CONTRIBUTING.md),
[Python client](client/py/CONTRIBUTING.md), [docs site](site/docs/CONTRIBUTING.md)),
design in the [RFCs](docs/tech/rfc), and code style in [AGENTS.md](AGENTS.md).

## Commit hooks

`pnpm install` points Git at the hooks in `.githooks`. On each commit, the `pre-commit`
hook runs `scripts/fix.sh --staged`, which adds copyright headers to the staged files,
formats them, and stages the fixes. A commit that ends a merge fixes only the files that
differ from both sides. Skip the hook with `git commit --no-verify`. In a checkout made
before the hooks, run `pnpm prepare` once. Hooks in `.git/hooks` no longer run;
`.githooks` holds the Git LFS hooks.

## Branches and pull requests

`main` is the only long-lived branch and is always releasable. A branch is named after
its Linear issue (`sy-4892-review-tiers`) and returns to `main` by pull request. A
hotfix lands on `main` first, then a cherry-pick PR targets `release/X.Y`. A person
dispatches every release ([RFC 0058](docs/tech/rfc/0058-release-workflow.md)).

- Title: `SY-####: Sentence case description`, or a prefix such as `[docs]` with no
  issue.
- Description: what changed and why, leading with the effect on a user or the
  architecture. Never a file-by-file walk.
- One review tier label. Answer every Sedosaur comment with a fix or a reason. A
  `review/bot` PR that is not a draft merges by itself once CI and the gate pass. The
  author merges a `review/human` PR once the gate passes. A `review/human` PR that the
  bot or Dependabot opened merges by itself once a maintainer approves its head and CI
  and the gate pass. A person queues a Dependabot PR that changes a workflow.
- The `preview` label deploys a live Core with the Console for the PR, and each push
  while the label stays deploys it again. Add it when the PR changes the Console UI or
  needs a live Core to review. Add `preview/devices` too when the review needs the
  Driver with simulated devices and tasks. Such a preview uses twice the memory.
  `preview/docs`, `preview/landing`, and `preview/portal` do the same for each site on
  Vercel.
- A PR never bumps a version. Every manifest carries `0.0.0`, and Release resolves each
  version from Git tags.

### Contributor license agreement

Every contributor signs the [contributor license agreement](CLA.md) one time. On your
first pull request, [CLA Assistant](https://cla-assistant.io) comments with a link to
sign with your GitHub account, and its `license/cla` check passes once you sign.

### Pull requests from forks

Workflows that hold write access start only from a branch of this repository, so a
fork's pull request cannot start them. Every 15 minutes, `Relay - Sweep` starts the
classifier, the gate, and auto-merge and adds path labels for a fork or Dependabot pull
request that changed in the last hour, and for a fork without `review/human` that
changed in the last day. The classifier always raises a fork to `review/human`. To
refresh the gate on an idle pull request, run
`gh workflow run check.review.yaml -f pr=<number>`.

A maintainer, a person with write access, reads the diff of each new head before any
code runs. Then they approve the pull request, approve its CI runs, and run
`gh workflow run review.sedosaur.yaml -f pr=<number>`. A push to a fork starts no
review, and Sedosaur reviews only a head that a maintainer approved, so each push needs
a new approval and a new dispatch. The gate passes a fork once the author signs the CLA,
a maintainer approves the head, and Sedosaur scores the head 5/5.

A branch that `Agent - Issue` pushes, `agent/issue-*`, waits by the same rule: CI,
`Check - Classify`, `CodeQL`, `Preview`, and `Preview - Sites` each fail their first
job, and so run none of its code, until a maintainer approves the head. Then rerun the
failed jobs of each run. Each push needs a new approval. The agent's change cannot touch
a symlink, a submodule, or a file that runs in CI or steers an agent, such as
`.github/`, `.sedosaur/`, `.claude/`, or an `AGENTS.md`. `is_protected` in
`.github/scripts/issue_deliver.py` holds the rule.

A self-hosted runner keeps its disk between jobs, so a fork's pull request runs no job
on one. It skips the C++ tests, the C++ lint, and the C++ benchmarks. The merge queue
runs the Ubuntu C++ tests and, for a Driver change, the Windows Driver tests, so a
fork's C++ change gets no clang-tidy, no benchmark, no macOS run, and no other Windows
run before it merges. Nightly runs them. A release branch has no merge queue, so CI
fails a fork's C++ or Core change into one: push the branch to this repository and open
the pull request from there. The `fork_runners.py` spec in `.github/scripts` fails when
a fork can start a job on a self-hosted runner. A fork's pull request runs its own
workflow files, so a fork that edits `.github` can undo this: read those edits before
you approve a run.

## Review tiers

The author picks the tier. `Label - Classify` raises a PR to `review/human` when a
report that `Check - Classify` compares changes or fails, and lowers it again when a
later run passes. A reviewer can raise it by swapping the label, and the classifier
never lowers a tier that a person set. It also raises each PR that an agent opened for
an issue with the `agent/start` label. To keep a tier the classifier raised, remove
`review/human` and add it again.

| Label          | Review                          | Covers                                                                                                                                                                                                                                                                                                                                 |
| -------------- | ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `review/human` | A human reads it, plus Sedosaur | A change to a user-facing interface: a new field or data structure (anything under `schemas/`, a stored shape, a migration), a Python, TypeScript, or C++ client interface, a CLI command, a Core or Driver config (flags, config files), the mode, owner, or location of a file a deployment manages, or a Console design or feature. |
| `review/bot`   | Sedosaur only                   | Everything else: bug fixes, internals, tests, lints, renames, formatting, and generated code.                                                                                                                                                                                                                                          |

A `review/human` reviewer reads the changed interface and its tests, approves or
requests changes, and confirms a stored shape change carries a migration. A change to
the mode, owner, or location of a file or directory that a deployment manages, such as
the Driver state directory, is breaking. The generated release notes show only PR
titles, so the PR also adds a breaking note file to `site/docs/src/releases/next/`. A
change that ships in a patch of a minor whose page exists goes in the breaking changes
of that page instead, on each branch that serves release notes, before the release (see
`site/docs/README.md`).

Two statuses gate a merge into `main` or a `release/**` branch. `Review gate` stays
pending until the PR has one tier label and a finished Sedosaur review of the head. A
Sedosaur confidence score below 5/5 fails it: push a fix. Every finding lowers the score
by its severity. A review starts two minutes after a PR opens, reopens, leaves draft,
gets a push, or gets a new base, and a newer push in that time replaces the request. A
head gets no second review on one base once one succeeds, and a push that leaves the
diff the same, as a merge of the base does, gets the last review at once. To review that
head again, run `gh workflow run review.sedosaur.yaml -f pr=<number> -f repeat=true`. To
make Sedosaur stop reporting a finding, someone with write access replies
`@sedosaur dismiss` and a reason on its thread. A finding on a file outside the diff has
no thread: they run
`gh workflow run dismiss.sedosaur.yaml -f pr=<number> -f finding='<title>' -f reason='<why>'`,
with `path:<file>` after the title when two findings share it. Sedosaur resolves the
thread, later reviews of the PR leave the finding out, and the head scores 5/5 once
every finding is dismissed. To show that a finding is wrong, a writer or an agent
replies on its thread with evidence: the code, the type, or the test that settles it.
The evidence can also be CI records, with their run or job IDs. Sedosaur reads them with
its Actions tools. Sedosaur checks the reply against the head, then withdraws the
finding and resolves the thread, or replies why it holds. Later reviews leave a
withdrawn finding out until its file changes. For a finding with no thread, they put the
evidence in a PR comment that mentions `@sedosaur`. A comment starts no review: the
review of the next push, or of a `repeat=true` dispatch, weighs it. Sedosaur answers any
other reply of a writer or an agent, such as "Fixed in <commit>", with how to dismiss.
The gate does not wait for a human approval on either tier, except on a fork. Auto-merge
of a bot or Dependabot `review/human` PR waits for a maintainer's approval of its head.
A change request blocks the merge until its reviewer approves. When a person who wrote
the PR asks that reviewer for a new review, `Dismiss - Review` dismisses the change
request at once. The PR can then merge before the reviewer looks again, so ask only when
the fix is in. An agent's request dismisses nothing. A pull request Dependabot opened
and wrote every commit of passes the gate without a review. While a bot's auto-merge is
on for a `review/human` one, a maintainer must approve its head. `OK` is the CI
workflow's last job: it fails when any check the PR's paths select failed. A merge into
`main` goes through a merge queue, which reruns CI with the integration suite added
before the branch moves. A queue entry's CI builds `main` with the entries ahead of it
and the entry itself, and selects checks from the entry's own change. An entry skips the
integration suite when its own change touches only unit tests. The queue merges an entry
only after it and every entry ahead of it pass. GitHub refuses a queue on a wildcard
branch pattern, so a `release/**` merge goes in directly, and CI runs again on the
pushed commit. A pull request into a `release/**` branch must be up to date with that
branch before it merges. Auto-merge does not update a branch, so a bot updates each
behind release pull request that has auto-merge on. A person updates the others. The
queue also runs the gate again on each entry. The `hold` label keeps a pull request out:
the gate stays pending, and a bot removes it from the queue and turns its auto-merge
off. A merge group that passes before the bot acts can still merge. When a person
removes an entry from the queue by hand, a bot adds the label, except for a pull request
from a fork. Remove the label to let it merge. A release runs the integration suite
itself. Nobody bypasses the rules on `main`: when Sedosaur is down, pull requests wait
for it. The gate script is `.github/scripts/check_review.sh`, the rulesets
`.github/rulesets/main.json` and `.github/rulesets/release.json`. An admin applies a
changed ruleset file by hand; the `Check - Rulesets` workflow fails each day until
GitHub matches the files.

After a green CI run of a pull request, a push that changes only `integration/` files
runs only the checks that those files select.

A pull request into `main` also cannot merge while CodeQL finds a new alert in its
changes with a security severity of medium or higher, or a severity of error. Alerts
already on `main` do not block. The rule waits for a CodeQL analysis of each language. A
pull request scans each language whose inputs it changes and uploads an empty analysis
for the others. GitHub does not apply the rule to a merge queue group.

The required `CodeQL gate` check also fails a pull request on each CodeQL alert that is
open on it and not open on its base, at any severity and on any line. A merge queue
group passes it. To clear a false positive, dismiss the alert and run the check again.

## Size

A reviewer finishes a PR in one sitting; a couple hundred lines is the target. The
failure to avoid is a branch that grows for days and lands as one PR nobody can review.

- Cut early. When the diff passes a few hundred lines or picks up a second idea, open
  the PR and start the next piece as a separate branch off `main`.
- Prefer separate branches off `main` over a stack. A stack is fine when a piece truly
  cannot land alone, but most pieces can.
- Mechanical changes (renames, formatting, lint, regenerated code) ship alone as
  `review/bot` PRs. A fix and the refactor it needed are two PRs; the refactor first.

## Agents on GitHub issues

Add the `agent/start` label to a GitHub issue to start an agent on it. Only a person
with write access can start one. Read the issue first, since anyone can file one, and
the label gives its text to an agent. The agent cannot write to GitHub: a second job
opens its `review/human` PR, or comments with what stops a fix. Other agents leave that
PR alone until you read it and add `agent/autofix`. The label counts only from a person
with write access. To start another agent, remove the `agent/start` label and add it
again.

## Issue priority

Priority means when we act.

| Priority | Meaning                                                               |
| -------- | --------------------------------------------------------------------- |
| Urgent   | Within hours: a blocked customer or release, broken production or CI. |
| High     | This cycle or next.                                                   |
| Medium   | This quarter. The floor for customer requests.                        |
| Low      | Someday. Never cancel for age.                                        |
