---
section: breaking
topic: Names
---

- The name of a label, project, schematic, symbol, line plot, log, table, video, panel,
  task, Arc, color, enumeration, ICD, role, policy, secret, certificate, range, rack,
  user, view, or API key can no longer be blank, or start or end with a space. When the
  Core first starts on this version, it removes such spaces from the names that you
  have, and names a record with nothing left after its key, such as "Label 1a2b3c4d". An
  API key with a blank name becomes "Unnamed key". A script that creates or renames a
  record to such a name now gets a validation error. The Core corrects the names of your
  devices in the same way.
