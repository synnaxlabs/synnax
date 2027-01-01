---
section: minor
---

- An administrator can save a backup of the metadata of a Core while it stays in use.
  Open **Settings**, select **About**, then select **Save backup**. The file holds every
  record but no telemetry. It also holds password hashes and encrypted secrets, so keep
  it in a safe place. Keep a copy of the `secrets.key` file too. The backup does not
  hold it, and without it a restore clears the secret values and the passwords. See
  [back up the Core](/reference/enterprise/production-checklist#back-up-the-core).
