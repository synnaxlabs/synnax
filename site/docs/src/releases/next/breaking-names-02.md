---
section: breaking
topic: Names
---

- The name of a label can no longer be blank, or start or end with a space. When the
  Core first starts on this version, it removes such spaces from the labels that you
  have, and names a label with nothing left after its key, such as "Label 1a2b3c4d". A
  script that creates or renames a label to such a name now gets a validation error. The
  upgrade also cleans the names of your devices in the same way.
