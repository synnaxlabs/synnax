---
name: delegate
description:
  Decide whether to hand work to a subagent and write its brief. Use before you spawn a
  subagent or a background agent for code, a fix on a PR, a flake, a review thread, or
  research, and when you write or reuse a brief template. Gives what to keep in the
  parent (waits for CI, review, or the merge queue, babysitting until merged, whole
  stack restacks), a brief template with done-when and stop-when, and the rule that a
  subagent pushes, reports the head SHA, and stops. Not for remote agent-task dispatches
  (`bug-from-email`) or the PR status board (`pr-status`).
---

# Delegate

A subagent costs a brief, a cold start, and a report that drops detail. It pays off for
one concrete change that runs in parallel with other work. It fails on goals that need
hours of waiting: it polls, fills its context, and ends with a status line.

## Step 1: Decide

Delegate:

- One fix on one PR, or one layer of a stack: "thread X on PR N at head H", "the failing
  spec in job J".
- One flake: reproduce, find the cause, fix it.
- Research that reads many files, where you need only the conclusion.
- Independent work that can run in parallel with yours.

Keep in the parent:

- Each wait for CI, review, or the merge queue, and "babysit until merged" or "drive to
  5/5 and green". Watch with one Monitor or `/loop`, and spawn a new subagent per fix
  that the watch finds.
- Each restack. The session that created a stack owns it, and only the owner restacks,
  with `gh stack sync`, or `gh stack rebase` then `gh stack push`, and only for a
  conflict with the parent or a broken stack. Give one layer to each agent at most, and
  do not restack while an agent holds a layer: wait for its report, or stop it.
- Work on a branch that the owner or another agent pushes at the same time.
- A lookup of a few commands that you can run yourself.

Before you delegate work that opens a new PR, search the open PRs for each file it will
change. A text search misses a PR that does not name the file:

```sh
gh pr list --limit 200 --json number,title,files \
  --jq '.[] | select(any(.files[]; .path == "<file>")) | "\(.number) \(.title)"'
```

When one makes the same change, do not spawn. Work from that PR, or tell the user.

Done when you can name one outcome that the agent can check without a wait, and no open
PR already has it.

## Step 2: Write the brief

The brief is the only context the agent gets. Fill each line; write "none" for a line
that does not apply.

```
Goal: <one outcome>.
Done when: <a check the agent runs itself: a spec passes, a push lands>.
Stop and report when: <CI or review is needed | someone else pushed | a decision is
  needed | your context is half full>.
Facts already checked: <PR, head SHA, base, what is ruled out, the logs you read>.
Branch owner: <who else can push this branch>. Fetch before each push.
Hard rules:
- Never force-push: no -f, --force, --force-with-lease, or +refspec. Push plain
  commits. When a push to a PR on main or release/* is rejected, run
  scripts/agent/git-sync-pr <pr>.
- Never restack, rebase, or merge the parent into a stack layer. When a push to a
  layer is rejected, or the layer conflicts with its parent, stop and report: the
  stack's owner may have restacked it.
- Push first, checks after. Open or update the PR as soon as the change is coherent,
  then run the checks for the languages you touched and push fixes as new commits.
- Before you open a PR, search the open PRs again for each file you changed, with
  <the command in step 1>. When one makes the same change, open no PR and report it.
- Do not wait for CI or review. Push, report the head SHA, and stop.
- Never `sleep N; cat <output>`. Run builds and tests in the foreground with a timeout
  of at most 10 minutes. To wait for a condition, use Monitor with an until-loop.
- Do not end your turn while a background command that you need still runs. Your last
  message is your report, not a status line.
- Run one heavy build or test command at a time, and only the tests for what you
  changed.
- <the commit, prose, and tier rules from AGENTS.md that matter here>.
Worktree: <the isolated-worktree rules below, or the path to use>.
Report: <the format below>.
```

For an agent in an isolated worktree, add these lines. The guard refuses the rest.

```
- Run git as one plain command from the worktree root: `git status`, `git push origin
  X`. No `cd X &&`, no `git -C`, no `$(...)`, no loops or xargs around git, and no
  second git in one command.
- Put a script in a file with the Write tool, then run it by path with literal
  arguments. No heredoc scripts in Bash, and no `bash x.sh`.
- After a rejected push to a PR on `main` or `release/*`, run
  `scripts/agent/git-sync-pr <pr>`. On a stack layer, stop and report instead.
- Answer a review thread with `scripts/agent/gh-thread-reply <pr> <thread id> <body
  file>`, and resolve one that a pushed commit fixed with
  `scripts/agent/gh-thread-resolve <thread id>`.
- Read PR state with `python3 scripts/agent/pr_board.py <pr> ...` and literal PR
  numbers. Do not loop `gh pr view` or `gh pr checks`.
```

An agent that does not edit code (research, CI triage) SHOULD run without worktree
isolation. It gains nothing from the worktree and pays for each refusal.

Done when each line of the template has a value.

## Step 3: Set the report format

Put this in the brief:

```
Report, as your last message:
- Pushed: branch, head SHA, PR link. Or "nothing pushed" and why.
- Checks run locally and their result. Checks not run.
- What is not done, and the next step.
- Decisions for the parent, each with your recommendation.
```

## Step 4: Read the report

1. Check the head SHA against the PR. A report is a snapshot: CI, review, and the branch
   can change after it.
2. If the report is a status line ("waiting for the build"), the agent stopped early.
   Send it a message to finish, or spawn a new agent with the facts it found.
3. Check each PR the agent pushed for a force-push:
   `gh api --paginate repos/synnaxlabs/synnax/issues/<n>/timeline --jq '.[] | select(.event == "head_ref_force_pushed")'`.
4. Give the next wait to your own watch, not to the agent.

Done when each PR in the report is on your watch, or needs nothing more.
