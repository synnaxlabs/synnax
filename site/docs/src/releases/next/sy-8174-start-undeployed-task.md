---
section: minor
---

- **Start** and **Redeploy** in the tasks toolbar and the task context menu now deploy a
  task whose changes are not deployed, as **Start** in the task does. If the deploy
  fails, the Console says why at once. A start of a task with no Driver fails at once
  too, not after 10 seconds.
- **Start** in the menu of several selected tasks now starts only the stopped ones. Use
  **Redeploy** for the running ones that changed.
