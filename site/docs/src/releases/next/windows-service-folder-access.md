---
section: breaking
topic: Windows service
---

- Only administrators and SYSTEM can open `C:\ProgramData\Synnax` and the data folder of
  the `SynnaxCore` service. The folders hold the config file, the license, the
  certificates, the logs, and the data. The service restricts the folders of an older
  version when it starts after the update, which makes that start longer when the data
  folder holds many files. An account that had access from the parent folder, or as the
  owner of one of the folders, loses it. To read the files, use an administrator
  terminal. To give an account access again, such as a backup account, use `icacls` on
  the folder itself. See [Run the Core as a service](/reference/enterprise/service).
- `synnax service install` and the installer stop, and change nothing in
  `C:\ProgramData\Synnax`, when another account owns that folder or something directly
  in it, or can change its `config.yaml`. The error says what to do.
