---
section: minor
---

- The Python and TypeScript clients, `sy login`, and Synnax Desktop keep `config.json`
  and `desktop.json` in the OS config folder. See
  [Config folder](/reference/client/connect#config-folder). The Python client still
  reads a login that 0.62 saved in `~/.synnax` until it saves to the config folder, so
  you do not need to move any file. It never changes `~/.synnax`, so a 0.62 client on
  the same computer sees only the logins in `~/.synnax`, not the ones that 0.63 saves.
