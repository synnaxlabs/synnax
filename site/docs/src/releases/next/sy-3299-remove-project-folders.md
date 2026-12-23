---
section: breaking
topic: Projects
---

- Projects no longer sit in folders, and panels no longer sit in groups. The upgrade
  deletes each project folder, moves its projects to the top of the project list, and
  shows a warning status for each folder it deletes. It takes each panel out of its
  group, and the panel stays in its project. A group in a project still holds
  schematics, line plots, logs, tables, and videos. The TypeScript client drops
  `projects.setGroup` and `panels.setGroup`, the Python client drops
  `projects.set_group` and `panels.set_group`, and both drop the `groups` and `grouped`
  filters of a project or panel retrieve. A project bundle import puts each panel at the
  top of the project.
