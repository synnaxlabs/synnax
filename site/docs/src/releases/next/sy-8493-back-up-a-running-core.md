---
section: minor
---

- An administrator can save a backup of the metadata of a Core while it stays in use.
  Open **Settings**, select **About**, then select **Save backup**. The file holds every
  record but no telemetry. It also holds password hashes and encrypted secrets, so keep
  it in a safe place. To use it, a Core also needs the `secrets.key` file, which the
  backup does not hold. See
  [back up the Core](/reference/enterprise/production-checklist#back-up-the-core).
