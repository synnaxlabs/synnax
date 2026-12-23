---
section: breaking
topic: Windows installer
---

- With `/S`, the Windows installer of the Core now uses the defaults of its options
  page: it installs and starts the `SynnaxCore` service, with its data in
  `C:\ProgramData\Synnax\data`. Before, it installed no service. When the service
  exists, `/S` updates it as the installer window does. Before, it removed the service.
  A script that runs `synnax service install` after `/S` now fails, because the service
  exists. For such a script, or to run the Core without a service, use `/S /NOSERVICE`,
  which installs no service and removes one that exists, as `/S` did before. See
  [Run the Core as a service](/reference/enterprise/service).
