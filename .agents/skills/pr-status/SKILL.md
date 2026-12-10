---
name: pr-status
description:
  Report where the session's PRs stand as one short board. Use when the user invokes
  /pr-status, asks for the status of the PRs, asks what is blocking them, asks which are
  queued, merged, or drafts, or asks if a stack is backmerged. Gives each PR's link,
  state (open, draft, auto-merge, queued, merged, or closed), a one-sentence
  description, CI, Sedosaur and human review, and merge conflicts, in categories, with
  stack order and backmerge health. Also gives the PRs and code volume parts of a
  progress update; use it, not a standup skill, for that update.
---

# PR status

Report the live state of the PRs this session owns. This skill only reads. It never
merges, pushes, backmerges, comments, or requests a review.

<!-- R-97ea55 ruled Q2149 -->

## Step 1: Find the PRs

The list is every PR this session opened, pushed to, or was told to own. Get it from the
conversation. PR numbers in the arguments join the list. If the list is empty, say so
and stop. Never fall back to all of the user's open PRs. A coordinator's list is every
PR of its program, the workers' PRs included.

<!-- R-668aae inherited -->

## Step 2: Read the live state

Read every value from GitHub now. Never repeat a status from earlier in the session.

```bash
Q='query($n:Int!){repository(owner:"synnaxlabs",name:"synnax"){pullRequest(number:$n){
  number url title state isDraft mergeable headRefName baseRefName mergeCommit{oid}
  mergeQueueEntry{position state} autoMergeRequest{enabledAt}
  commits(last:1){nodes{commit{status{context(name:"Review gate"){state description}}}}}
  labels(first:20){nodes{name}}
  stack{number entries(first:50){nodes{position pullRequest{
    number state headRefName mergeCommit{oid}
  }}}}
  latestOpinionatedReviews(first:10){nodes{author{login} state}}
  reviewThreads(first:100){nodes{isResolved}}
}}}'
for n in $PRS; do
  gh api graphql -f query="$Q" -F n="$n" --jq '.data.repository.pullRequest | {
    number, url, title, state, draft: .isDraft, mergeable,
    head: .headRefName, base: .baseRefName, mergeCommit: .mergeCommit.oid,
    queue: .mergeQueueEntry, autoMerge: (.autoMergeRequest != null),
    tier: ([.labels.nodes[].name | select(startswith("review/"))] | first),
    gate: .commits.nodes[0].commit.status.context,
    humans: [.latestOpinionatedReviews.nodes[]
      | select(.author.login | endswith("[bot]") | not)
      | {login: .author.login, state}],
    openThreads: ([.reviewThreads.nodes[] | select(.isResolved | not)] | length),
    stack: (.stack | if . then {number, entries: [.entries.nodes[]
      | {position, n: .pullRequest.number, state: .pullRequest.state,
         head: .pullRequest.headRefName,
         mergeCommit: .pullRequest.mergeCommit.oid}]} else null end)
  }'
  gh pr checks "$n" --json name,bucket,workflow --jq '
    [.[] | select(.workflow == "CI")] | {
      runs: length,
      ok: ([.[] | select(.name == "OK") | .bucket] | first),
      failed: [.[] | select((.bucket == "fail" or .bucket == "cancel")
                            and .name != "OK") | .name]
    }'
done
```

GitHub computes `mergeable` on request, so the first read can return `UNKNOWN`. Read the
PR again before you report it as unknown.

<!-- R-f92621 ruled Q2149 -->

## Step 3: Work out each field

**State.** Use the first row that matches. The colors are GitHub's.

| Result                 | State                   |
| ---------------------- | ----------------------- |
| `state` is `MERGED`    | 🟣 Merged               |
| `state` is `CLOSED`    | 🔴 Closed               |
| `queue` is set         | 🟡 Queued at `position` |
| `autoMerge` is true    | 🔵 Auto-merge           |
| `draft` is true        | ⚪ Draft                |
| None of the rows above | 🟢 Open                 |

When `queue.state` is `UNMERGEABLE`, add `, unmergeable`: the queue failed the PR.

Start each other status with ✅ when it is good, ❌ when it blocks the PR, or ⏳ when it
is waiting.

**CI.** `OK` is the last job of the CI workflow, and it fails if any selected check
fails. Ignore Vercel and other workflows.

| Result                                           | Status                      |
| ------------------------------------------------ | --------------------------- |
| `ok` is `pass`                                   | ✅ Passing                  |
| `failed` is not empty                            | ❌ Failing: `<check names>` |
| `runs` is above 0, nothing failed, `ok` not set  | ⏳ Running                  |
| `runs` is 0, or `gh pr checks` reports no checks | ❌ No run                   |

A PR that conflicts with its merge target gets no CI run, so check conflicts first when
you see `No run`.

**Review.** One cell holds Sedosaur, human review, and open threads.

- Sedosaur: `gate` is the `Review gate` status of the head, the verdict that blocks the
  merge. Never read the score from the summary in the PR body: the author can edit it,
  and a failed review leaves the old one. Write `Sedosaur N/5` when the description
  gives a score, or `no Sedosaur review` while it waits for one. If `gate` is null, the
  gate has not judged the head: write `gate pending`.
- Human: on `review/human`, name who approved or requested changes, or write
  `human pending`. On `review/bot`, omit the human part unless `humans` is not empty.
  With no tier label, write `no tier label`.
- Threads: add `N open threads` when `openThreads` is above 0.

Use ❌ for a score below 5, requested changes, or a missing tier label. Use ⏳ for
anything else that is not finished. An approval on an older commit stays valid.

**Conflicts.** ✅ None, ❌ Conflicts with `<target>`, or ⏳ Unknown. The target is the
PR's base, except in a native stack: there `mergeable` tests against the stack's base,
`main`. GitHub can cache a false `CONFLICTING` after a burst of pushes, so confirm it:

```bash
git fetch origin "$base" "$head"
git merge-tree --write-tree --name-only "origin/$base" "origin/$head"
```

An exit code of 1 confirms the conflict.

**Waits on.** What the PR waits on now, in a few words: CI, Sedosaur, open threads, a
parent PR, a restack, the queue, a conflict, or the user. For a merged PR, nothing.

<!-- R-0f5f81 inherited -->

## Step 4: Check each stack

A PR is in a stack if `stack` is set (a native stack) or its base is not `main` or a
`release/` branch (a base chain). Add the other open PRs of the stack to the board, even
if this session does not own them. Order and backmerge health need all of them.

**Order.** For a native stack, sort `entries` by `position`, bottom first. Merged
entries stay in the list, so skip them. For a base chain, walk the bases:

```bash
gh pr list --state all --head "$base" --json number,state,baseRefName
gh pr list --state open --base "$head" --json number,headRefName
```

**Backmerge.** Each open branch must contain the branch below it. Compare each pair from
the bottom up:

```bash
gh api "repos/synnaxlabs/synnax/compare/$lower...$upper" --jq .behind_by
```

Zero means the upper branch contains the lower one. Any other number means that it is
behind: report the count as information. The pair is broken, and needs a restack by the
stack's owner, only if it conflicts. For the lowest open PR, if the PR below it merged,
set `$lower` to that PR's `mergeCommit`, because the branch can be gone. A base chain PR
whose base PR merged also needs a retarget to `main`.

Also get how far the lowest open PR is behind `main`. Report that count as information.
It is only a problem if the PR conflicts.

<!-- R-ae1ebe ruled Q2149 -->

## Step 5: Report

Group the PRs by feature or area. Each stack is its own group, bottom PR first. Skip the
headings if one group would hold every PR.

Each group is one table. Write the description yourself from the PR, as one sentence
that starts with a verb, in 12 words or less. Do not copy the title.

```markdown
**Driver**

| PR                         | State          | What                                           | CI         | Review                          | Conflicts | Waits on              |
| -------------------------- | -------------- | ---------------------------------------------- | ---------- | ------------------------------- | --------- | --------------------- |
| [#4167](https://github...) | 🟡 Queued at 2 | Refuses a second LabJack stream on one device. | ✅ Passing | ✅ Sedosaur 5/5                 | ✅ None   | The queue             |
| [#4166](https://github...) | 🟢 Open        | Exits the Driver with the Core on Windows.     | ⏳ Running | ⏳ Sedosaur 4/5, 2 open threads | ✅ None   | CI, Sedosaur, threads |

**NI ports stack**, bottom to top

❌ #4124 conflicts with #4122. #4122 is 54 commits behind `main`.

| PR  | State | What | CI  | Review | Conflicts | Waits on |
| --- | ----- | ---- | --- | ------ | --------- | -------- |
```

The line above a stack's table starts with ✅ `No conflicts.` or lists each broken pair
with ❌. Counts of commits behind are information. Put merged or closed PRs in one line
at the end, with their state icon: `🟣 Merged: #4105, #4106. 🔴 Closed: #4110.`

Stop after the board, unless the board is part of a progress update. No summary and no
next steps.

<!-- R-afa988 ruled Q2149 -->

## Step 6: Count the code (for a progress update)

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
