---
section: breaking
topic: Windows installer
---

- With `/S`, the Windows installer of the Core now uses the defaults of its options
  page: it installs and starts the `SynnaxCore` service, with its data in
  `C:\ProgramData\Synnax\data`. Before, it installed no service. When the service
  exists, `/S` updates it as the installer window does. Before, it removed the service.
  A script that runs `synnax service install` after `/S` now fails, because the service
  exists. Remove that command, set its flags in `C:\ProgramData\Synnax\config.yaml`, and
  restart the service. To run the Core without a service, run `synnax service stop` and
  `synnax service uninstall` after `/S`. See
  [Run the Core as a service](/reference/enterprise/service).
