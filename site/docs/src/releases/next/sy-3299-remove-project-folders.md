---
section: breaking
topic: Projects
---

- Projects and panels no longer sit in folders. The upgrade deletes each project folder
  and moves its projects to the top of the project list. It takes each panel out of its
  folder, and the panel stays in its project. A folder in a project still holds
  schematics, line plots, logs, tables, and videos. The TypeScript client drops
  `projects.setGroup` and `panels.setGroup`, the Python client drops
  `projects.set_group` and `panels.set_group`, and both drop the `groups` and `grouped`
  filters of a project or panel retrieve. A project bundle import puts each panel at the
  top of the project.
