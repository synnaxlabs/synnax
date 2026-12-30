---
section: breaking
topic: Names
---

- Two records of one type can no longer share a name in one place. Schematics, line
  plots, logs, tables, videos, colors, and schematic symbols have unique names in their
  folder or palette, or in their project when they are in neither. Tasks, panels,
  enumerations, and ICDs have unique names in their project. Labels, roles, policies,
  secrets, certificates, and projects have unique names in the Core. A folder has a
  unique name in its parent folder, or in its project. When the Core first starts on
  this version, it adds a number to each repeated name, such as "Fridge (1)", and lists
  the renamed records in a status. A script that creates or renames a record to a taken
  name now gets a validation error. To get a numbered name instead, pass
  `rename_if_taken=True` to the create or the import in Python, or
  `{ renameIfTaken: true }` in TypeScript. The create of a folder, `groups.create`, has
  no such option.
