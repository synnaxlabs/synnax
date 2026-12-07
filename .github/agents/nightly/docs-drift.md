# Theme: docs drift

Find docs that still describe an API the way it was before a recent change.

1. List the commits on `main` of the last 7 days that change a surface users read about:
   the client libraries, the Core CLI, Console behavior, Arc, the Driver task configs,
   and the schemas.

   ```sh
   git log --since=7.days --format='%h %s' main -- client console/src core/cmd arc \
     driver schemas
   ```

2. Skip commits that change only tests, internals, or build files
   (`git show --stat <sha>`).
3. For each changed name, flag, field, or behavior, search the docs for the old form:
   `site/docs`, package `README.md` files, `AGENTS.md` files and the guides they name,
   and the doc comments of the changed code.
4. Update each stale doc to match the code on `main`. Read the code to confirm; never
   write from the subject alone.
5. When the list is done, work older commits the same way, one week at a time:
   `--since=14.days --until=7.days`, then the week before.

Follow `site/docs/CONTRIBUTING.md` for docs pages. Write in ASD-STE100 and sentence
case. Do not add docs for a feature behind a flag in `console/src/flags/flags.ts`.

Title docs PRs `[docs] ...` and label them `review/bot`, plus `preview/docs` when they
change `site/`. Batch the docs fixes of one top-level directory, such as `site/`, in one
PR ("Batches" above), and name the commits it covers in the body.
