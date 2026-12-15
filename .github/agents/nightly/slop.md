# Theme: slop

Make the code simpler, and remove what breaks the `AGENTS.md` rules. Slop is code that
does its job in a harder way than the job needs, and comments that add nothing. Code
comes first: a run that only cuts comments missed the point. New code is where slop
lands, so start with what changed on `main` in the last 7 days, one package at a time.

1. "Start here" lists the directories of the week's changes, in the order to work them.
   The order rotates between nights, so work the list from the top. Each entry in your
   progress file is one of these directories.

2. For each directory `$pkg`, list the files that the week changed. The pathspec escapes
   the glob characters of `$pkg`, such as the brackets of a route directory, and leaves
   out the subdirectories, which are entries of their own:

   ```sh
   base=$(git rev-list -1 --first-parent --before=7.days main)
   dir=$(printf '%s' "$pkg" | sed 's/[][*?\\]/\\&/g')
   git diff --stat "$base"..main -- ":(glob)$dir/*".{go,ts,tsx,py,cpp,h,astro,rs} \
     ':!*.gen.*' ':!*_gen.*' ':!**/versions/**'
   ```

   Read each changed file in full, not only its added lines: added lines show slop
   comments, but not a function that does too much or a layer that does nothing. Then
   read the diff of the file to see what is new. In a file of over 1,500 lines, read the
   functions and types that the diff touches, with their callers.

3. For each function, type, and module you read, ask: what does it do, and what is the
   least code that does it? When the answer is clearly less than what is there, it is a
   candidate. Read its callers and its tests before you decide. Aim for 40 candidates of
   code and comments together, then go on until your time ends.

Look for these in the code first:

- **Overcomplicated logic**: deep nesting that an early return flattens, a chain of
  flags or conditions that one expression states, state that can be computed from other
  state, a loop or a hand-written helper that the standard library, `x`, or an existing
  helper already does, and a special case that the general case already covers.
- **Needless layers**: a function, class, or file that only passes calls through, an
  interface with one implementation and no test that needs it, a wrapper with one
  caller, and a generic type or an option that every caller uses the same way. Inline
  it, or make it concrete.
- **Dead code**: unused parameters, return values, fields, options, and exports, a
  branch that no caller can reach, and code kept for a format or caller that is gone.
  Search the whole repo for the name first, the sites and the test scripts included.
  Code that reads a format that a stable release shipped is not dead.
- **Defense in depth**: a second guard against a fault that one fix already closes, a
  check between internal callers that the type already makes, or an error that is
  caught, skipped, or treated as empty to hide a fault. Remove the guard when you can
  show which code makes it dead and a test covers that code. Keep each check of a value
  that comes from a wire, a file, a public API, or a user: types do not hold there.
- **Work that is not needed**: a copy, a conversion and its reverse, a cache or a memo
  of a cheap value, and an effect or a callback where a plain value works. Keep a
  `useMemo` or a `useCallback` when a dependency list, a prop, or a subscriber needs the
  same reference on each render.
- **Repeated namespace**: an identifier that repeats its package or module name, such as
  `channel.ChannelService` or `Label.LabelProvider`. Rename it and every caller.

Skip a change to a wire name or to the public API of a published package (the clients,
and the TypeScript and Python packages of `x`, Freighter, and Alamos), and put it in the
report. Such an API can have callers outside this repo, so no search shows that it is
unused.

Then look for these in the comments:

- **Long comments**: a comment longer than the code it explains, a doc comment over 3
  lines with no contract, filler ("note that", "in order to", "simply"), a second
  sentence that repeats the first, a comment that restates the next line, section
  labels, and references to old code. Cut them. Wrap comment prose at 88 columns and
  fill each line.
- **Repeated comments**: the same comment on many lines, such as a `NOTE` copied to each
  field. Keep one where it is needed, or fix what it describes.
- **Private doc comments** on identifiers whose names already say what they do.

A simplification must pass each of these:

- It keeps the behavior: the same results, errors, order of events, and locks. The one
  exception is a removed guard that hid a fault. Remove it only when the code shows that
  to skip the error is wrong at that layer, and the error that now shows stops no write,
  stream, or task. Add a test that shows the fault, and say so in the PR body. The tests
  that cover the code pass unchanged, except where they call a name or a layer that you
  removed. When no test covers the code, add one that passes before and after, or skip
  the fix.
- It is simpler to read, not only shorter. Never join clear steps into one dense
  expression.
- `git log` and `git blame` show no reason for the code as it is, such as a fixed bug, a
  race, or a measured speed. Such a reason makes it a skip, even when no comment says
  so.
- On a hot path, such as one of the Core, Cesium, the Driver, Pluto, or a client, it has
  a benchmark of before and after in the PR body, or it is a skip.

Put in the report, not in a PR, a simplification that needs a design decision, such as a
new boundary between packages. Copies of the same code belong to the duplication themes.

Batch the code fixes and the comment cuts of one package or top-level directory in one
PR. Put the comment cuts of a directory with no code fix in `not_reached`, and go on
with the code. Open at most one comment-only PR from them, with the cuts of several
packages together ("Batches" above), as the last PR of the run: start it when one PR is
left under the cap, or when 90 minutes are left, whichever comes first. Work the "Start
here" entries of one top-level directory together before you go on to the next one. In
the PR body, say for each code fix what made the old code more than it needed and why
the behavior is the same. A comment-only PR is `review/bot`.

In the report, say for each directory which files you read in full. "Read the comments"
is not a review of a directory.
