---
section: feature
---

### Give each project its own channels

Two test stands can now both have a channel named `pressure.pt_01`. A channel can belong
to a project, and each project has its own channel paths. Create `pt_01` in the project
"Stand 3" and again in "Stand 4", and an Arc automation or a calculated channel in each
project reads the channel of its own stand. So the same automation works in both
projects with no change.

A channel in no project is Core-wide, and every project can use it. Each channel that
you have now stays Core-wide. To put a channel in a project, create it from a Python or
TypeScript script. See
[channels in a project](/reference/channels#channels-in-a-project).
