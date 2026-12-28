---
section: breaking
topic: Tables
---

- The `cells` of `table.addRow` and `table.addCol` are an object, not a list, and
  `cellTemplate` is required. The keys of the object are the keys of the columns for a
  row, and of the rows for a column. TypeScript: `cells: [cell]` fails, so use
  `cells: { [column.key]: cell }`. A row added to an empty table no longer makes a
  column, and a column no longer makes a row, so add both.
