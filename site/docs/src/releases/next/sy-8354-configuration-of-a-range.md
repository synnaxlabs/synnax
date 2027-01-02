---
section: feature
---

### Know the exact configuration of every test

Attach the configuration to a range when a test starts. The range keeps the Git commit
of each project, so months later you know which schematics, tasks, and automations the
test had. If somebody changed a record after the last commit, or a task still runs an
older configuration, Synnax says so at once, while there is time to commit or deploy.

Use `attach_configuration` on a range in the Python client, or `attachConfiguration` in
the TypeScript client.
