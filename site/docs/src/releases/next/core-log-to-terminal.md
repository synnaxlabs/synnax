---
section: breaking
topic: Core log file
---

- The Core writes logs only to standard output by default. It writes a log file only
  when `--log-file-path` is set. Before, it also wrote `./synnax-logs/synnax.log` in the
  folder where it started, also with `--mem`.
- `synnax service install` on Linux no longer sets `--log-file-path`, because journald
  keeps the log. A service installed before 0.63 keeps `log-file-path` in
  `/etc/synnax/config.yaml`, so it still writes `/var/lib/synnax/logs/synnax.log`. To
  stop the file, remove `log-file-path` from the config file and restart the service.
- When the folder of the log file does not exist, the Core creates it so that only the
  user of the Core can open it. On Windows, SYSTEM and the local Administrators group
  can too. The Core does not change a folder that exists, so on Windows,
  `C:\ProgramData\Synnax\logs` from an older version keeps its access. To protect it,
  stop the service, delete the folder, and start the service. A log file and its old
  files use up to `--log-file-max-size` × (`--log-file-max-backups` + 1) MB, which is
  300 MB with the defaults. See the
  [CLI reference](/reference/enterprise/cli-reference#start).
