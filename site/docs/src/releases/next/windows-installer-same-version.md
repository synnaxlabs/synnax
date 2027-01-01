---
section: minor
---

- An install of the same version of the Core on Windows waits while Windows or a virus
  scanner still reads the new files. Before, it could fail and leave a stopped Core
  stopped.
- A Windows install of the Core that fails says why in `setup-error.txt`, in the folder
  of the Core. Before, an install with `/S` gave only an exit code.
