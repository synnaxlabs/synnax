---
section: minor
---

- A CSV export puts a `'` before a channel name, or a string, JSON, or base64 bytes
  cell, that starts with `=`, `+`, `-`, `@`, a tab, or a carriage return, and quotes it.
  A spreadsheet then shows the value as text and does not run it as a formula. A value
  that is only a number, such as `-12.5`, does not change. A value that starts with `'`
  gets one more `'` when formula text follows it. Code that reads the CSV, such as
  `read_csv` and `readCSV`, must remove one `'` from a cell that starts with `'` only
  when formula text follows its `'` characters. The OPC UA channel list export follows
  the same rule, and its import removes the `'`.
