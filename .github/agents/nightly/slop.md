# Theme: slop

Remove code and comments that break the `AGENTS.md` rules. New code is where slop lands,
so read what merged on `main` in the last 7 days, one commit at a time.

1. List the commits, newest first:

   ```sh
   git log --since=7.days --no-merges --format='%h %s' main
   ```

2. For each commit `$sha`, read only its added lines, with their file and line headers.
   Skip a commit when this prints over 1,500 lines:

   ```sh
   git show -U0 --format= "$sha" -- '*.go' '*.ts' '*.tsx' '*.py' '*.cpp' '*.h' \
     ':!*.gen.*' ':!*_gen.*' ':!**/versions/**' | grep '^[+@]'
   ```

3. Each line that matches a pattern below is a candidate. Open its file and read the
   code around it before you decide. Do at least 40, then go on until your time ends.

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

One PR per package and per kind of finding. A comment-only PR is `review/bot`.
