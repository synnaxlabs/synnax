# Theme: slop

Remove code and comments that break the `AGENTS.md` rules. New code is where slop lands,
so read what changed on `main` in the last 7 days, one package at a time.

1. "Start here" lists the directories of the week's changes, in the order to work them.
   The order rotates between nights, so work the list from the top. Each entry in your
   progress file is one of these directories.

2. For each directory `$pkg`, read the size of the change, then only its added lines,
   with their file and line headers. The pathspec escapes the glob characters of `$pkg`,
   such as the brackets of a route directory, and leaves out the subdirectories, which
   are entries of their own:

   ```sh
   base=$(git rev-list -1 --first-parent --before=7.days main)
   dir=$(printf '%s' "$pkg" | sed 's/[][*?\\]/\\&/g')
   git diff --stat "$base"..main -- ":(glob)$dir/*"
   git diff -U0 "$base"..main -- ":(glob)$dir/*".{go,ts,tsx,py,cpp,h,astro,rs} \
     ':!*.gen.*' ':!*_gen.*' ':!**/versions/**' | grep '^[+@]'
   ```

   When the stat shows over 1,500 added lines, read the diff one file at a time.

3. Each line that matches a pattern below is a candidate. Open its file and read the
   code around it before you decide. Aim for 40, then go on until your time ends.

Look for:

- **Long comments**: a comment longer than the code it explains, a doc comment over 3
  lines with no contract, filler ("note that", "in order to", "simply"), a second
  sentence that repeats the first, a comment that restates the next line, section
  labels, and references to old code. Cut them. Wrap comment prose at 88 columns and
  fill each line.
- **Repeated comments**: the same comment on many lines, such as a `NOTE` copied to each
  field. Keep one where it is needed, or fix what it describes.
- **Repeated namespace**: an identifier that repeats its package or module name, such as
  `channel.ChannelService` or `Label.LabelProvider`. Rename it and every caller. Skip a
  rename that changes a client API or a wire name; put it in the report.
- **Defense in depth**: a second guard against a fault that one fix already closes, or
  an error that is caught, skipped, or treated as empty to hide a fault. Remove the
  guard when you can show which code makes it dead and a test covers that code.
- **Private doc comments** on identifiers whose names already say what they do.

Batch every kind of finding in one PR per package or top-level directory, and comment
cuts of several packages together ("Batches" above). Work the "Start here" entries of
one top-level directory together before you go on to the next one. A comment-only PR is
`review/bot`.
