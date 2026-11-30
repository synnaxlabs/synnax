# Theme: flake hunt

Find tests that failed and then passed on a retry, and fix the cause.

1. List the CI runs of the last 14 days that passed on a later attempt. The API returns
   at most 1,000 runs per query and CI starts about 2,500 a day, so query one `$day`
   (`YYYY-MM-DD`) at a time:

   ```sh
   R=repos/{owner}/{repo}/actions
   gh api --paginate --jq '.workflow_runs[] | select(.run_attempt > 1) | .id' \
     "$R/workflows/ci.yaml/runs?created=$day&status=success&per_page=100"
   ```

   For each run, read the failed jobs of attempt 1 other than `OK`, the gate. Skip the
   run when none failed:

   ```sh
   gh api --paginate --jq '.jobs[] | select(.conclusion == "failure") | .name' \
     "$R/runs/$id/attempts/1/jobs?per_page=100"
   gh run view "$id" --attempt 1 --log-failed
   ```

2. List the merge queue runs of the last 7 days that left the queue: the same query with
   `&event=merge_group&status=cancelled` in place of `&status=success`, with no
   `select`. Most lost their group to another PR; keep those with a failed job other
   than `OK` (`actions/runs/<id>/jobs`) and read it with
   `gh run view <id> --log-failed`.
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

Never fix a flake with a retry, a longer timeout, a sleep, a skip, or a weaker
assertion. When you cannot prove the cause, do not open a PR; put the test, the runs,
and the log lines in the report. One PR per flake.
