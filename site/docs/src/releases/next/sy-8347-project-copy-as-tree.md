---
section: breaking
topic: Import and export
---

- The `.zip` of an exported project has a new layout, with one folder for each type of
  item, such as `projects/stand 3/schematics/overview.json`. It now also holds every
  channel, calculation, task, Arc program, color, enumeration, custom symbol, and ICD of
  the project, and each global item that the project uses except a channel. When the
  Core already has a global item at the same place, the imported project uses that item.
  An imported Arc program is not deployed, and a status lists each one to deploy. An
  imported task keeps its auto start setting, unless a task of this Core already starts
  on the same device, and a status lists each such task. Before, an import made a second
  copy of each global task. The import fails when a global channel, Arc program, or
  folder of either has the same name as one at the top of the project. Projects that
  older versions exported still import, but v0.62 cannot import the new layout. See
  [copy a project to a file](/reference/visualize/share#copy-a-project-to-a-file).
