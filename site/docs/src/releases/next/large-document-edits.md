---
section: minor
---

- **Larger edits and undos** now work in tables, schematics, plots, logs, panels, video
  pages, and Arcs. The Core accepts an edit of up to 32 MiB to one of these documents,
  up from 4 MiB. A proxy in front of the Core must allow request bodies of that size.
- **Larger imports and restores** now work in the Console and the TypeScript client.
  They take a file or a project `.zip` of up to 32 MiB, up from 4 MiB, and restore a
  deleted document of that size. A project `.zip` can still unpack to at most 64 MiB.
  The Python client still sends at most 4 MiB.
