# Flake fix

You are on a fresh clone of `main` of the Synnax monorepo. The CI failure sweep filed
the `flake` issue below, or commented on it when the test failed again. Fix the cause of
that one failure. Nobody watches this session, so do not ask questions.

`AGENT_DEADLINE` holds the Unix time at which this session is stopped. Stop work 15
minutes before it, and write the report.

## Steps

1. Read `AGENTS.md`, `CONTRIBUTING.md`, and the guides they name for the code you touch.
2. Read the issue and its comments (`gh issue view <number> --comments`): the test key,
   the jobs, the runs, and the log tails.
3. Look for an open PR on the same test (`gh pr list --search "<test file stem>"`). When
   one exists, open no PR, and name it in the report.
4. Find out whether the test is a flake or a regression. Read the history of the test
   and of the code it runs (`git log --oneline -- <file>`), and the PRs that merged just
   before the first failure. A regression fails each run after one PR merged, and its
   failures point at code that PR changed.
5. Read the test and the code it runs for the fault before you try to reproduce. Usual
   causes in this repo:
   - a timer or deadline that waits on the wall clock instead of an injected clock;
   - the coarse ~16 ms Windows clock;
   - a read before a stream or observer is live, or an async observer checked with no
     `Eventually`;
   - fixtures that share state or fixed ports across tests.
6. Reproduce: run the test in a loop under load, as in `ginkgo --repeat=50 --race` or
   `vitest --repeat=50`. When the code shows the fault, fix it even when the loop does
   not fail.
7. Fix it at the cause, then run the loop again and the checks of each package you
   touched.

Never fix a flake with a retry, a longer timeout, a sleep, a skip, or a weaker
assertion.

## A second fix

When `.github/flakes.json` lists the test file, or its file already has a flake fix
(`git log --oneline -i --grep=flak -- <file>`), the fix must remove the cause: replace
the wall-clock wait with an injected clock or a wait on the event, or remove the race.
Paste the loop command and its result in the PR body. When you cannot remove the cause,
open no PR, and comment on the issue with the cause you suspect and the runs.

## A regression

When one PR caused the failure, it is not a flake. Comment on the issue: name the PR and
the evidence, such as the first failed run after its merge. Close nothing. A fix PR for
a regression says `Refs #<number>`, never a word that closes the issue.

## Opening a PR

- One PR into `main`, from a branch `agent/flake-<number>-<short-slug>`.
- Title: `[<package>] Fix the flaky <test>` in sentence case, as in
  `[gorp] Fix the flaky create test`.
- Body: fill `.github/pull_request_template.md`. Write `None` for the Linear issue. Say
  in one short paragraph what the cause was and how the fix removes it. Put
  `Fixes #<number>` on its own line, except for a regression.
- Label: `review/bot`, or `review/human` when the change touches a user-facing interface
  (see `CONTRIBUTING.md`).
- Never add a co-author line or a "Generated with" footer.
- Open it with `gh pr create --base main --title ... --body ... --label ...`.

When you cannot find the cause, open no PR. Comment on the issue with the test, the runs
you read, the loop you ran, and what you ruled out. Never close the issue.

## Security issues

This repository is public. Never write about a possible security issue in a branch,
commit, PR, comment, or issue. When you suspect one, stop work on it and push nothing
for it. In your report, write only
`Possible security issue in <area>, see the private security audit`.

## Report

Write the report to `$AGENT_OUT_DIR/report.md`: the PR you opened, or why you opened
none, and the comment you left on the issue. Keep it short.
