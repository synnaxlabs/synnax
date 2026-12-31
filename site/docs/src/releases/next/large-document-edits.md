---
section: minor
---

- **Larger edits and undos** now work in tables, schematics, plots, logs, panels, video
  pages, and Arcs. The Core accepts an edit of up to 32 MiB to one of these documents,
  up from 4 MiB. A proxy in front of the Core must allow request bodies of that size.
- **Larger imports and restores** now work too. The Core accepts a file or a project of
  up to 32 MiB, and restores a deleted document of that size, up from 4 MiB.
