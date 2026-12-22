---
section: breaking
topic: Arc
---

- An Arc or a calculated channel that uses the name of a channel above a variable of the
  same name fails to compile with `use before declaration`. Before, most of these texts
  ran without the channel: they read or wrote the variable. The update writes the
  channel name in single quotes where the text read the channel, as in `y := pt` above
  `pt := 2.0`. It shows a warning for each other text, with the line and the fix. Put
  the channel name in single quotes, `'pt'`, or declare the variable first.
