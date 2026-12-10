# Theme: flake hunt

Find tests that failed and then passed on a retry, and fix the cause.

## Repeat flakes first

The "Repeat flakes" section below holds `.github/flakes.json` from `main`: the test
files (`path`) that got two or more flake fixes (`fixes`, the PR numbers), and the date
of the newest one (`last_fixed`). First run steps 1 to 3 under "Other flakes" and keep
their failures. Then work the "Start here" entries when there are any, then the repeat
flakes from the top, then the rest of the flakes from steps 1 to 3. For each entry, read
the earlier fixes (`git log --oneline -- <path>`). Skip an entry only when a fix of its
file merged after `last_fixed` and steps 1 to 3 found no failure of the file after that
fix. Name each skipped entry in the report. When an entry has no `last_fixed`, use the
newest commit of the entry's lines in `git blame main -- .github/flakes.json`.

A second fix of a flake must remove its cause: replace the wall-clock wait with an
injected clock or a wait on the event, or remove the race. Run the test in a loop under
load (as in `ginkgo --repeat=50 --race` or `vitest --repeat=50`) and paste the command
and its result in the PR body. When you cannot remove the cause, open no PR, and put the
test, the cause you suspect, and the runs in the report. This rule also holds for a test
outside the list whose file already has a flake fix
(`git log --oneline -i --grep=flak -- <file>`).

When the section says the list is not on main or is empty, go on to the steps below.

## Other flakes

1. List the CI runs of the last 14 days that passed on a later attempt. The API returns
   at most 1,000 runs per query, so query one `$day` (`YYYY-MM-DD`) at a time. When
   `total_count` is over 1,000, split the day into `created=<start>..<end>` ranges.

   ```sh
   R=repos/{owner}/{repo}/actions
   gh api --paginate --jq '.workflow_runs[] | select(.run_attempt > 1) | .id' \
     "$R/workflows/ci.yaml/runs?created=$day&status=success&per_page=100"
   ```

   For each run, read the failed jobs of attempt 1 other than the gates `OK` and
   `Fail fast`. Skip the run when none failed:

   ```sh
   F='select(.conclusion == "failure" or .conclusion == "timed_out")'
   gh api --paginate --jq ".jobs[] | $F | .name" \
     "$R/runs/$id/attempts/1/jobs?per_page=100"
   gh run view "$id" --attempt 1 --log-failed
   ```

2. List the merge queue runs of the last 7 days that ended `cancelled` or `failure`
   (`&event=merge_group` in place of `&status=success`, selecting on `.conclusion`).
   Keep a run only when it has a failed job other than the gates and the PR in its
   `head_branch` (`pr-<number>-...`) later merged with no new commit after the run. An
   entry that breaks a test fails it in every group behind it, so count the failures of
   one test in runs whose times overlap as one failure.
3. List the failed nightly runs of the last 14 days with
   `gh run list --workflow nightly.yaml --status failure --created ">=<date>"` and read
   each with `gh run view <id> --log-failed`.
4. Rank the tests by failure count. A test that failed in two or more runs with no
   related change is a flake. Work from the top.

For each flake, find the race or timing fault and fix it. Usual causes in this repo:

- a timer or deadline that waits on the wall clock instead of an injected clock;
- the coarse ~16 ms Windows clock;
- a read before a stream or observer is live, or an async observer checked with no
  `Eventually`;
- fixtures that share state or fixed ports across tests.

Read the test and the code it runs for these faults before you try to reproduce. To
reproduce, run the test in a loop under load, as in `ginkgo --repeat=50 --race`.

Never fix a flake with a retry, a longer timeout, a sleep, a skip, or a weaker
assertion. When the code shows the fault, fix it even when the loop does not fail. When
you cannot find the fault, put the test, the runs, and the log lines in the report.
Batch the flake fixes of one package in one PR ("Batches" above), and name each flake
and its cause in the body.
