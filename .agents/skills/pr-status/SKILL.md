---
name: pr-status
description:
  Report where the session's PRs stand as one short board, from `pr_board.py`. Use when
  the user invokes /pr-status, asks for the status of the PRs, asks what is blocking
  them, asks which are ready, queued, merged, or drafts, or asks if a stack is
  backmerged. Also use it to watch the PRs (one watch on the session's events file), to
  resume a session after a restart, an account switch, or a lost context, and for the
  PRs and code volume parts of a progress update; use it, not a standup skill, for that
  update. Not for working through review comments (`pr-comments`).
---

# PR status

Report the live state of the PRs this session owns, and keep a watch on them. Reading
the board (Steps 2 to 4) only reads: it never merges, pushes, backmerges, comments, or
requests a review. Steps 1 and 6 write the fleet file, and Steps 5 and 6 act: on an
event that is the session's work, and on a stopped agent, which runs and pushes again.

`scripts/agent/pr_board.py` is the only source of status, readiness, and the todo list.
Never build a status from `gh pr view`, `gh pr checks`, or the score in a PR body, and
never repeat a status from earlier in the session.

<!-- R-97ea55 ruled Q2149 -->

## Step 1: Find the fleet

The session keeps its PRs, agents, and open decisions in a fleet file, outside `/tmp`:

```bash
python3 scripts/agent/fleet.py "$FLEET" show
```

Pick the name (`$FLEET` below) when the session starts its first PR, such as the Linear
issue or the topic (`sy-5127`, `ci-queue`), and say it in that message, so a resumed
session can find it. `python3 scripts/agent/fleet.py list` lists every fleet.

The PRs are every PR this session opened, pushed to, or was told to own. Add each one
when it opens, and each PR number from the arguments:

```bash
python3 scripts/agent/fleet.py "$FLEET" add-pr "$PR"
```

Never fall back to all of the user's open PRs (`--mine`) unless the user asks for them.
A coordinator's fleet holds every PR of its program, the workers' PRs included. Record
each agent you start with `add-agent <id> --task <text> --branch <branch>`, and each
question you ask the user with `decision add <text>`; resolve it when the user answers.

Done when the fleet lists every PR of the session.

<!-- R-668aae inherited -->

## Step 2: Read the board

```bash
python3 scripts/agent/pr_board.py --fleet "$FLEET" --format markdown
```

Add `--max-age 0` right after a push or a queue change, so the cache does not hide it.
Add `--format json` when you need a field the board does not show: each PR has `ready`,
`blockers`, `queue`, `stack`, `checks` (`ci`, `failed`, `required`, `gate`), `sedosaur`
(`score`, `on_head`, `sha`), `threads`, `tier`, `approvals`, `changes_requested`, `ui`,
and `screenshots`.

A PR is ready for review only when `ready` is true: open, not a draft, no conflicts,
green CI, one tier label, Sedosaur 5/5 on the head commit, no open threads, no requested
changes, and screenshots in the body of a UI PR. Never call a PR ready, and never list
it under "For you", on any other ground.

<!-- R-0f5f81 inherited -->

## Step 3: Check each stack

`stack.open` lists the open PRs of a native stack, bottom first. A PR whose base is not
`main` or a `release/` branch is in a base chain; walk it with:

```bash
gh pr list --state all --head "$base" --json number,state,baseRefName,mergeCommit
gh pr list --state open --base "$head" --json number,headRefName
```

Add the other open PRs of each stack to the board call. Each open branch must contain
the branch below it. Compare each pair from the bottom up:

```bash
gh api "repos/synnaxlabs/synnax/compare/$lower...$upper" --jq .behind_by
```

Zero means the upper branch contains the lower one. Any other number means that it is
behind: report the count as information. The pair is broken, and needs a restack by the
stack's owner, only if it conflicts. The lowest open PR of a native stack has no pair:
GitHub moves it onto `main` when the PR below merges. Report how far it is behind `main`
as information only; it is a problem only if the PR conflicts. In a base chain, when the
base PR merged, use its `mergeCommit.oid` from the first call above as `$lower`; the PR
also needs a retarget to `main`.

The board's `conflicts` comes from GitHub, which can keep a false `CONFLICTING` after a
burst of pushes. Before you act on a conflict, confirm it; exit status 1 means a real
conflict. `$target` is the PR's base, except in a native stack: there GitHub tests
against the stack's base, `main`, so `$target` is `main`.

```bash
git fetch origin "$target" "$head"
git merge-tree --write-tree "origin/$target" "origin/$head"
```

<!-- R-ae1ebe ruled Q2149 -->

## Step 4: Report

Answer the user's open question first, in full. The board comes after the answer, never
in place of it.

Paste the board that `pr_board.py` printed. Do not rewrite its cells. Put each stack's
PRs together, bottom first, with one line above them: `No conflicts.` or each broken
pair, a pair that conflicts. Then paste its todo list: "For you" is the user's reviews,
"For the agent" is your own work.

Stop after the board and the todo list, unless the board is part of a progress update.
No summary and no next steps.

## Step 5: Watch the PRs

One launchd watcher follows the PRs of every fleet through GitHub events, with a full
poll every 15 minutes, and appends each change to the fleet's events file. Watch that
file with one Monitor: run the command of the `Watch:` line that
`fleet.py "$FLEET" show` prints. It holds the events path, which follows
`SYNNAX_AGENT_CACHE` (default `~/.cache/synnax-agent`). Start it only if no Monitor of
this session already tails that file, or each event comes twice.

Never write a watcher of your own, and never poll GitHub in a loop. If
`launchctl print "gui/$(id -u)/com.synnaxlabs.pr-watch"` fails, the watcher is not
installed: tell the user to run `python3 scripts/agent/pr_watch.py install` from the
main checkout. Its failed polls go to `watch.log` in the cache folder. Off macOS there
is no launchd: run `python3 scripts/agent/pr_watch.py` as one background process. On
Windows, `fleet.py` and `pr_watch.py` do not run; give `pr_board.py` the PR numbers and
use the one-off wait below.

Each event is one JSON line with `pr`, `type` (`merged`, `closed`, `reopened`,
`dequeued`, `conflict`, `ci_failed`, `score`, `review`, `threads`, `ready`), `detail`,
`ready`, and `blockers`. A `watch_mode` line has no `pr`: it names the PRs that GitHub
refused an event subscription for, which the watcher then reads every 3 minutes, or says
that every PR has events again. On an event:

- Act on it if it is your work (a CI failure, a conflict that Step 3 confirms, a new
  thread, a score below 5).
- Tell the user in one line only if it changes what the user must do: a PR became ready
  for a human review, a PR merged, or a human reviewed.
- Post nothing for any other event. Never post "No change".

For a one-off wait on a single PR inside the session, such as for its next review or its
merge, run one `gh event listen` in a Monitor, never a sleep loop, then read the PR with
Step 2 (`--max-age 0`). Pick the event: `com.github.pull_request.review.submitted.v1`
for a review, `com.github.pull_request.state.changed.v1` for a merge or a close, or
both, joined by a comma:

```bash
gh event listen --resource "https://github.com/synnaxlabs/synnax/pull/$PR" \
  --event com.github.pull_request.review.submitted.v1 --timeout 30m
```

Events carry no details and are not replayed, so read the PR once the listener says it
is listening. Exit status 8 means the timeout came first.

## Step 6: Resume a session

After a restart, an account switch, `/resume`, or a compacted context:

1. Find the fleet: `python3 scripts/agent/fleet.py list`, then
   `python3 scripts/agent/fleet.py "$FLEET" show`.
2. Start the watch again (Step 5) before any read, so no event falls between the read
   and the watch. After a compacted context, first check whether the old Monitor still
   runs, and keep it if it does.
3. Read the board (Step 2, `--max-age 0`), and read the events file at the `Events:`
   path from the line whose `time` is after your last message.
4. For each agent in the fleet, check whether it still runs. Restart a stopped agent
   from its task and branch, without force-pushing its branch. Record the new agent with
   `add-agent` and remove the old id with `remove-agent`.
5. Ask each open decision again, one per message, if the user has not answered it.

Done when the watch runs and every agent of the fleet runs or is removed.

<!-- R-afa988 ruled Q2149 -->

## Step 7: Count the code (for a progress update)

For each PR, open or merged, count the lines it changes (additions plus deletions) in
three groups. The PR files API still works after the head branch is deleted. Generated:
the files `.gitattributes` marks `linguist-generated`, and lock files (`go.sum`,
`pnpm-lock.yaml`, `package-lock.json`, `*.lock`). Tests: `_test.go`, `_test.cpp`,
`_test.h`, `.spec.ts`, `.spec.tsx`, `test_*.py`, and every file under
`integration/tests/`.

```bash
pr_lines() { # lines changed per file of PR $1
  gh api --paginate "repos/synnaxlabs/synnax/pulls/$1/files?per_page=100" \
    --jq '.[] | "\(.additions + .deletions)\t\(.filename)"'
}
diff_lines() { # lines changed per file of a git diff; arguments go to git diff
  git diff --numstat --no-renames "$@" | awk -F'\t' '$1 != "-" {print $1 + $2 "\t" $3}'
}
classify() { # reads "count<TAB>file" lines; prints a total per group
  locks='(^|/)(go\.sum|pnpm-lock\.yaml|package-lock\.json|[^/]*\.lock)$'
  tests='_test\.(go|cpp|h)$|\.spec\.tsx?$|(^|/)test_[^/]*\.py$|^integration/tests/'
  while IFS=$'\t' read -r count file; do
    if git check-attr linguist-generated -- "$file" | grep -q ': set$' \
      || printf '%s\n' "$file" | grep -qE "$locks"; then
      echo "generated $count"
    elif printf '%s\n' "$file" | grep -qE "$tests"; then
      echo "test $count"
    else
      echo "hand $count"
    fi
  done | awk '{s[$1] += $2} END {for (k in s) print k, s[k]}'
}
```

Use `pr_lines <number> | classify` for each PR. For prototype work, use
`diff_lines origin/main...<branch> | classify` for each demo or experiment branch, and
`diff_lines HEAD | classify` for uncommitted work (`git add -N` a new file first).
Report hand-written lines in three totals: merged, in open PRs headed to `main`, and
prototype. Give generated and test lines apart. The loop variable is `file`, not `path`:
in zsh, `path` is tied to `$PATH`.
