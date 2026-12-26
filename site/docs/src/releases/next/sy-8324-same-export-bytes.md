---
section: breaking
topic: Import and export
---

- An exported line plot no longer holds its ranges, and an exported PagerDuty task no
  longer holds the status that each alert watches. After an import, add the ranges
  again, and select a status for each alert before you start the task. A PagerDuty task
  whose enabled alerts have no status now fails to start, and the error says so. A
  `.zip` export also gives each file in it a lowercase name, such as `main panel.json`
  for `Main panel`. The name of the record does not change, and files from older
  versions still import.
